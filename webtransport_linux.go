// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"encoding/binary"
	"time"
	"unicode/utf8"
	"unsafe"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
	q "code.hybscloud.com/zqic"
)

type sessionPort struct{ *Conn }

const earlyTimeout = 5 * time.Second

// Fragments and the transition from a partial ID to a pending CONNECT
// share the deadline of the first wait.
func (s *stream) boundEarlyWait() {
	if s.deadline.IsZero() {
		s.deadline = s.c.now.Add(earlyTimeout)
		s.c.track(s.deadline)
	}
}

type sessionState struct {
	offers       wire.Protocols
	childWait    [2]uint64
	parent       *stream
	earlyStreams int // slots of kind early, until attachment or retirement
	early        [2048]byte
	earlyID      q.StreamID
	earlyN       int
	earlyUntil   time.Time
}

type associationState struct {
	accepting, accepted, closing, receivedClose bool
	controlBlocked                              bool
	awaiting                                    int
	sessionID                                   q.StreamID
	capsule                                     wire.Capsule
	localChild                                  bool
}

func (c *Conn) negotiated() bool {
	return c.config.WebTransport != nil && c.peer.WebTransport && c.peer.Datagram &&
		(c.config.Server || c.peer.Connect) && c.f.PeerSupportsReliableReset() && c.settingsSent()
}

func (s *stream) session() wt.Session    { return wt.NewSession(sessionPort{s.c}, uint64(s.id)) }
func (s *stream) childHandle() wt.Stream { return wt.NewStream(sessionPort{s.c}, uint64(s.id)) }

func (c *Conn) liveSession() *stream {
	s := c.parent
	if c.cause != nil || s == nil || !s.accepted || s.closing || s.cause != nil || s.stop != nil {
		return nil
	}
	return s
}

func (c *Conn) sessionFor(id uint64) *stream {
	if s := c.liveSession(); s != nil && uint64(s.id) == id {
		return s
	}
	return nil
}

// Only a server can receive an association before the CONNECT stream.
// Recheck an existing request before reserving or retaining early input.
func (c *Conn) sessionPending(id q.StreamID, s *stream) bool {
	if s == nil {
		return c.config.Server && !c.requests.Bound(id)
	}
	if s.cause != nil || s.stop != nil || s.cancelIfReset() {
		return false
	}
	return s.unclassifiedRequest() || s == c.parent && !s.accepted
}

// Only the pending parent owns the offer. Field validation bounds all
// choices together by fieldLimit, including repeated list fields.
func (c *Conn) offerProtocols(fields []Field) bool {
	c.offers = c.offers[:0]
	want := c.config.WebTransport.Protocol
	found := false
	for _, f := range fields {
		if f.Name != "wt-available-protocols" {
			continue
		}
		match, valid := c.offers.Offer(f.Value, want)
		if !valid {
			return want == ""
		}
		found = found || match
	}
	return found || want == ""
}

func (c *Conn) acceptsProtocol(fields []Field) bool {
	want := c.config.WebTransport.Protocol
	var selected string
	var present bool
	for _, f := range fields {
		if f.Name != "wt-protocol" {
			continue
		}
		value, valid := wire.Protocol(f.Value)
		if present || !valid {
			// Ignore a malformed response field when negotiation is optional.
			// A server must never generate one.
			return !c.config.Server && want == ""
		}
		selected, present = value, true
	}
	if !present {
		return want == ""
	}
	if want != "" {
		return selected == want
	}
	return c.offers.Contains(selected)
}

func (s *stream) retireChildren() {
	s.c.childWait = [2]uint64{}
	s.c.takeEarlyDatagram(s.id)
	s.c.cancelSessionStreams(s.id)
}

func (c *Conn) takeEarlyDatagram(id q.StreamID) bool {
	if c.earlyID != id || c.earlyUntil.IsZero() {
		return false
	}
	c.earlyUntil = time.Time{}
	return true
}

// Once id cannot become a session, release its waits and report whether
// a datagram needs the request's grant. Other sessions keep their wakes.
func (c *Conn) discardPending(id q.StreamID) bool {
	if c.earlyStreams != 0 {
		c.cancelSessionStreams(id)
	}
	return c.takeEarlyDatagram(id)
}

func (c *Conn) cancelSessionStreams(id q.StreamID) {
	for i := range c.streams {
		x := &c.streams[i]
		if x.c != nil && (x.kind == child || x.kind == early) && x.sessionID == id {
			x.cancel(Code(wt.Gone))
		}
	}
}

func (s *stream) releaseSession(err error, code uint32, reason string) {
	c := s.c
	if c.parent != s {
		return
	}
	c.parent = nil
	c.offers = c.offers[:0]
	if !s.accepted {
		// Only a published session can own active children or opening waits.
		c.discardPending(s.id)
		return
	}
	s.retireChildren()
	s.accepted = false
	if fn := c.config.WebTransport.OnClose; fn != nil {
		fn(s.session(), code, reason, err)
	}
}

