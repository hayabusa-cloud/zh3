// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"testing"

	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/internal/qpack"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
	"code.hybscloud.com/zh3/webtransport"
	q "code.hybscloud.com/zqic"
)

func TestCancelPendingAssociation(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		prefix                  []byte
		cancel, datagram, admit bool
	}{
		{name: "reset", prefix: requestHeaders(t, connect), cancel: true},
		{name: "GET", prefix: requestHeaders(t, get), admit: true},
		{name: "GET with datagram", prefix: requestHeaders(t, get), datagram: true},
		{name: "data stream", prefix: q.AppendVarint(nil, wt.Bidi)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pendingAssociation(t, tc.prefix, tc.cancel, tc.datagram); got != tc.admit {
				t.Fatalf("request admission = %t, want %t", got, tc.admit)
			}
		})
	}
}

func requestHeaders(t *testing.T, fields []zh3.Field) []byte {
	t.Helper()
	var buf [256]byte
	n := qpack.Encode(buf[:], fields)
	if n == 0 {
		t.Fatal("field section too large")
	}
	return append(wire.AppendHeader(nil, wire.Headers, n), buf[:n]...)
}

// Use QUIC directly so the child can arrive before stream 0 is classified.
// Return whether the server admitted the request on stream 0.
func pendingAssociation(t *testing.T, h []byte, cancel, withDatagram bool) bool {
	t.Helper()
	peer, err := q.NewService(q.ServiceConfig{EndpointConfig: q.EndpointConfig{Capacity: 1, LocalCIDLength: 8}})
	check(t, err)
	rt, b := host(t, zh3.Options{Streams: 3}, peer.Middleware())
	bindUDP(t, peer.BindFD)
	cfg := credentials(t)
	var barrier, admitted, reset, rejected bool
	server, err := b.Prepare(zh3.Config{
		Server: true, TLS: cfg, WebTransport: &webtransport.Handler{},
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			switch x.ID() {
			case 0:
				admitted = true
			case 8:
				barrier = true
			default:
				t.Fatal("unexpected request", x.ID())
			}
		},
	})
	check(t, err)
	c, err := b.Accept(server)
	check(t, err)

	tp := q.DefaultTransportParams()
	tp.InitialMaxStreamsUni, tp.InitialMaxData = 3, 65536
	tp.InitialMaxStreamDataUni, tp.InitialMaxStreamDataBL = 4096, 4096
	tp.MaxDatagramFrameSize, tp.ReliableResetEnabled = 2048, true
	client, err := q.PrepareOpening(q.OpeningConfig{
		Role: q.ClientRole, TLS: cfg, Params: &tp,
		OnReadable: func(r q.StreamReader) {
			switch r.ID() {
			case 0:
				if withDatagram {
					_, _, err := r.Peek()
					if err != (q.StreamResetError{Code: uint64(zh3.DatagramError)}) {
						t.Fatal("request reply", err)
					}
					rejected = true
				}
			case 4:
				_, _, err := r.Peek()
				if err != (q.StreamResetError{Code: wt.Gone}) {
					t.Fatal("child reply", err)
				}
				reset = true
			}
		},
	})
	check(t, err)
	ref, err := peer.Dial(q.DatagramPath{Local: peer.LocalAddr(), Peer: b.LocalAddr()}, client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { f, ok := ref.Flight(); return ok && f.HandshakeConfirmed() })
	f, _ := ref.Flight()
	ctrl, err := f.OpenUniStream()
	check(t, err)
	p := (zh3.Settings{WebTransport: true, Datagram: true, MaxFields: 8192}).Append(nil)
	frame := wire.AppendHeader([]byte{0}, wire.SettingsFrame, len(p))
	if !f.SendStream(ctrl.ID, 0, append(frame, p...), false) {
		t.Fatal("SETTINGS refused")
	}
	pump(t, rt, func() bool { _, ok := c.PeerSettings(); return ok })

	open := func(p []byte) (*q.Stream, q.StreamWriter) {
		stream, err := f.OpenStream()
		check(t, err)
		w, err := f.StreamWriter(stream.ID)
		check(t, err)
		_, err = w.Write(p)
		check(t, err)
		return stream, w
	}
	_, parent := open(h[:len(h)-1])
	if withDatagram {
		check(t, f.QueueDatagram([]byte{0})) // Quarter Stream ID 0, empty payload.
	}
	prefix := wt.Prefix(nil, uint64(parent.ID()), false)
	child, w := open(prefix)
	check(t, w.RequireReliablePrefix(uint64(len(prefix))))
	check(t, w.CloseWrite())

	// GET 8 must leave stream 4 waiting for the decision on stream 0.
	_, request := open(requestHeaders(t, get))
	check(t, request.CloseWrite())
	pump(t, rt, func() bool { return barrier })
	if reset || rejected || admitted {
		t.Fatal("resolved an incomplete prefix")
	}
	if cancel {
		check(t, parent.ResetWrite(uint64(zh3.RequestCancelled)))
	} else {
		_, err = parent.Write(h[len(h)-1:])
		check(t, err)
	}
	pump(t, rt, func() bool { return reset && (!withDatagram || rejected) })
	if !child.ReliableSizeKnown || child.ReliableSize != 0 || child.FinalSize != 0 {
		t.Fatalf("want RESET_STREAM_AT on empty reply, got reliable size (%d, %t), final size %d",
			child.ReliableSize, child.ReliableSizeKnown, child.FinalSize)
	}
	return admitted
}
