// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"code.hybscloud.com/zh3/internal/wire"
	q "code.hybscloud.com/zqic"
)

// DatagramLimit reports the maximum payload for a datagram-capable
// tunnel with an open send direction. WebTransport also requires a live
// session, so the limit is unavailable by the time OnClose runs.
func (x Exchange) DatagramLimit() (int, bool) {
	if !x.live() || !x.s.tunnel || !x.s.datagrams || x.s.txDone || x.s.stop != nil {
		return 0, false
	}
	c := x.s.c
	if !c.settingsSent() || !c.config.Datagrams || !c.peer.Datagram || x.s.connect == wtConnect && c.sessionFor(x.ID()) != x.s {
		return 0, false
	}
	n, ok := c.f.MaxDatagramPayload()
	n = min(n, len(c.datagram)) - q.VarintLen(x.ID()/4)
	return max(n, 0), ok && n >= 0
}

func (c *Conn) settingsSent() bool { return c.settingsWritten }

// Datagram attempts one best-effort send. Input is reusable on return,
// including ErrWouldBlock. There is no completion or automatic retry.
func (x Exchange) Datagram(p []byte) error {
	n, ok := x.DatagramLimit()
	if !ok {
		return ErrState
	}
	if len(p) > n {
		return q.ErrDatagramTooLarge
	}
	c := x.s.c
	d := q.AppendVarint(c.datagram[:0], x.ID()/4)
	return c.f.QueueDatagram(append(d, p...))
}

func (c *Conn) datagramIn(p []byte) {
	if !c.config.Datagrams || !c.settingsSent() {
		c.closeWith(DatagramError)
		return
	}
	id, p, ok := wire.SplitDatagram(p)
	if !ok {
		c.closeWith(DatagramError)
		return
	}
	s := c.find(id)
	// Several datagrams can arrive before the next stream visit. Cancel
	// revokes delivery even while the receive end is still pending.
	if s != nil && (s.cause != nil || s.rxDone) {
		return
	}
	// A partial request or one waiting for SETTINGS has no method yet.
	// The datagram can precede both CONNECT and its session decision.
	if s == nil || s.kind == unknown || s.connect == wtConnect || s.kind == request && c.config.Server && !s.in.hasFinalHeaders() {
		c.incomingDatagram(id, p)
		return
	}
	if s.kind != request {
		return
	}
	if !s.datagrams {
		s.cancel(DatagramError)
		return
	}
	if s.tunnel {
		if fn := c.config.OnDatagram; fn != nil {
			fn(s.exchange(), p[:len(p):len(p)])
		}
	}
}
