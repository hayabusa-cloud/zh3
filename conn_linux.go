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

// Settings describes the HTTP extensions advertised by the peer.
type Settings = wire.Settings

type protocol struct {
	requests wire.RequestWindow
	fifo     bool
	sessionState
	children                        int
	settingsWritten, controlBlocked bool
	streams                         []stream
	first, last                     *stream
	active                          int
	control                         [3]critical
	started                         int
	criticalSeen                    [4]bool
	peer                            Settings
	settings                        bool
	fields                          [fieldLimit / 32]Field
	arena                           [fieldLimit]byte
	datagram                        [2048]byte
	minCut, sentCut, recvCut        uint64
	sentAway, recvAway              bool
	notifyWait                      bool
	freeWait                        uint16
	waiters                         []waiter
	serial                          uint64
	openWake                        func()
	closeCode                       Code
	now, nextExpiry                 time.Time
	maxPush                         uint64
	maxPushSet                      bool
}

type kind uint8

const (
	unknown kind = iota
	request
	control
	encoder
	decoder
	discard
	association
	early
	child
)

// Each pause has one owner. A consumer wake cannot authorize a tunnel
// or make an early stream visible before its session is published.
type pauseReason uint8

const (
	flowing pauseReason = iota
	waitConsumer
	waitSettings
	waitConnect
	waitSession
)

func (s *stream) resume(reason pauseReason) {
	if s.pause == reason {
		s.pause = flowing
		s.read = true
		s.mark()
	}
}

type stream struct {
	pause     pauseReason
	hint      wire.PriorityHint
	connect   connectMode
	datagrams bool
	associationState
	stopRead                error
	c                       *Conn
	id                      q.StreamID
	kind                    kind
	next                    *stream
	queued, read, write     bool
	rxDone, txDone          bool
	head, tunnel, hasWriter bool
	reader                  q.StreamReader
	writer                  q.StreamWriter
	in, out                 message
	prefix                  wire.Number
	frame                   wire.Frame
	started, body           bool
	readBuf                 []byte
	used                    int
	tx                      command
	deadline                time.Time
	cause, stop             error
}

func (c *Conn) track(t time.Time) {
	if !t.IsZero() && (c.nextExpiry.IsZero() || t.Before(c.nextExpiry)) {
		c.nextExpiry = t
	}
}

func (c *Conn) setup() {
	n := c.b.opts.Streams
	if c.config.Server && (c.config.Priorities || c.config.WebTransport != nil) {
		c.requests = wire.NewRequestWindow(n)
	}
	slots := 3 + 2*n
	if w := c.config.WebTransport; w != nil {
		slots += 2 * n
		if w.Protocol == "" {
			c.offers = make(wire.Protocols, 0, fieldLimit)
		}
	}
	c.streams = make([]stream, slots)
	// Keep byte storage out of the hot metadata and reuse it without
	// clearing a complete field section each time a slot retires.
	storage := make([][fieldLimit]byte, 2*slots)
	for i := range c.streams {
		c.streams[i].readBuf = storage[i*2][:]
		c.streams[i].tx.buf = storage[i*2+1][:]
	}
	if !c.config.Server {
		// Slot zero links the head and tail. The other slots start free.
		c.waiters = make([]waiter, n+1)
		for i := n; i > 0; i-- {
			c.waiters[i].next = c.freeWait
			c.freeWait = uint16(i)
		}
	}
	c.peer.MaxFields = q.MaxVarint
	c.openWake = c.signal
}

func (c *Conn) find(id q.StreamID) *stream {
	for i := range c.streams {
		s := &c.streams[i]
		if s.c != nil && s.id == id {
			return s
		}
	}
	return nil
}

func (c *Conn) free() *stream {
	for i := range c.streams {
		if c.streams[i].c == nil {
			return &c.streams[i]
		}
	}
	return nil
}

