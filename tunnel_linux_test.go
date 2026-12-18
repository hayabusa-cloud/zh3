// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"testing"

	"code.hybscloud.com/zh3"
	q "code.hybscloud.com/zqic"
)

func TestConnectRequestLength(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, SendBuffer: 8})
	cfg := credentials(t)
	request := []zh3.Field{
		{Name: ":method", Value: "CONNECT"},
		{Name: ":authority", Value: "peer.test:443"},
		{Name: "content-length", Value: "0"},
	}
	const payload = "more than one write"
	var received string
	server, err := b.Prepare(zh3.Config{Server: true, TLS: cfg, Datagrams: true,
		OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
			if field(f, "content-length") != "0" {
				t.Fatal(f)
			}
			check(t, x.Headers(ok[:1], nil))
		},
		OnData: func(_ zh3.Exchange, p []byte) int {
			received += string(p)
			return len(p)
		},
		OnEnd: func(x zh3.Exchange, err error) {
			check(t, err)
			check(t, x.Finish(nil))
		},
	})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)
	var ended bool
	client, err := b.Prepare(zh3.Config{TLS: cfg, Datagrams: true,
		OnSettings: func(c *zh3.Conn, settings zh3.Settings) {
			if !settings.Datagram {
				t.Fatal("missing peer datagram setting")
			}
			_, err := c.Request(request, func(x zh3.Exchange, _ int, err error) {
				check(t, err)
				if err := x.Send([]byte(payload), nil); err != zh3.MessageError {
					t.Fatalf("DATA before acceptance returned %v", err)
				}
			})
			check(t, err)
		},
		OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
			if field(f, ":status") != "200" {
				t.Fatal(f)
			}
			if _, ok := x.DatagramLimit(); ok || x.Datagram(nil) != zh3.ErrState {
				t.Fatal("ordinary CONNECT admitted a datagram")
			}
			check(t, x.Send([]byte(payload), func(x zh3.Exchange, n int, err error) {
				check(t, err)
				if n != len(payload) {
					t.Fatal(n)
				}
				check(t, x.Finish(nil))
			}))
		},
		OnEnd: func(_ zh3.Exchange, err error) {
			check(t, err)
			ended = true
		},
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return ended })
	if received != payload {
		t.Fatalf("tunnel delivered %q, want %q", received, payload)
	}
}

func TestTunnel(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	fields := append([]zh3.Field(nil), connect[:5]...)
	fields[4].Value = "test"
	fields = append(fields, zh3.Field{Name: "capsule-protocol", Value: "?1"})
	var payload string
	var finished, datagrams, checked int
	rejectTrailers := func(x zh3.Exchange, _ int, e error) {
		check(t, e)
		if err := x.Headers([]zh3.Field{{Name: "x-test", Value: "trailer"}}, nil); err != zh3.ErrState {
			t.Fatal("tunnel allowed trailers", err)
		}
		checked++
	}
	for _, server := range []bool{true, false} {
		protocols := []string{"test"}
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, ExtendedConnect: true, Datagrams: true,
			DatagramProtocols: protocols,
			OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
				if !server {
					_, e := c.Request(fields, nil)
					check(t, e)
					fields[4].Value = "other"
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					if _, ok := x.DatagramLimit(); ok || x.Datagram(nil) != zh3.ErrState {
						t.Fatal("datagram before acceptance")
					}
					check(t, x.Headers([]zh3.Field{{Name: ":status", Value: "200"},
						{Name: "capsule-protocol", Value: "?1"}}, rejectTrailers))
					return
				}
				rejectTrailers(x, 0, nil)
				check(t, x.Send([]byte{1, 3, 'a'}, func(x zh3.Exchange, _ int, e error) {
					check(t, e)
					check(t, x.Send([]byte{'b', 'c', 2, 0}, nil))
				}))
				limit, ok := x.DatagramLimit()
				if !ok || limit < 4 || x.Datagram(make([]byte, limit+1)) != q.ErrDatagramTooLarge {
					t.Fatal(limit, ok)
				}
				check(t, x.Datagram([]byte("ping")))
			},
			OnCapsule: func(x zh3.Exchange, kind uint64, fragment []byte, final bool) {
				if !server || x.ID() != 0 || kind != uint64(finished+1) {
					t.Fatal(server, x.ID(), kind, finished)
				}
				payload += string(fragment)
				if final {
					if payload != "abc" || kind == 2 && len(fragment) != 0 {
						t.Fatal(payload, kind)
					}
					finished++
				}
			},
			OnDatagram: func(x zh3.Exchange, p []byte) {
				if !server || x.ID() != 0 || string(p) != "ping" {
					t.Fatal(x.ID(), p)
				}
				datagrams++
			},
		})
		check(t, e)
		protocols[0] = "other"
		if server {
			_, e = b.Accept(p)
		} else {
			_, e = b.Dial(b.LocalAddr(), p)
		}
		check(t, e)
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return finished == 2 && datagrams == 1 && checked == 2 })
}

func TestCancelDuringDatagram(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	fields := append([]zh3.Field(nil), connect[:5]...)
	fields[4].Value = "connect-udp"
	var delivered, ended int
	for _, server := range []bool{true, false} {
		p, err := b.Prepare(zh3.Config{TLS: cfg, Server: server, ExtendedConnect: true, Datagrams: true,
			OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
				if !server {
					_, err := c.Request(fields, nil)
					check(t, err)
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					check(t, x.Headers(accept[:1], nil))
					return
				}
				// Both messages can arrive in the same QUIC packet.
				check(t, x.Datagram([]byte("one")))
				check(t, x.Datagram([]byte("two")))
			},
			OnDatagram: func(x zh3.Exchange, _ []byte) {
				delivered++
				x.Cancel()
			},
			OnEnd: func(_ zh3.Exchange, err error) {
				if server {
					if err != zh3.RequestCancelled {
						t.Fatal(err)
					}
					ended++
				}
			},
		})
		check(t, err)
		if server {
			_, err = b.Accept(p)
		} else {
			_, err = b.Dial(b.LocalAddr(), p)
		}
		check(t, err)
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return ended > 0 })
	if delivered != 1 || ended != 1 {
		t.Fatal("datagrams", delivered, "ends", ended)
	}
}
