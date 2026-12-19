// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"io"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/qpack"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
	q "code.hybscloud.com/zqic"
)

func (s *stream) critical() bool { return s.kind == control || s.kind == encoder || s.kind == decoder }

func (s *stream) receive() {
	s.read = false
	a, b, err := s.reader.Peek()
	if err == iox.ErrWouldBlock {
		if s.kind == association {
			s.boundEarlyWait()
		}
		if s.reader.Readable(1) != iox.ErrWouldBlock {
			s.read = true
			s.mark()
		}
		return
	}
	if err != nil {
		switch {
		case s.critical():
			s.c.closeWith(ClosedCriticalStream)
		case s.kind == association || s.kind == early:
			s.cancel(Code(wt.Rejected))
		case err != io.EOF:
			if s.unclassifiedRequest() {
				s.cancel(err)
			} else {
				s.end(err)
			}
		case !s.frame.Idle():
			// Frame truncation takes precedence over a partial capsule.
			s.c.closeWith(FrameError)
		case !s.capsule.Idle():
			s.cancel(MessageError)
		case s.kind == unknown && s.id.Type() == q.StreamBidi:
			// No application owns the unused reply direction.
			if s.c.config.Server {
				s.cancel(RequestIncomplete)
			} else {
				s.cancel(Code(wt.Rejected))
			}
		case s.kind == request && s.c.config.Server && !s.in.hasFinalHeaders():
			s.cancel(RequestIncomplete)
		case s.kind == request && !s.in.complete():
			s.cancel(MessageError)
		default:
			s.end(nil)
		}
		return
	}
	if s.receivedClose {
		s.cancel(MessageError)
		return
	}
	available := len(a) + len(b)
	if len(a) == 0 {
		a = b
	}
	n, code := s.parse(a)
	if code != 0 {
		s.reject(code)
		return
	}
	if s.receivedClose {
		// A close ends both the DATA frame and the CONNECT stream. Check
		// both ring spans before publishing the close or resetting the reply.
		s.peerClose(!s.frame.Idle() || n != available)
	}
	if s.c.cause != nil || s.cause != nil {
		return
	}
	if n != 0 {
		if err := s.reader.Consume(n); err != nil {
			s.cancel(err)
			return
		}
	}
	if s.pause == flowing {
		s.read = true
		s.mark()
	}
}

// Only a pending server WebTransport request can lose its reservation here.
// A clean FIN or unread reliable prefix still permits a response.
func (s *stream) cancelIfReset() bool {
	if s.awaiting == 0 && (s.pause != waitConnect || s.connect != wtConnect) {
		return false
	}
	if _, known := s.reader.FinalSize(); !known {
		return false
	}
	_, _, err := s.reader.Peek()
	if _, reset := err.(q.StreamResetError); !reset {
		return false
	}
	s.cancel(err)
	// Release the reservation now. The queued visit still owns the
	// exchange callbacks, even if a new CONNECT takes its place.
	s.releaseSession(err, 0, "")
	return true
}

func (s *stream) reject(code Code) {
	switch code {
	case MessageError, RequestRejected, RequestIncomplete, DatagramError:
		s.cancel(code.asError())
	default:
		s.c.closeWith(code)
	}
}

