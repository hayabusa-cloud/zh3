// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"net"
	"strings"

	"code.hybscloud.com/zh3/internal/qpack"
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

const fieldLimit = 8192

type message struct {
	final, trailers, noBody, hasLength bool
	remaining                          uint64
}

type section struct {
	contentType                                       bool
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

// Ordinary CONNECT has no default port (RFC 9110 section 9.3.6).
func connectTarget(authority string) bool {
	host, port, err := net.SplitHostPort(authority)
	if err != nil || host == "" || strings.ContainsAny(host, " \t/@?#") {
		return false
	}
	n, ok := decimal(port)
	return ok && n > 0 && n <= 65535
}

// headers operates on a prospective copy. Refusal leaves the current
// message and the send cursor unchanged.
func (m *message) headers(fields []Field, request, head, connect bool) (section, Code) {
	var h section
	if m.trailers {
		return h, FrameUnexpected
	}
	var regular, hostSeen, originSeen bool
	var host string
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
			if regular || m.final || v == "" {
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
			if !request || !strings.EqualFold(v, "trailers") {
				return h, MessageError
			}
		case "origin":
			if originSeen {
				return h, MessageError
			}
			originSeen, h.origin = true, v
		case "host":
			if hostSeen || v == "" {
				return h, MessageError
			}
			hostSeen, host = true, v
		case "content-type":
			h.contentType = true
		case "content-length":
			n, ok := decimal(v)
			if m.final || !ok || m.hasLength && n != m.remaining {
				return h, MessageError
			}
			m.hasLength, m.remaining = true, n
		}
	}
	if m.final {
		if !m.complete() {
			return h, MessageError
		}
		m.trailers = true
		return h, 0
	}
	if request {
		if !token(h.method, false) || hostSeen && h.authority != "" && !strings.EqualFold(host, h.authority) {
			return h, MessageError
		}
		if h.method == "CONNECT" && h.protocol == "" {
			if h.scheme != "" || h.path != "" || !connectTarget(h.authority) {
				return h, MessageError
			}
		} else {
			if h.path == "" || h.scheme == "" || h.authority == "" && !hostSeen {
				return h, MessageError
			}
			if h.protocol != "" && (h.method != "CONNECT" || h.authority == "" || !token(h.protocol, false)) {
				return h, MessageError
			}
		}
	} else {
		if h.status == 0 {
			return h, MessageError
		}
		if m.hasLength && (h.status < 200 || h.status == 204 || connect && h.status/100 == 2) {
			return h, MessageError
		}
		if h.status < 200 {
			return h, 0
		}
		if h.status == 205 && m.remaining != 0 {
			return h, MessageError
		}
		// DATA after a successful CONNECT carries tunnel bytes.
		m.noBody = head || h.status == 304 || !connect && (h.status == 204 || h.status == 205)
	}
	m.final = true
	return h, 0
}

// RFC 9297 section 3.2 applies to the capsule request and a successful
// response. An ordinary HTTP rejection can carry a representation.
func (m message) checkCapsules(h section, enabled bool) Code {
	if enabled && (h.status == 0 && h.protocol != "" || h.status/100 == 2) &&
		(m.hasLength || h.contentType || h.status == 204 || h.status == 205 || h.status == 206) {
		return MessageError
	}
	return 0
}

func (m *message) data(n uint64) Code {
	if !m.final || m.trailers {
		return FrameUnexpected
	}
	if m.noBody && n != 0 || m.hasLength && n > m.remaining {
		return MessageError
	}
	if m.hasLength {
		m.remaining -= n
	}
	return 0
}

func (m message) complete() bool { return m.final && (!m.hasLength || m.noBody || m.remaining == 0) }
