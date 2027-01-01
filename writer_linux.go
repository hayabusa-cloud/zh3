// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"runtime"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
)

type command struct {
	rawDone         wt.Result
	buf             []byte
	prefix          [16]byte
	cursor          wire.Cursor
	data            []byte
	allow           cove.Req[Exchange]
	done            Result
	busy, fin, body bool
}

func (t *command) begin(kind uint64, data []byte, allow cove.Req[Exchange], done Result) {
	t.cursor = wire.Cursor{Header: len(wire.AppendHeader(t.prefix[:0], kind, len(data)))}
	t.data, t.allow, t.done = data, allow, done
	t.busy, t.body = true, kind == wire.Data
}

func (s *stream) startWrite() { s.write = true; s.mark() }

func (s *stream) send() {
	s.write = false
	t := &s.tx
	if !t.busy {
		return
	}
	if s.kind == child && s.c.sessionFor(uint64(s.sessionID)) == nil {
		s.cancel(Code(wt.Gone))
		return
	}
	if t.allow != nil && !t.allow(s.exchange()) {
		s.cancel(RequestCancelled)
		return
	}
	if !s.hasWriter {
		w, err := s.c.f.StreamWriter(s.id)
		if err != nil {
			s.txDone = true
			s.complete(err)
			return
		}
		s.writer, s.hasWriter = w, true
	}
	if t.fin {
		err := s.writer.CloseWrite()
		s.txDone = true
		s.complete(err)
		return
	}
	// Offer at most one header and one bounded body span in this turn.
	for range 2 {
		var p []byte
		if t.cursor.Offset < t.cursor.Header {
			p = t.prefix[t.cursor.Offset:t.cursor.Header]
		} else {
			p = t.data[t.cursor.Observe():]
			size := 16384
			if s.hint.Incremental {
				size = 4096
			}
			p = p[:min(len(p), size)]
		}
		n, err := s.writer.Write(p)
		t.cursor = t.cursor.Step(n)
		if err == iox.ErrWouldBlock {
			return
		}
		if err != nil {
			s.txDone = true
			s.complete(err)
			return
		}
		if t.cursor.Offset == t.cursor.Header+len(t.data) {
			s.complete(nil)
			return
		}
		if t.cursor.Offset > t.cursor.Header {
			break
		}
	}
	s.startWrite()
}

func (s *stream) complete(err error) {
	t := &s.tx
	if !t.busy {
		return
	}
	done, loan, n := t.done, t.data, 0
	raw := t.rawDone
	t.rawDone = nil
	if t.body {
		n = t.cursor.Observe()
	}
	t.busy, t.body, t.fin = false, false, false
	t.cursor = wire.Cursor{}
	t.done, t.allow, t.data = nil, nil, nil
	// Publishing acceptance may immediately admit a close command.
	// Only the command claimed above can commit its own FIN.
	closing := s.closing
	if s.accepting && err == nil {
		s.publish()
	}
	if closing && err == nil && !s.txDone {
		err = s.writer.CloseWrite()
		s.txDone = true
		s.releaseSession(err, 0, "")
	}
	// The owner handles STOP_SENDING even when no command is pending.
	if err != nil && (s.accepting || s.connect == wtConnect && s.stop == nil) {
		s.cancel(err)
	}
	if raw != nil {
		raw(s.childHandle(), n, childError(err))
	}
	if done != nil {
		done(s.exchange(), n, err)
	}
	runtime.KeepAlive(loan)
	if s.controlBlocked && !t.busy && err == nil && s.c.sessionFor(uint64(s.id)) == s {
		s.controlBlocked = false
		if fn := s.c.config.WebTransport.OnControlReady; fn != nil {
			fn(s.session())
		}
	}
}
