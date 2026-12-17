// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"context"
	"time"

	"code.hybscloud.com/urex"
)

// A callback can set a deadline after the driver's timer scan and before
// the next write in the same visit. Only the setter needs a fresh clock.
func alreadyDue(t time.Time) bool { return !t.IsZero() && time.Until(t) <= 0 }

// Each preparation has a distinct address. Remove the mark before the
// visit so a callback can requeue itself behind the detached batch.
func (c *Conn) mark() {
	if c.queued || c.retired {
		return
	}
	b := c.b
	c.queued = true
	if b.tail != nil {
		b.tail.next = c
	} else {
		b.head = c
	}
	b.tail = c
	b.ready++
	_ = b.driver.Wake()
}

func (b *Binding) step(now time.Time, stopping bool) urex.DriverState {
	if stopping && !b.stopping {
		b.stopping = true
		b.shutdown()
	}
	for _, c := range b.slots {
		if c != nil && c.cause == nil && !c.nextExpiry.IsZero() && !now.Before(c.nextExpiry) {
			c.nextExpiry = time.Time{}
			if !c.earlyUntil.IsZero() {
				if !now.Before(c.earlyUntil) {
					c.earlyUntil = time.Time{}
				} else {
					c.track(c.earlyUntil)
				}
			}
			for i := range c.streams {
				s := &c.streams[i]
				if s.c != nil {
					s.expire(now)
					if s.cause == nil {
						c.track(s.deadline)
					}
				}
			}
		}
		if c != nil && !c.deadline.IsZero() && !now.Before(c.deadline) {
			c.Abort(context.DeadlineExceeded)
		}
	}
	for range min(b.ready, b.opts.Batch) {
		c := b.head
		b.head = c.next
		if b.head == nil {
			b.tail = nil
		}
		b.ready--
		c.next, c.queued = nil, false
		if c.cause != nil {
			if c.abort {
				_ = c.ref.Abort(c.cause)
			} else if c.closeCode != 0 && c.f != nil {
				_ = c.f.Close(uint64(c.closeCode), nil, now)
			}
			c.retire()
			continue
		}
		if c.f != nil {
			c.now = now
			c.visit()
		}
	}
	state := urex.DriverState{Ready: b.ready > 0, Retired: stopping && b.ready == 0}
	for _, c := range b.slots {
		if c != nil && !c.nextExpiry.IsZero() && (state.Deadline.IsZero() || c.nextExpiry.Before(state.Deadline)) {
			state.Deadline = c.nextExpiry
		}
		if c != nil && !c.deadline.IsZero() && (state.Deadline.IsZero() || c.deadline.Before(state.Deadline)) {
			state.Deadline = c.deadline
		}
	}
	return state
}

func (b *Binding) shutdown() {
	for _, c := range b.slots {
		if c != nil {
			c.fail(urex.ErrClosed)
		}
	}
}