func (s *stream) parse(p []byte) (int, Code) {
	c := s.c
	switch s.kind {
	case child:
		return s.raw(p)
	case association:
		return s.associate(p)
	case unknown:
		if s.id.Type() == q.StreamUni {
			v, n, ok := s.prefix.Take(p)
			if !ok {
				return n, 0
			}
			switch v {
			case 0, 2, 3:
				if c.criticalSeen[v] {
					return n, StreamCreationError
				}
				c.criticalSeen[v] = true
				s.kind = [4]kind{control, 0, encoder, decoder}[v]
			case wt.Uni:
				if c.config.WebTransport != nil {
					s.kind = association
				} else {
					s.kind = discard
				}
			case 1:
				if c.config.Server {
					return n, StreamCreationError
				}
				return n, IDError
			default:
				s.kind = discard
			}
			return n, 0
		}
	case discard:
		return len(p), 0
	case encoder:
		// At capacity zero a Set Dynamic Table Capacity of zero is the
		// only valid encoder instruction.
		if p[0] != 0x20 {
			return 0, EncoderStreamError
		}
		return 1, 0
	case decoder:
		return s.feedback(p)
	}
	used := 0
	if !s.body {
		n, ok := s.frame.Header(p, c.config.WebTransport != nil)
		if !ok {
			return n, 0
		}
		if s.frame.Type == wt.Bidi && c.config.WebTransport != nil {
			if s.kind != unknown || s.started {
				return n, FrameUnexpected
			}
			if s.hint.Targeted {
				return n, IDError
			}
			if c.config.Server {
				c.discardPending(s.id)
			}
			s.kind = association
			s.frame = wire.Frame{}
			return n, 0
		}
		if s.kind == unknown {
			if !c.config.Server {
				return n, StreamCreationError
			}
			if c.excluded(s.id) {
				return n, RequestRejected
			}
			s.kind = request
			c.active++
		}
		if code := s.beginFrame(); code != 0 {
			return n, code
		}
		s.started, s.body = true, true
		used = n
		p = p[n:]
	}
	p = p[:min(uint64(len(p)), s.frame.Left)]
	n := len(p)
	switch s.frame.Type {
	case wire.Data:
		var code Code
		n, code = s.receiveData(p)
		if code != 0 {
			return used, code
		}
	case wire.Headers, wire.SettingsFrame, wire.GoAway, 3, 13, wire.UpdateRequest, wire.UpdatePush:
		if (s.frame.Type == wire.UpdateRequest || s.frame.Type == wire.UpdatePush) && !c.config.Priorities {
			break
		}
		s.used += copy(s.readBuf[s.used:], p)
	}
	used += n
	if !s.frame.Advance(n) {
		return used, 0
	}
	s.body = false
	payload := s.readBuf[:s.used]
	s.used = 0
	if s.kind == control {
		return used, s.controlFrame(payload)
	}
	if s.frame.Type == wire.Headers {
		return used, s.headers(payload)
	}
	return used, 0
}

func (s *stream) receiveData(p []byte) (int, Code) {
	if len(p) == 0 || s.connect.discardInput() {
		return len(p), 0
	}
	switch s.connect {
	case wtConnect:
		if !s.accepted {
			return len(p), 0
		}
		return s.capsules(p)
	case capsuleConnect, proxyConnect:
		if fn := s.c.config.OnCapsule; s.tunnel && fn != nil {
			n, part, done := s.capsule.Take(p)
			// A partial header has no usable type yet. Type 0 requires
			// the request's datagram grant, even for an empty capsule.
			if (s.capsule.Payload || done) && s.capsule.Type == 0 && !s.datagrams {
				return n, DatagramError
			}
			if len(part) > 0 || done {
				fn(s.exchange(), s.capsule.Type, part[:len(part):len(part)], done)
			}
			return n, 0
		}
	}
	fn := s.c.config.OnData
	if fn == nil {
		return len(p), 0
	}
	n := fn(s.exchange(), p[:len(p):len(p)])
	if n < 0 || n > len(p) {
		return 0, MessageError
	}
	if n < len(p) {
		s.pause = waitConsumer
	}
	return n, 0
}

func (s *stream) beginFrame() Code {
	t := s.frame.Type
	if s.kind == control && !s.c.settings && t != wire.SettingsFrame {
		return MissingSettings
	}
	switch t {
	case wire.UpdateRequest, wire.UpdatePush:
		if !s.c.config.Priorities {
			return 0
		}
		if s.kind != control || !s.c.config.Server {
			return FrameUnexpected
		}
	case 2, 6, 8, 9:
		return FrameUnexpected
	case wire.Headers, wire.Data:
		if s.kind == control || t == wire.Headers && s.tunnel {
			return FrameUnexpected
		}
		if t == wire.Data {
			return s.in.data(s.frame.Left)
		}
	case wire.SettingsFrame:
		if s.kind != control || s.c.settings {
			return FrameUnexpected
		}
	case 3, wire.GoAway, 13:
		if s.kind != control || t == 13 && !s.c.config.Server {
			return FrameUnexpected
		}
		if s.frame.Left > 8 {
			return FrameError
		}
	case 5:
		if s.kind == control || s.c.config.Server {
			return FrameUnexpected
		}
		return IDError
	default:
		return 0
	}
	if s.frame.Left > uint64(len(s.readBuf)) {
		return ExcessiveLoad
	}
	return 0
}

