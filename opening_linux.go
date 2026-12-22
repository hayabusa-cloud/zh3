// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"context"
	"crypto/tls"
	"slices"
	"time"

	"code.hybscloud.com/zh3/webtransport"
	q "code.hybscloud.com/zqic"
)

// Config defines a single TLS opening. Callbacks are serialized and must
// return without blocking or recursively polling the owner.
type Config struct {
	// WebTransport enables the draft 17 single-session profile and implies
	// ExtendedConnect and Datagrams. The handler is copied during Prepare.
	WebTransport *webtransport.Handler
	TLS          *tls.Config
	Server       bool
	// ExtendedConnect permits the :protocol pseudo-field after negotiation.
	ExtendedConnect bool
	// Priorities enables request priority fields, client updates and bounded priority scheduling.
	Priorities bool
	// Datagrams negotiates HTTP Datagrams over QUIC DATAGRAM frames.
	// DATAGRAM capsules travel on the CONNECT stream independently.
	Datagrams bool
	// DatagramProtocols names additional Extended CONNECT protocols that
	// support HTTP Datagrams, including DATAGRAM capsules. Prepare copies
	// the list. The binding already recognizes connect-udp, connect-ip
	// and negotiated WebTransport. Ordinary CONNECT carries stream data only.
	DatagramProtocols []string
	// OnSettings reports the peer's validated SETTINGS once.
	OnSettings func(*Conn, Settings)
	// OnHeaders receives a borrowed field section. The last argument marks trailers.
	OnHeaders func(Exchange, []Field, bool)
	// OnData returns the consumed prefix of a borrowed span. A short
	// count pauses delivery until Resume.
	OnData func(Exchange, []byte) int
	// OnEnd reports nil for a complete receive FIN or the terminal cause.
	// A request rejected before server admission has no exchange callbacks.
	// This includes automatic WebTransport refusals. A server that rejects
	// CONNECT from OnHeaders still receives its request end.
	OnEnd func(Exchange, error)
	// OnGoAway receives the peer cutoff and signals all WebTransport
	// sessions to wind down. Replay stays with the caller.
	OnGoAway func(*Conn, uint64)
	// OnControlReady signals that a refused GoAway or SetPriority
	// can be retried. A wake does not reserve space.
	OnControlReady func(*Conn)
	// OnCapsule selects capsule parsing for accepted Extended CONNECT
	// tunnels. It borrows each payload fragment in place of OnData.
	// The final flag ends one capsule. A DATAGRAM capsule (type 0) on
	// an unsupported protocol ends the exchange with DatagramError.
	// Without OnCapsule, OnData receives the encoded bytes. The status
	// and field restrictions for connect-udp and connect-ip still apply.
	// Rejection bodies use OnData. WebTransport handles its own capsules.
	OnCapsule func(x Exchange, kind uint64, fragment []byte, final bool)
	// OnDatagram borrows a QUIC-carried HTTP Datagram for the call.
	OnDatagram func(Exchange, []byte)
	// OnOpen runs once after authentication and critical stream setup, or
	// on opening failure. Insufficient initial stream credit yields GeneralError.
	OnOpen func(*Conn, error)
	// OnClose follows a successful OnOpen after command settlement.
	OnClose func(*Conn, error)
}

// Opening holds one preparation. A successful admission consumes it.
type Opening struct {
	c    *Conn
	open *q.PreparedOpening
}

