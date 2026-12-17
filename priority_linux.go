// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/wire"
	q "code.hybscloud.com/zqic"
)

// Priority is an HTTP scheduling hint. Urgency zero has the highest
// precedence. The default urgency is three.
type Priority = wire.Priority

// Priority reports the current request hint. An update supersedes the
// original request field, even if the update arrived first.
func (x Exchange) Priority() Priority {
	if !x.live() {
		return wire.DefaultPriority()
	}
	return x.s.priority
}

// SetPriority replaces a client's request hint. A busy control writer
// returns ErrWouldBlock without changing the priority.
func (x Exchange) SetPriority(v Priority) error {
	if !x.live() {
		return ErrClosed
	}
	s, c := x.s, x.s.c
	if c.config.Server || !c.config.Priorities || v.Urgency > 7 {
		return ErrState
	}
	w := &c.control[0]
	if w.off != w.n {
		c.controlBlocked = true
		return iox.ErrWouldBlock
	}
	n := q.VarintLen(x.ID()) + 3
	if v.Incremental {
		n += 3
	}
	b := wire.AppendHeader(w.buf[:0], wire.UpdateRequest, n)
	b = q.AppendVarint(b, x.ID())
	b = append(b, 'u', '=', '0'+v.Urgency)
	if v.Incremental {
		b = append(b, ',', ' ', 'i')
	}
	w.n, w.off, w.ready = len(b), 0, true
	s.priority = v
	c.mark()
	return nil
}

func (c *Conn) updatePriority(p []byte) Code {
	v, n := q.ConsumeVarint(p)
	if n == 0 {
		return FrameError
	}
	if v&3 != 0 {
		return IDError
	}
	id := q.StreamID(v)
	vprio, ok := wire.ParsePriority(p[n:])
	if !ok {
		return 0
	}
	// A pending ID has no live stream. Only a miss needs a stream lookup.
	if c.hints.Update(id, vprio) {
		return 0
	}
	if s := c.find(id); s != nil {
		if s.kind != unknown && s.kind != request {
			return IDError
		}
		s.priority, s.updated = vprio, true
	}
	return 0
}

func (s *stream) initialPriority(fields []Field) {
	if !s.c.config.Priorities || s.updated {
		return
	}
	p := wire.DefaultPriority()
	for _, f := range fields {
		if f.Name != "priority" {
			continue
		}
		// A single empty dictionary leaves the default. Among multiple
		// lines, the implicit comma makes an empty line a missing member.
		if f.Value == "" {
			return
		}
		var valid bool
		p, valid = wire.MergePriority(p, f.Value)
		if !valid {
			return
		}
	}
	s.priority = p
}

// Alternate a preferred write with FIFO service. At least one original
// head is visited every two steps even under a continuous urgent load.
// The lookahead bounds scheduling work independently of configured slots.
func (c *Conn) pick() *stream {
	s := c.first
	if s == nil || s.next == nil || !c.config.Priorities {
		return s
	}
	if c.fifo {
		c.fifo = false
		return s
	}
	var prev, before *stream
	best := uint8(8)
	probe := s
	for range 8 {
		if probe == nil {
			break
		}
		if probe.critical() || probe.cause != nil {
			before = prev
			break
		}
		if probe.write {
			v := probe.priority
			if probe.kind == child && c.parent != nil {
				v = c.parent.priority
			}
			if v.Urgency < best {
				best, before = v.Urgency, prev
			}
		}
		prev, probe = probe, probe.next
	}
	if before == nil {
		return s
	}
	chosen := before.next
	before.next = chosen.next
	if chosen == c.last {
		c.last = before
	}
	chosen.next = s
	c.first = chosen
	c.fifo = true
	return chosen
}