func (s *stream) headers(p []byte) Code {
	c := s.c
	n, err := qpack.Decode(p, c.fields[:], c.arena[:], fieldLimit)
	if err != nil {
		clear(c.fields[:])
		if err == qpack.ErrSize {
			return ExcessiveLoad
		}
		return DecompressionFailed
	}
	fields := c.fields[:n:n]
	defer clear(fields)
	trailer := s.in.hasFinalHeaders()
	next := s.in
	h, code := next.headers(fields, s.fieldContext(c.config.Server))
	if code != 0 {
		return code
	}
	if !trailer && c.config.Server {
		if code := s.admitRequest(h, fields, len(p)); code != 0 {
			return code
		}
		if s.pause == waitSettings || c.cause != nil || s.cause != nil {
			return 0
		}
	} else if s.connect != noConnect && h.status/100 == 2 {
		if code := h.checkCapsules(s.connect.capsules()); code != 0 {
			return code
		}
		if s.connect == wtConnect {
			if !c.acceptsProtocol(fields) {
				s.cancel(Code(wt.ProtocolError))
				return 0
			}
			if s.stop != nil {
				s.cancel(s.stop)
				return 0
			}
		}
		s.publish()
		if c.cause != nil || s.cause != nil {
			return 0
		}
	} else if s.connect == wtConnect && h.status >= 300 {
		s.refuseSession(rawConnect)
	}
	s.in = next
	if s.connect.discardInput() {
		return 0
	}
	if fn := c.config.OnHeaders; fn != nil {
		fn(s.exchange(), fields, trailer)
	}
	return 0
}

// A partial request or one waiting for SETTINGS has no method yet.
func (s *stream) unclassifiedRequest() bool {
	return s.kind == unknown || s.kind == request && s.c.config.Server && !s.in.hasFinalHeaders()
}

// admitRequest makes the decision at the first complete field section.
// While SETTINGS is missing only the encoded bytes survive the turn.
func (s *stream) admitRequest(h section, fields []Field, size int) Code {
	c := s.c
	if c.excluded(s.id) {
		return RequestRejected
	}
	if h.protocol != "" && !c.config.ExtendedConnect {
		return MessageError
	}
	mode := c.connectMode(h)
	capsules := mode.capsules()
	if code := h.checkCapsules(capsules); code != 0 {
		return code
	}
	// A stopped reply cannot accept a tunnel, even with SETTINGS pending.
	if capsules && s.stop != nil {
		s.cancel(s.stop)
		return 0
	}
	if mode == wtConnect {
		if !c.settings && c.config.WebTransport != nil {
			s.awaiting = size
			s.boundEarlyWait()
			s.pause = waitSettings
			return 0
		}
		if !c.negotiated() || h.scheme != "https" {
			return MessageError
		}
		if c.parent != nil && !c.parent.cancelIfReset() {
			return RequestRejected
		}
	}
	if capsules {
		s.pause = waitConnect
	}
	s.requestInfo(&h, mode, fields)
	if mode != wtConnect && c.config.WebTransport != nil {
		// A buffered HTTP Datagram now has a known request (RFC 9297 §2).
		buffered := c.discardPending(s.id)
		if buffered && !s.datagrams {
			return DatagramError
		}
	}
	// Publish the floor before a policy or request callback can drain.
	c.minCut = max(c.minCut, uint64(s.id)+4)
	if mode == wtConnect {
		return s.allowSession(h, fields)
	}
	return 0
}

// A decoder may cancel a stream even when no dynamic entry is in use.
// Section acknowledgments and insert count increments require insertions.
func (s *stream) feedback(p []byte) (int, Code) {
	for i, b := range p {
		if s.used == 0 {
			if b&0xc0 != 0x40 {
				return i, DecoderStreamError
			}
			if b != 0x7f {
				return i + 1, 0
			}
			s.used++
		} else {
			if s.used > 9 || s.used == 9 && b >= 64 {
				return i, DecoderStreamError
			}
			if b < 128 {
				s.used = 0
				return i + 1, 0
			}
			s.used++
		}
	}
	return len(p), 0
}
