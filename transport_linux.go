// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import q "code.hybscloud.com/zqic"

// Keep transport callbacks off the public connection handle.
type transport struct{ *Conn }

func (transport) OnConnection(*q.ConnState) {}
func (t transport) OnConnectionClose(_ *q.ConnState, _ uint64, _ []byte) {
	if t.f != nil {
		t.fail(t.f.CloseCause())
	}
}

func (t transport) OnStream(_ *q.ConnState, id q.StreamID) {
	if t.cause != nil {
		return
	}
	if !t.config.Server && t.config.WebTransport == nil && id.Type() == q.StreamBidi {
		t.closeWith(StreamCreationError)
		return
	}
	s := t.free()
	if s == nil {
		t.closeWith(ExcessiveLoad)
		return
	}
	if err := s.bind(t.Conn, id, unknown); err != nil {
		t.closeWith(InternalError)
	}
}

// Reader mode handles data and reset delivery.
func (transport) OnStreamData(*q.ConnState, q.StreamID, []byte, bool) {}
func (transport) OnStreamReset(*q.ConnState, q.StreamID, uint64)      {}

// A reset can replace buffered input without another readable notification.
// After SETTINGS only the pending parent can be waiting for a WebTransport reply.
func (t transport) OnReceiveFinalSize(_ *q.ConnState, id q.StreamID, _ uint64) {
	if t.cause != nil || !t.config.Server || t.config.WebTransport == nil || id&3 != 0 {
		return
	}
	if !t.settings {
		if s := t.find(id); s != nil && s.pause == waitSettings {
			s.cancelIfReset()
		}
		return
	}
	if s := t.parent; s != nil && s.id == id && s.pause == waitConnect {
		s.cancelIfReset()
	}
}

func (t transport) OnStopSending(_ *q.ConnState, id q.StreamID, code uint64) {
	if t.cause != nil {
		return
	}
	s := t.find(id)
	if s == nil && id.Type() == q.StreamUni {
		for i := range t.started {
			if t.control[i].writer.ID() == id {
				t.closeWith(ClosedCriticalStream)
				return
			}
		}
		return
	}
	if s != nil && s.cause == nil && s.stop == nil {
		pending := t.config.WebTransport != nil && id&3 == 0 && t.sessionPending(id, s)
		s.stop = Code(code)
		if pending {
			// A stopped server reply ends admission. A client can still
			// receive an HTTP refusal on the same stream.
			if t.config.Server && t.parent == s {
				s.cancel(s.stop)
				return
			}
			t.discardPending(id)
		}
		s.mark()
	}
}

func (t transport) OnDatagram(_ *q.ConnState, p []byte) {
	if t.cause == nil {
		t.datagramIn(p)
	}
}

func (c *Conn) readable(r q.StreamReader) {
	if s := c.find(r.ID()); s != nil && s.pause == flowing && !s.rxDone {
		s.read = true
		s.mark()
	}
}

func (c *Conn) writable(w q.StreamWriter) {
	for i := range c.started {
		if a := &c.control[i]; a.writer.ID() == w.ID() {
			a.ready = true
			c.mark()
			return
		}
	}
	if s := c.find(w.ID()); s != nil && s.tx.busy {
		s.startWrite()
	}
}
