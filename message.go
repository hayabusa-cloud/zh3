// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"strings"

	"code.hybscloud.com/zh3/internal/qpack"
	"code.hybscloud.com/zh3/internal/wire"
)

// Field is a lowercase HTTP field, including pseudo-fields. Incoming
// strings borrow decoder storage only until OnHeaders returns.
type Field = qpack.Field

// Code is an HTTP/3 application error code.
type Code uint64

func (e Code) Error() string {
	const hex = "0123456789abcdef"
	var buf [16]byte
	n := 16
	for {
		n--
		buf[n] = hex[e&15]
		e >>= 4
		if e == 0 {
			break
		}
	}
	return "zh3: HTTP/3 error 0x" + string(buf[n:])
}

// HTTP/3, HTTP Datagram and QPACK error codes.
const (
	NoError              Code = 0x100
	GeneralError         Code = 0x101
	InternalError        Code = 0x102
	StreamCreationError  Code = 0x103
	ClosedCriticalStream Code = 0x104
	FrameUnexpected      Code = 0x105
	FrameError           Code = 0x106
	ExcessiveLoad        Code = 0x107
	IDError              Code = 0x108
	SettingsError        Code = 0x109
	MissingSettings      Code = 0x10a
	RequestRejected      Code = 0x10b
	RequestCancelled     Code = 0x10c
	RequestIncomplete    Code = 0x10d
	MessageError         Code = 0x10e
	ConnectError         Code = 0x10f
	DatagramError        Code = 0x33
	DecompressionFailed  Code = 0x200
	EncoderStreamError   Code = 0x201
	DecoderStreamError   Code = 0x202
)

// Return message validation failures as constants so conversion to error
// doesn't allocate on each refusal. Preserve other codes verbatim.
func (e Code) asError() error {
	switch e {
	case MessageError:
		return MessageError
	case FrameUnexpected:
		return FrameUnexpected
	case ExcessiveLoad:
		return ExcessiveLoad
	}
	return e
}

const fieldLimit = 8192

type messagePhase uint8

const (
	awaitFinalHeaders messagePhase = iota
	openBody
	fixedBody
	afterTrailers
)

// Only fixedBody can have bytes outstanding. Bodyless responses start
// with the same zero count as a completed fixed-length body.
type message struct {
	phase     messagePhase
	remaining wire.BodyLength
}

func (m message) hasFinalHeaders() bool { return m.phase != awaitFinalHeaders }
func (m message) complete() bool        { return m.hasFinalHeaders() && m.remaining.Observe() == 0 }

type fieldContext uint8

const (
	requestFields fieldContext = iota
	responseFields
	headResponse
	connectResponse
	receivedRawConnect
)

type section struct {
	hasContentType, hasContentLength                  bool
	method, path, scheme, authority, protocol, origin string
	status                                            int
	size                                              uint64
}

func token(v string, lower bool) bool {
	for i := range len(v) {
		x := v[i]
		if x >= 'a' && x <= 'z' || !lower && x >= 'A' && x <= 'Z' || x >= '0' && x <= '9' || strings.IndexByte("!#$%&'*+-.^_\x60|~", x) >= 0 {
			continue
		}
		return false
	}
	return v != ""
}

func decimal(v string) (uint64, bool) {
	var n uint64
	for i := range len(v) {
		x := uint64(v[i] - '0')
		if x > 9 || n > (^uint64(0)-x)/10 {
			return 0, false
		}
		n = n*10 + x
	}
	return n, v != ""
}