func (s *stream) mark() {
	if s.queued || s.c.cause != nil {
		return
	}
	c := s.c
	s.queued = true
	if c.last == nil {
		c.first = s
	} else {
		c.last.next = s
	}
	c.last = s
	c.mark()
}

func (s *stream) bind(c *Conn, id q.StreamID, kind kind) error {
	s.c, s.id, s.kind = c, id, kind
	s.hint = c.requests.Bind(id)
	r, err := c.f.StreamReader(id)
	if err != nil {
		return err
	}
	s.reader = r
	s.txDone = id.Type() == q.StreamUni
	s.read = true
	s.mark()
	return nil
}

func (c *Conn) visit() {
	if !c.opened {
		if !c.start() {
			return
		}
		c.notify()
		if c.cause != nil {
			return
		}
	}
	if c.notifyWait {
		c.notifyWait = false
		c.wakeOpeners()
	}
	if c.cause != nil {
		return
	}
	for i := range c.control {
		if w := &c.control[i]; w.ready {
			c.flush(w)
		}
	}
	s := c.pick()
	if s == nil || c.cause != nil {
		return
	}
	c.first = s.next
	if c.first == nil {
		c.last = nil
	}
	s.queued, s.next = false, nil
	if s.kind == early && s.pause == flowing && s.cause == nil {
		if code := s.attach(); code != 0 {
			c.closeWith(code)
			return
		}
	}
	// SETTINGS and a peer reset can arrive before the same owner visit.
	if s.awaiting > 0 && s.pause == flowing && s.cause == nil && !s.cancelIfReset() {
		s.deadline = time.Time{}
		n := s.awaiting
		s.awaiting = 0
		if code := s.headers(s.readBuf[:n]); code != 0 {
			s.reject(code)
		}
	}
	if c.cause != nil {
		return
	}
	// OnStream can stop an early child during attach, before its first read.
	if s.stopRead != nil && !s.rxDone {
		_ = s.reader.StopRead(wt.Map(uint32(s.stopRead.(wt.ResetError))))
		s.end(s.stopRead)
	} else if s.cause == nil && s.read && s.pause == flowing && !s.rxDone {
		s.receive()
	}
	if c.cause != nil {
		return
	}
	// Consuming HEADERS can expose a reset. A later reset can also replace
	// unread DATA after FIN without another wake before the reply resumes.
	if s.pause == waitSettings || s.pause == waitConnect {
		s.cancelIfReset()
	}
	if s.cause != nil {
		s.shutdown(s.cause)
	} else {
		if s.stop != nil && !s.txDone {
			s.txDone = true
			if _, local := s.stop.(wt.ResetError); s.kind == child && !local {
				s.notifyStop()
			}
			// WT_SESSION_GONE can precede the peer's close capsule and FIN.
			// A pending client can still read an HTTP refusal.
			if s.accepted && s.stop == Code(wt.Gone) {
				s.retireChildren()
			} else if s.accepted || s.pause == waitConnect || s.pause == waitSettings {
				s.cancel(s.stop)
			}
			s.complete(s.stop)
		}
		if s.write && !s.txDone {
			s.send()
		}
	}
	if s.rxDone && s.txDone && !s.queued {
		switch s.kind {
		case request:
			c.active--
		case early:
			c.earlyStreams--
		}
		if s.localChild {
			c.children--
		}
		*s = stream{readBuf: s.readBuf, tx: command{buf: s.tx.buf}}
		c.signal()
	}
	if c.first != nil {
		c.mark()
	}
}

func (c *Conn) shutdown() {
	for i := range c.streams {
		s := &c.streams[i]
		if s.c != nil {
			s.shutdown(c.cause)
		}
		*s = stream{}
	}
	c.wakeRequests(c.serial, c.cause)
	c.protocol = protocol{}
}

// Close requests HTTP/3 connection close after the current callback.
// Outstanding commands settle before OnClose.
func (c *Conn) Close() { c.closeWith(NoError) }
func (c *Conn) closeWith(code Code) {
	if c.cause != nil {
		return
	}
	if c.f == nil {
		c.Abort(code)
		return
	}
	c.closeCode = code
	c.fail(code)
}

