// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"errors"
	"net/netip"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	q "code.hybscloud.com/zqic"
)

var (
	// ErrClosed reports a retired connection, stream or direction.
	ErrClosed = errors.New("zh3: closed")
	// ErrState reports an operation outside its legal protocol state.
	ErrState = errors.New("zh3: invalid state")
	// ErrLimit reports a configured bound that cannot admit this input.
	ErrLimit = errors.New("zh3: limit exceeded")
)

// Options sets owner-local capacities. Zero selects the documented default.
type Options struct {
	Connections int // concurrent openings and connections, 1–65535, default 1

	// Streams limits concurrent HTTP requests and locally opened WebTransport
	// streams separately per connection (1–4096, default 16). CONNECT counts
	// as a request. Both WebTransport stream types share one limit.
	// On the client, requests and bidirectional WebTransport streams also
	// share the peer's bidirectional QUIC stream credit.
	Streams int

	Batch int // maximum connection visits per turn, default 32

	// SendBuffer sets the QUIC send window per writer in bytes (default 4096).
	// Use a power of two. The minimum is 4 bytes for HTTP/3 and 16 for WebTransport.
	SendBuffer int
}

// Binding owns one UDP service and one HTTP driver. Mount it on one urex
// runtime. All operations after setup run on that runtime's owner.
type Binding struct {
	service    *q.Service
	driver     *urex.Driver
	opts       Options
	slots      []*Conn
	head, tail *Conn
	ready      int
	stopping   bool
}

// NewBinding provisions a bounded HTTP/3 endpoint for either role.
func NewBinding(o Options) (*Binding, error) {
	if o.Connections == 0 {
		o.Connections = 1
	}
	if o.Streams == 0 {
		o.Streams = 16
	}
	if o.Batch == 0 {
		o.Batch = 32
	}
	if o.SendBuffer == 0 {
		o.SendBuffer = 4096
	}
	if o.Connections < 1 || o.Connections > 65535 || o.Streams < 1 || o.Streams > 4096 || o.Batch < 1 || o.SendBuffer < 4 || o.SendBuffer&(o.SendBuffer-1) != 0 {
		return nil, ErrLimit
	}
	b := &Binding{opts: o, slots: make([]*Conn, o.Connections)}
	s, err := q.NewService(q.ServiceConfig{EndpointConfig: q.EndpointConfig{Capacity: o.Connections, LocalCIDLength: 8}, MaxPacket: 2048, Receives: 4, OnError: b.failed})
	if err != nil {
		return nil, err
	}
	b.service = s
	b.driver, err = urex.NewDriver(urex.DriverOptions{Step: b.step})
	return b, err
}

// Middleware mounts both services before runtime activation.
func (b *Binding) Middleware() urex.Middleware {
	return urex.Chain(b.service.Middleware(), b.driver.Middleware())
}

// BindFD transfers a bound UDP descriptor to the runtime on success.
func (b *Binding) BindFD(fd int32) error { return b.service.BindFD(fd) }

// LocalAddr reports the socket address after BindFD.
func (b *Binding) LocalAddr() netip.AddrPort { return b.service.LocalAddr() }

// Dial admits a client opening using [Binding.LocalAddr] as the source.
// Bind the socket to a concrete IP in the peer's address family.
// On success the returned handle can abort the opening before OnOpen.
// On refusal the preparation is reusable.
func (b *Binding) Dial(peer netip.AddrPort, p *Opening) (*Conn, error) {
	return b.admit(p, false, peer)
}

// Accept arms one server opening. On refusal retry or close p.
func (b *Binding) Accept(p *Opening) (*Conn, error) { return b.admit(p, true, netip.AddrPort{}) }

func (b *Binding) admit(p *Opening, server bool, peer netip.AddrPort) (*Conn, error) {
	c := p.c
	if c == nil || c.b != b || c.config.Server != server || c.admitted {
		return nil, ErrState
	}
	if b.stopping {
		return nil, ErrClosed
	}
	for i, s := range b.slots {
		if s != nil {
			continue
		}
		var ref q.ConnRef
		var err error
		if server {
			ref, err = b.service.Accept(p.open)
		} else {
			ref, err = b.service.Dial(q.DatagramPath{Local: b.LocalAddr(), Peer: peer}, p.open)
		}
		if err != nil {
			return nil, err
		}
		c.ref, c.slot, c.admitted = ref, i, true
		b.slots[i] = c
		p.c, p.open = nil, nil
		return c, nil
	}
	return nil, iox.ErrWouldBlock
}

func (b *Binding) failed(ref q.ConnRef, err error) {
	for _, c := range b.slots {
		if c != nil && (ref == (q.ConnRef{}) || ref == c.ref) {
			c.fail(err)
		}
	}
}
