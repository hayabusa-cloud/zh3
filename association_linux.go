// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/wt"
	q "code.hybscloud.com/zqic"
)

func (p sessionPort) OpenChild(id uint64, uni bool) (wt.Stream, error) {
	c := p.Conn
	if c.sessionFor(id) == nil {
		return wt.Stream{}, ErrClosed
	}
	typ := q.StreamBidi
	if uni {
		typ = q.StreamUni
	}
	s, err := c.streamSlot(typ, c.children)
	if err == iox.ErrWouldBlock {
		if c.childWait[typ] == 0 {
			c.serial++
			c.childWait[typ] = c.serial
		}
		return wt.Stream{}, err
	}
	c.childWait[typ] = 0
	if err != nil {
		return wt.Stream{}, err
	}
	var st *q.Stream
	if uni {
		st, err = c.f.OpenUniStream()
	} else {
		st, err = c.f.OpenStream()
	}
	if err != nil {
		return wt.Stream{}, err
	}
	w, err := c.f.StreamWriter(st.ID)
	if err != nil {
		c.Abort(err)
		return wt.Stream{}, err
	}
	var prefix [10]byte
	h := wt.Prefix(prefix[:0], id, uni)
	if _, err = w.Write(h); err == nil {
		err = w.RequireReliablePrefix(uint64(len(h)))
	}
	if err != nil {
		c.Abort(err)
		return wt.Stream{}, err
	}
	if uni {
		s.c, s.id, s.kind, s.rxDone = c, st.ID, child, true
	} else if err := s.bind(c, st.ID, child); err != nil {
		c.Abort(err)
		return wt.Stream{}, err
	}
	s.sessionID, s.writer, s.hasWriter, s.localChild = q.StreamID(id), w, true, true
	c.children++
	return s.childHandle(), nil
}

// Merge the request FIFO with at most one wait per stream type. A class
// without credit yields to the others. New waits belong to a later visit.
func (c *Conn) wakeOpeners() {
	last := c.serial
	first, second := q.StreamBidi, q.StreamUni
	if c.childWait[first] > c.childWait[second] {
		first, second = second, first
	}
	for _, typ := range [...]q.StreamType{first, second} {
		id := c.childWait[typ]
		if id == 0 || id > last {
			continue
		}
		c.wakeRequests(id, nil)
		if c.cause != nil {
			return
		}
		parent := c.liveSession()
		if parent == nil || c.childWait[typ] != id {
			continue
		}
		if _, err := c.streamSlot(typ, c.children); err == iox.ErrWouldBlock {
			continue
		}
		c.childWait[typ] = 0
		if fn := c.config.WebTransport.OnStreamAvailable; fn != nil {
			fn(parent.session(), typ == q.StreamUni)
			if c.cause != nil {
				return
			}
		}
	}
	c.wakeRequests(last, nil)
}

func (s *stream) associate(p []byte) (int, Code) {
	id, n, ok := s.prefix.Take(p)
	if !ok {
		return n, 0
	}
	if id&3 != 0 {
		return n, IDError
	}
	c := s.c
	s.kind, s.sessionID = early, q.StreamID(id)
	c.earlyStreams++
	if c.excluded(s.sessionID) {
		s.cancel(Code(wt.Rejected))
		return n, 0
	}
	if c.sessionFor(id) != nil {
		return n, s.attach()
	}
	if !c.sessionPending(s.sessionID, c.find(s.sessionID)) {
		s.cancel(Code(wt.Gone))
		return n, 0
	}
	s.pause = waitSession
	s.boundEarlyWait()
	return n, 0
}

func (s *stream) attach() Code {
	c := s.c
	session := c.sessionFor(uint64(s.sessionID))
	if session == nil {
		s.cancel(Code(wt.Gone))
		return 0
	}
	if !s.txDone && s.stop == nil {
		w, err := c.f.StreamWriter(s.id)
		if err == nil {
			err = w.RequireReliablePrefix(0)
		}
		if err != nil {
			return InternalError
		}
		s.writer, s.hasWriter = w, true
	}
	c.earlyStreams--
	s.kind, s.deadline = child, time.Time{}
	if fn := c.config.WebTransport.OnStream; fn != nil {
		fn(session.session(), s.childHandle())
	}
	// A peer can stop the reply before sending its association. The
	// application needs the stream handle before it can observe that stop.
	if s.txDone && s.stop != nil && s.cause == nil && c.cause == nil {
		s.notifyStop()
	}
	return 0
}

func (s *stream) notifyStop() {
	if fn := s.c.config.WebTransport.OnStop; fn != nil {
		fn(s.childHandle(), childError(s.stop))
	}
}

func (s *stream) raw(p []byte) (int, Code) {
	if s.c.sessionFor(uint64(s.sessionID)) == nil {
		s.cancel(Code(wt.Gone))
		return 0, 0
	}
	n := len(p)
	if fn := s.c.config.WebTransport.OnData; fn != nil {
		n = fn(s.childHandle(), p[:n:n])
		if n < 0 || n > len(p) {
			return 0, MessageError
		}
		if n < len(p) {
			s.pause = waitConsumer
		}
	}
	return n, 0
}

func (p sessionPort) stream(id uint64) *stream {
	s := p.find(q.StreamID(id))
	if s == nil || s.kind != child || s.cause != nil || p.sessionFor(uint64(s.sessionID)) == nil {
		return nil
	}
	return s
}

func (p sessionPort) SendChild(id uint64, b []byte, fin bool, done wt.Result) error {
	s := p.stream(id)
	if s == nil || s.txDone || s.stop != nil {
		return ErrClosed
	}
	if s.tx.busy {
		return iox.ErrWouldBlock
	}
	s.tx.busy, s.tx.fin, s.tx.body = true, fin, !fin
	s.tx.rawDone, s.tx.data = done, b
	s.startWrite()
	return nil
}

func (p sessionPort) ResetChild(id uint64, code uint32, stop bool) error {
	s := p.stream(id)
	if s == nil {
		return ErrClosed
	}
	if stop {
		if s.rxDone || s.stopRead != nil {
			return ErrClosed
		}
		s.stopRead = wt.ResetError(code)
	} else {
		if s.txDone || s.stop != nil {
			return ErrClosed
		}
		if err := s.writer.ResetWrite(wt.Map(code)); err != nil {
			return err
		}
		s.stop = wt.ResetError(code)
	}
	s.mark()
	return nil
}

func (p sessionPort) ResumeChild(id uint64) {
	if s := p.stream(id); s != nil {
		s.exchange().Resume()
	}
}

func childError(err error) error {
	var code uint64
	switch e := err.(type) {
	case q.StreamResetError:
		code = e.Code
	case Code:
		code = uint64(e)
	default:
		return err
	}
	if n, ok := wt.Unmap(code); ok {
		return wt.ResetError(n)
	}
	return err
}