// Prepare allocates handshake state off the hot path. Supply a TLS 1.3
// configuration with h3 as its only ALPN, or leave NextProtos empty.
// Clients must set ServerName and RootCAs. Servers must supply a certificate.
// Prepare returns an error when Go's FIPS 140 mode is enabled.
func (b *Binding) Prepare(cfg Config) (*Opening, error) {
	if cfg.TLS == nil {
		return nil, ErrState
	}
	if cfg.WebTransport != nil {
		if b.opts.SendBuffer < 16 {
			return nil, ErrLimit
		}
		h := *cfg.WebTransport
		if h.Protocol != "" && !token(h.Protocol, false) {
			return nil, ErrState
		}
		cfg.WebTransport = &h
		cfg.ExtendedConnect, cfg.Datagrams = true, true
	}
	cfg.DatagramProtocols = slices.Clone(cfg.DatagramProtocols)
	tc := cfg.TLS.Clone()
	if len(tc.NextProtos) > 0 && (len(tc.NextProtos) != 1 || tc.NextProtos[0] != "h3") {
		return nil, ErrState
	}
	tc.NextProtos = []string{"h3"}
	tc.MinVersion = tls.VersionTLS13
	c := &Conn{b: b, config: cfg}
	c.setup()
	role := q.ClientRole
	if cfg.Server {
		role = q.ServerRole
	}
	tp := q.DefaultTransportParams()
	// Custom limits replace zqic's opening defaults, including the QUIC v1 offer.
	tp.ChosenVersion, tp.CompatibleVersions = q.Version1, []uint32{q.Version1}
	tp.MaxUDPPayloadSize = 2048
	if cfg.Datagrams {
		tp.MaxDatagramFrameSize = 2048
	}
	tp.InitialMaxStreamsUni = uint64(3 + b.opts.Streams)
	tp.ReliableResetEnabled = cfg.WebTransport != nil
	if cfg.Server || cfg.WebTransport != nil {
		tp.InitialMaxStreamsBidi = uint64(b.opts.Streams)
	}
	tp.InitialMaxStreamDataBL, tp.InitialMaxStreamDataBR, tp.InitialMaxStreamDataUni = 4096, 4096, 4096
	tp.InitialMaxData = 4096 * (tp.InitialMaxStreamsUni + 2*uint64(b.opts.Streams))
	p, err := q.PrepareOpening(q.OpeningConfig{Role: role, TLS: tc, Params: &tp, StreamBufferSize: 4096, StreamSendBufferSize: b.opts.SendBuffer, Handler: transport{c}, OnEstablished: c.established, OnReadable: c.readable, OnWritable: c.writable})
	if err != nil {
		return nil, err
	}
	return &Opening{c, p}, nil
}

// Close releases an unused preparation, including after refusal.
func (p *Opening) Close() error {
	if p.open == nil {
		return ErrState
	}
	err := p.open.Close()
	p.c, p.open = nil, nil
	return err
}

// Conn identifies a single opening and its authenticated connection.
// Handles never migrate to a successor in the same capacity slot.
type Conn struct {
	abort bool
	protocol
	b                                 *Binding
	config                            Config
	ref                               q.ConnRef
	f                                 *q.ApplicationFlight
	slot                              int
	admitted, opened, queued, retired bool
	next                              *Conn
	cause                             error
	deadline                          time.Time
}

func (c *Conn) established(ref q.ConnRef, ps q.PeerState) {
	if c.ref != ref || c.cause != nil {
		return
	}
	f, ok := ref.Flight()
	if !ok || ps.NegotiatedProtocol != "h3" {
		c.Abort(ErrState)
		return
	}
	c.f = f
	n := uint64(c.b.opts.Streams)
	if !c.config.Server && c.config.WebTransport == nil {
		n = 0
	}
	if err := f.SetPeerStreamWindow(q.StreamBidi, n); err != nil {
		c.Abort(err)
		return
	}
	if err := f.SetPeerStreamWindow(q.StreamUni, uint64(3+c.b.opts.Streams)); err != nil {
		c.Abort(err)
		return
	}
	c.mark()
}

// Abort requests forced teardown after the current callback. The first cause wins. A nil cause selects ErrClosed.
func (c *Conn) Abort(err error) {
	if c.cause != nil {
		return
	}
	if err == nil {
		err = ErrClosed
	}
	c.fail(err)
	if c.f == nil {
		_ = c.ref.Abort(err)
		return
	}
	c.abort = true
}

// SetDeadline sets the absolute opening or connection expiry. Zero clears a
// pending deadline. A deadline already due has the effect of calling
// Abort(context.DeadlineExceeded).
func (c *Conn) SetDeadline(t time.Time) {
	if c.cause != nil {
		return
	}
	if alreadyDue(t) {
		c.Abort(context.DeadlineExceeded)
		return
	}
	c.deadline = t
	c.mark()
}

func (c *Conn) fail(err error) {
	if c.cause != nil {
		return
	}
	if err == nil {
		err = ErrClosed
	}
	c.cause = err
	c.mark()
}

func (c *Conn) notify() {
	if c.opened {
		return
	}
	c.opened = true
	if fn := c.config.OnOpen; fn != nil {
		fn(c, c.cause)
	}
}

func (c *Conn) retire() {
	c.retired = true
	c.shutdown()
	if !c.opened {
		c.notify()
	} else if fn := c.config.OnClose; fn != nil {
		fn(c, c.cause)
	}
	c.b.slots[c.slot] = nil
	c.config = Config{}
	c.ref = q.ConnRef{}
	c.f = nil
}