// headers operates on a prospective copy. Refusal leaves the current
// message and the send cursor unchanged.
func (m *message) headers(fields []Field, ctx fieldContext) (section, Code) {
	var h section
	if m.phase == afterTrailers {
		return h, FrameUnexpected
	}
	request, trailer := ctx == requestFields, m.hasFinalHeaders()
	var regular, originSeen bool
	var host string
	var length uint64
	for _, f := range fields {
		k, v := f.Name, f.Value
		h.size += uint64(len(k)) + uint64(len(v)) + 32
		if h.size > fieldLimit {
			return h, ExcessiveLoad
		}
		if len(v) != 0 && (v[0] == ' ' || v[0] == '\t' || v[len(v)-1] == ' ' || v[len(v)-1] == '\t' || strings.ContainsAny(v, "\x00\r\n")) {
			return h, MessageError
		}
		if len(k) > 0 && k[0] == ':' {
			if regular || trailer || v == "" {
				return h, MessageError
			}
			var dst *string
			switch k {
			case ":method":
				dst = &h.method
			case ":path":
				dst = &h.path
			case ":scheme":
				dst = &h.scheme
			case ":authority":
				dst = &h.authority
			case ":protocol":
				dst = &h.protocol
			case ":status":
				n, ok := decimal(v)
				if request || h.status != 0 || len(v) != 3 || !ok || n < 100 || n > 599 || n == 101 {
					return h, MessageError
				}
				h.status = int(n)
				continue
			default:
				return h, MessageError
			}
			if !request || *dst != "" {
				return h, MessageError
			}
			*dst = v
			continue
		}
		regular = true
		if !token(k, true) {
			return h, MessageError
		}
		switch k {
		case "connection", "proxy-connection", "keep-alive", "upgrade", "transfer-encoding":
			return h, MessageError
		case "te":
			if !request || trailer || !strings.EqualFold(v, "trailers") {
				return h, MessageError
			}
		case "origin":
			if originSeen {
				return h, MessageError
			}
			originSeen, h.origin = true, v
		case "host":
			if host != "" || v == "" {
				return h, MessageError
			}
			host = v
		case "content-type":
			h.hasContentType = true
		case "content-length":
			// RFC 9110 §9.3.6 requires clients to ignore the length
			// of a successful CONNECT response. The status precedes
			// all regular fields.
			if ctx == receivedRawConnect && h.status/100 == 2 {
				continue
			}
			n, ok := decimal(v)
			if trailer || !ok || h.hasContentLength && n != length {
				return h, MessageError
			}
			h.hasContentLength, length = true, n
		}
	}
	if trailer {
		if !m.complete() {
			return h, MessageError
		}
		m.phase = afterTrailers
		return h, 0
	}
	if request {
		if !token(h.method, false) || !h.validTarget(host) {
			return h, MessageError
		}
	} else {
		if h.status == 0 {
			return h, MessageError
		}
		if h.hasContentLength && (h.status < 200 || h.status == 204 || ctx == connectResponse && h.status/100 == 2) {
			return h, MessageError
		}
		if h.status < 200 {
			return h, 0
		}
		if h.status == 205 && length != 0 {
			return h, MessageError
		}
		// HEAD and 304 can describe a representation without carrying it.
		if ctx == headResponse || h.status == 304 || ctx == responseFields && (h.status == 204 || h.status == 205) {
			m.phase = fixedBody
			return h, 0
		}
	}
	if h.hasContentLength {
		m.phase, m.remaining = fixedBody, wire.BodyLength(length)
	} else {
		m.phase = openBody
	}
	return h, 0
}

// RFC 9297 section 3.2 applies to the capsule request and a successful
// response. An ordinary HTTP rejection can carry a representation.
func (h *section) checkCapsules(enabled bool) Code {
	if enabled && (h.protocol != "" || h.status/100 == 2) &&
		(h.hasContentLength || h.hasContentType || h.status == 204 || h.status == 205 || h.status == 206) {
		return MessageError
	}
	return 0
}

func (m *message) data(n uint64) Code {
	switch m.phase {
	case openBody:
		return 0
	case fixedBody:
		if n > m.remaining.Observe() {
			return MessageError
		}
		m.remaining = m.remaining.Step(n)
		return 0
	default:
		return FrameUnexpected
	}
}
