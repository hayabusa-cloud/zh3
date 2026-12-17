// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
	wt "code.hybscloud.com/zh3/webtransport"
)

// Replacing a consumed registration cannot move it ahead of an older wait.
func TestRequestWakeOrder(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2, Streams: 2})
	cfg := credentials(t)
	server, err := b.Prepare(zh3.Config{TLS: cfg, Server: true})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)
	var order string
	client, err := b.Prepare(zh3.Config{TLS: cfg, OnOpen: func(c *zh3.Conn, e error) {
		check(t, e)
		first, err := c.Request(get, nil)
		check(t, err)
		_, err = c.Request(get, nil)
		check(t, err)
		wait := func(fn func(error)) zh3.Wait {
			w, err := c.WaitRequest(fn)
			if err != iox.ErrWouldBlock {
				t.Fatalf("register wait: %v", err)
			}
			return w
		}
		var old zh3.Wait
		old = wait(func(err error) {
			check(t, err)
			order += "A"
			x, err := c.Request(get, nil)
			check(t, err)
			wait(func(err error) { check(t, err); order += "A" })
			old.Withdraw()
			x.Cancel()
		})
		wait(func(err error) { check(t, err); order += "B" })
		first.Cancel()
	}})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return len(order) >= 3 })
	if order != "ABA" {
		t.Fatalf("wake order %q, want ABA", order)
	}
}

func TestStreamWakeOrder(t *testing.T) {
	var order string
	rt, _, _, s := serverSession(t, wt.Handler{
		OnStreamAvailable: func(_ wt.Session, uni bool) {
			if uni {
				order += "U"
			} else {
				order += "B"
			}
		},
	}, wt.Handler{})
	_, err := s.Open(false)
	check(t, err)
	uni, err := s.Open(true)
	check(t, err)
	for _, sendOnly := range []bool{true, false, true} {
		if _, err := s.Open(sendOnly); err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	check(t, uni.Finish(nil))
	pump(t, rt, func() bool { return len(order) >= 2 })
	if order != "UB" {
		t.Fatalf("wake order %q, want UB", order)
	}
}

// CONNECT and the other request use both bidirectional credits. A
// send-only stream can still open before either older wait is ready.
func TestSharedWakeOrder(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, Streams: 2})
	cfg := credentials(t)
	server, err := b.Prepare(zh3.Config{
		TLS: cfg, Server: true,
		WebTransport: &wt.Handler{Allow: func(string, string) bool { return true }},
		OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
			if field(f, ":method") == "CONNECT" {
				check(t, x.Headers(accept, nil))
			}
		},
	})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)

	var c *zh3.Conn
	var x zh3.Exchange
	var order string
	wait := func(s wt.Session, uni bool) {
		if _, err := s.Open(uni); err != iox.ErrWouldBlock {
			t.Fatalf("Open(%v) = %v", uni, err)
		}
	}
	client, err := b.Prepare(zh3.Config{
		TLS: cfg,
		OnSettings: func(conn *zh3.Conn, _ zh3.Settings) {
			c = conn
			_, err := c.Request(connect, nil)
			check(t, err)
		},
		WebTransport: &wt.Handler{
			OnSession: func(s wt.Session) {
				var err error
				x, err = c.Request(get, nil)
				check(t, err)
				wait(s, false)
				if _, err = c.WaitRequest(func(e error) { check(t, e); order += "R" }); err != iox.ErrWouldBlock {
					t.Fatal(err)
				}
				uni, err := s.Open(true)
				check(t, err)
				_, err = s.Open(true)
				check(t, err)
				wait(s, true)
				check(t, uni.Finish(nil))
			},
			OnStreamAvailable: func(_ wt.Session, uni bool) {
				if uni {
					order += "U"
					x.Cancel()
					return
				}
				order += "B"
			},
		},
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return len(order) >= 3 })
	if order != "UBR" {
		t.Fatalf("wake order %q, want UBR", order)
	}
}
