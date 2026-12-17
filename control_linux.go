// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
	q "code.hybscloud.com/zqic"
)

type critical struct {
	writer q.StreamWriter
	buf    [64]byte
	n, off int
	ready  bool
}

func (c *Conn) start() bool {
	for c.started < len(c.control) {
		stream, err := c.f.OpenUniStream()
		if err != nil {
			// RFC 9114 section 6.2 requires credit for all three streams
			// before any application stream can consume a slot.
			if err == q.ErrStreamLimit {
				c.closeWith(GeneralError)
			} else {
				c.Abort(err)
			}
			return false
		}
		w := &c.control[c.started]
		w.writer, err = c.f.StreamWriter(stream.ID)
		if err != nil {
			c.Abort(err)
			return false
		}
		w.buf[0] = [...]byte{0, 2, 3}[c.started]
		w.n = 1
		if c.started == 0 {
			s := Settings{MaxFields: fieldLimit, Connect: c.config.Server && c.config.ExtendedConnect, Datagram: c.config.Datagrams, WebTransport: c.config.WebTransport != nil}
			p := s.Append(w.buf[3:3])
			w.buf[1], w.buf[2] = 4, byte(len(p))
			w.n += 2 + len(p)
		}
		c.started++
		c.flush(w)
		if c.cause != nil {
			return false
		}
	}
	return true
}

func (c *Conn) flush(w *critical) {
	w.ready = false
	n, err := w.writer.Write(w.buf[w.off:w.n])
	w.off += n
	if w == &c.control[0] && w.off == w.n {
		c.settingsWritten = true
		if c.controlBlocked && err == nil {
			c.controlBlocked = false
			if fn := c.config.OnControlReady; fn != nil {
				fn(c)
			}
		}
	}
	if err != nil && err != iox.ErrWouldBlock {
		c.closeWith(ClosedCriticalStream)
	}
}

// GoAway sends a nonincreasing request stream cutoff from a server or
// a push ID cutoff from a client. A server cannot exclude a request it
// has started processing. ErrWouldBlock leaves the cutoff unchanged.
func (c *Conn) GoAway(cut uint64) error {
	if c.cause != nil {
		return ErrClosed
	}
	if !c.opened || cut > q.MaxVarint || c.config.Server && (cut%4 != 0 || cut < c.minCut) || c.sentAway && cut > c.sentCut {
		return ErrState
	}
	w := &c.control[0]
	if w.off < w.n {
		c.controlBlocked = true
		return iox.ErrWouldBlock
	}
	b := wire.AppendHeader(w.buf[:0], wire.GoAway, q.VarintLen(cut))
	w.n = len(q.AppendVarint(b, cut))
	w.off = 0
	w.ready = true
	c.sentAway, c.sentCut = true, cut
	if c.config.Server {
		c.rejectFrom(cut)
	}
	c.mark()
	return nil
}

func (c *Conn) excluded(id q.StreamID) bool {
	if c.config.Server {
		return c.sentAway && uint64(id) >= c.sentCut
	}
	return c.recvAway && uint64(id) >= c.recvCut
}

// Unknown streams still need classification. An established session can
// keep receiving WebTransport streams with IDs above the HTTP cutoff.
func (c *Conn) rejectFrom(cut uint64) {
	if uint64(c.earlyID) >= cut {
		c.earlyUntil = time.Time{}
	}
	for i := range c.streams {
		s := &c.streams[i]
		switch {
		case s.kind == request && uint64(s.id) >= cut:
			s.cancel(RequestRejected)
		case s.kind == early && uint64(s.sessionID) >= cut:
			s.cancel(Code(wt.Rejected))
		}
	}
}

func (s *stream) controlFrame(p []byte) Code {
	c := s.c
	switch s.frame.Type {
	case wire.UpdateRequest:
		if c.config.Priorities {
			return c.updatePriority(p)
		}
	case wire.UpdatePush:
		if c.config.Priorities {
			return IDError
		}
	case wire.SettingsFrame:
		settings, status := wire.ParseSettings(p)
		switch status {
		case wire.SettingsTruncated:
			return FrameError
		case wire.SettingsInvalid:
			return SettingsError
		}
		if settings.Datagram {
			if _, ok := c.f.MaxDatagramPayload(); !ok {
				return SettingsError
			}
		}
		c.peer, c.settings = settings, true
		for i := range c.streams {
			c.streams[i].resume(waitSettings)
		}
		if fn := c.config.OnSettings; fn != nil {
			fn(c, settings)
		}
	case wire.GoAway:
		id, n := q.ConsumeVarint(p)
		if n == 0 || n != len(p) {
			return FrameError
		}
		if !c.config.Server && id%4 != 0 || c.recvAway && id > c.recvCut {
			return IDError
		}
		c.recvAway, c.recvCut = true, id
		if !c.config.Server {
			c.rejectFrom(id)
			c.signal()
		}
		if fn := c.config.OnGoAway; fn != nil {
			fn(c, id)
		}
	case 3, 13:
		id, n := q.ConsumeVarint(p)
		if n == 0 || n != len(p) {
			return FrameError
		}
		if s.frame.Type == 3 {
			return IDError
		}
		if s.frame.Type == 13 {
			if c.maxPushSet && id < c.maxPush {
				return IDError
			}
			c.maxPush, c.maxPushSet = id, true
		}
	}
	return 0
}