func (s *stream) publish() {
	c := s.c
	s.accepting = false
	s.tunnel = true
	if s.connect == rawConnect {
		// Request Content-Length no longer bounds tunnel DATA (RFC 9114 §4.4).
		req := &s.out
		if c.config.Server {
			req = &s.in
		}
		if req.phase == fixedBody {
			*req = message{phase: openBody}
		}
		return
	}
	s.resume(waitConnect)
	if s.connect != wtConnect {
		return
	}
	s.accepted = true
	c.offers = c.offers[:0]
	h := c.config.WebTransport
	if fn := h.OnSession; fn != nil {
		fn(s.session())
	}
	if c.sessionFor(uint64(s.id)) == nil {
		return
	}
	if c.earlyStreams != 0 {
		for i := range c.streams {
			x := &c.streams[i]
			if x.kind == early && x.sessionID == s.id {
				x.resume(waitSession)
			}
		}
	}
	if c.takeEarlyDatagram(s.id) {
		if fn := h.OnDatagram; fn != nil {
			fn(s.session(), c.early[:c.earlyN:c.earlyN])
		}
	}
}

func (s *stream) allowSession(h section, fields []Field) Code {
	c := s.c
	w := c.config.WebTransport
	if w.Allow == nil || !w.Allow(h.path, h.origin) || !c.offerProtocols(fields) {
		s.refuseSession(wtPolicyRefused)
		if err := s.exchange().Headers(forbidden, finishRejected); err != nil {
			return MessageError
		}
	}
	return 0
}

// The server discards optimistic input. The client can read the HTTP body.
func (s *stream) refuseSession(mode connectMode) {
	s.connect = mode
	s.releaseSession(ErrClosed, 0, "")
	s.resume(waitConnect)
}

var forbidden = []Field{{Name: ":status", Value: "403"}}

func finishRejected(x Exchange, _ int, err error) {
	if err == nil {
		_ = x.Finish(nil)
	}
}

func (p sessionPort) TryDatagram(id uint64, b []byte) error {
	if s := p.sessionFor(id); s != nil {
		return s.exchange().Datagram(b)
	}
	return ErrClosed
}

func (p sessionPort) Capsule(id uint64, close bool, code uint32, msg string) error {
	s := p.sessionFor(id)
	if s == nil || s.txDone {
		return ErrClosed
	}
	if s.tx.busy {
		s.controlBlocked = true
		return iox.ErrWouldBlock
	}
	if len(msg) > 1024 || !utf8.ValidString(msg) {
		return MessageError
	}
	b := s.tx.buf[:0]
	if close {
		b = wire.AppendHeader(b, wt.Close, 4+len(msg))
		b = binary.BigEndian.AppendUint32(b, code)
		b = append(b, msg...)
	} else {
		b = wire.AppendHeader(b, wt.Drain, 0)
	}
	s.closing = close
	s.tx.begin(wire.Data, b, nil, nil)
	s.startWrite()
	return nil
}

func (s *stream) capsules(p []byte) (int, Code) {
	n, b, done := s.capsule.Take(p)
	if !done && !s.capsule.Payload {
		return n, 0 // incomplete header
	}
	switch s.capsule.Type {
	case 0: // DATAGRAM (RFC 9297 §3.5)
		fn := s.c.config.WebTransport.OnDatagram
		if fn == nil || s.c.liveSession() != s {
			break
		}
		// CONNECT has no further field sections after a 2xx response.
		if msg := s.capsule.Datagram(s.readBuf, b); msg != nil {
			fn(s.session(), msg)
		}
	case wt.Close:
		if s.capsule.Size-s.capsule.Left > 1028 {
			return n, MessageError
		}
		v := s.capsule.Collect(s.readBuf, b)
		if !done {
			break
		}
		if len(v) < 4 || !utf8.Valid(v[4:]) {
			return n, MessageError
		}
		s.receivedClose = true
	case wt.Drain:
		if len(b) != 0 {
			return n, MessageError
		}
		if done {
			if fn := s.c.config.WebTransport.OnDrain; fn != nil {
				fn(s.session())
			}
		}
	}
	return n, 0
}

// zqic has already reset a stopped writer. Leave the reader open for FIN.
func (s *stream) cancelConnectReply() {
	if !s.txDone && s.stop == nil && !s.closing {
		s.cancel(RequestCancelled)
	}
}

// The valid capsule supplies the session result. A trailing byte changes
// the CONNECT stream error without erasing the peer's code and reason.
func (s *stream) peerClose(trailing bool) {
	if trailing {
		s.cancel(MessageError)
	} else {
		s.cancelConnectReply()
	}
	v := s.readBuf[:s.capsule.Size]
	reason := unsafe.String(unsafe.SliceData(v[4:]), len(v)-4)
	s.releaseSession(nil, binary.BigEndian.Uint32(v), reason)
}

func (c *Conn) incomingDatagram(id q.StreamID, s *stream, p []byte) {
	if s != nil && s == c.liveSession() {
		if fn := c.config.WebTransport.OnDatagram; fn != nil {
			fn(s.session(), p[:len(p):len(p)])
		}
		return
	}
	if c.config.WebTransport == nil || c.excluded(id) || !c.sessionPending(id, s) {
		return
	}
	if len(p) > len(c.early) {
		return
	}
	// The first datagram can predate SETTINGS and the parent. Keep it
	// only while its request can still establish a session.
	if !c.earlyUntil.IsZero() && (c.earlyID == id || c.sessionPending(c.earlyID, c.find(c.earlyID))) {
		return
	}
	c.earlyID = id
	c.earlyN = copy(c.early[:], p)
	// A transport callback can precede the first HTTP visit after an idle gap.
	c.earlyUntil = time.Now().Add(earlyTimeout)
	c.track(c.earlyUntil)
	c.mark()
}