// PeerSettings reports validated peer settings. Before receipt only HTTP
// defaults apply. Wait for OnSettings before initiating an extension.
func (c *Conn) PeerSettings() (Settings, bool) { return c.peer, c.settings }

// streamSlot checks local capacity and QUIC credit without reserving either.
// The slot is valid only until the next callback or stream admission.
func (c *Conn) streamSlot(typ q.StreamType, used int) (*stream, error) {
	if used >= c.b.opts.Streams {
		return nil, iox.ErrWouldBlock
	}
	s := c.free()
	if s == nil {
		return nil, iox.ErrWouldBlock
	}
	if err := c.f.StreamAvailable(typ, c.openWake); err != nil {
		return nil, err
	}
	return s, nil
}

func (c *Conn) requestSlot() (*stream, error) {
	if c.cause != nil || c.recvAway {
		return nil, ErrClosed
	}
	if c.f == nil || !c.opened || c.config.Server {
		return nil, ErrState
	}
	return c.streamSlot(q.StreamBidi, c.active)
}

type waiter struct {
	id         uint64
	fn         func(error)
	prev, next uint16
}

// Wait is a one-shot registration. A zero handle holds no registration.
type Wait struct {
	c  *Conn
	i  uint16
	id uint64
}

// Withdraw removes a pending registration without calling it. It remains
// effective during shutdown until the registration's callback begins.
func (w Wait) Withdraw() {
	if w.c == nil || w.c.waiters == nil {
		return
	}
	if w.c.waiters[w.i].id == w.id {
		w.c.unlinkWait(w.i)
	}
}

func (c *Conn) unlinkWait(i uint16) {
	w := c.waiters[i]
	c.waiters[w.prev].next = w.next
	c.waiters[w.next].prev = w.prev
	c.waiters[i] = waiter{next: c.freeWait}
	c.freeWait = i
}

// WaitRequest checks client request capacity. On nil, retry Request now.
// Only iox.ErrWouldBlock registers fn. Retry when fn receives nil. A non-nil
// callback error ends the wait. Eligible request and WebTransport stream
// waits are notified in registration order. A wake reserves no stream.
// On connection failure, waits receive the cause after stream settlement.
func (c *Conn) WaitRequest(fn func(error)) (Wait, error) {
	if fn == nil {
		return Wait{}, ErrState
	}
	if _, err := c.requestSlot(); err != iox.ErrWouldBlock {
		return Wait{}, err
	}
	i := c.freeWait
	if i == 0 {
		return Wait{}, ErrLimit
	}
	c.freeWait = c.waiters[i].next
	c.serial++
	tail := c.waiters[0].prev
	c.waiters[i] = waiter{id: c.serial, fn: fn, prev: tail}
	c.waiters[tail].next = i
	c.waiters[0].prev = i
	return Wait{c, i, c.serial}, iox.ErrWouldBlock
}

func (c *Conn) signal() {
	if c.childWait == [2]uint64{} && (c.waiters == nil || c.waiters[0].next == 0) {
		return
	}
	c.notifyWait = true
	c.mark()
}

// Re-read the head after each callback. It may withdraw the next wait,
// reuse a slot or consume the last available stream.
func (c *Conn) wakeRequests(last uint64, cause error) {
	if c.waiters == nil {
		return
	}
	for {
		i := c.waiters[0].next
		if i == 0 || c.waiters[i].id > last {
			return
		}
		err := cause
		if err == nil {
			_, err = c.requestSlot()
			if err == iox.ErrWouldBlock {
				return
			}
		}
		fn := c.waiters[i].fn
		c.unlinkWait(i)
		fn(err)
		if cause == nil && c.cause != nil {
			// The callback closed the connection. Shutdown owns the rest.
			return
		}
	}
}
