// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"strings"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
	wt "code.hybscloud.com/zh3/webtransport"
)

// A rejected tunnel carries an HTTP response. Its FIN ends only the
// response direction, even when the client has read the whole body.
func TestRefusedConnect(t *testing.T) {
	for _, protocol := range []string{"chat", "connect-udp", "connect-ip", "webtransport-h3"} {
		run := func(t *testing.T, finishAtHeaders bool) {
			rt, b := host(t, zh3.Options{Connections: 2, Streams: 1})
			cfg := credentials(t)
			request := append([]zh3.Field(nil), connect[:6]...)
			request[4].Value = protocol
			var client *zh3.Conn
			var held zh3.Exchange
			var body string
			var offered, ended, serverEnds int
			for _, server := range []bool{true, false} {
				p, err := b.Prepare(zh3.Config{Server: server, TLS: cfg, WebTransport: &wt.Handler{
					Allow:     func(string, string) bool { return true },
					OnSession: func(wt.Session) { t.Fatal("rejected session published") },
				}, OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
					if !server {
						_, err := c.Request(request, nil)
						check(t, err)
					}
				}, OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
					if server {
						x.Resume()
						for _, status := range []string{"103", "302", "403", "500"} {
							h := []zh3.Field{{Name: ":status", Value: status}, {Name: "capsule-protocol", Value: "?1"}}
							if err := x.Headers(h, finish); err != zh3.MessageError {
								t.Fatalf("Capsule-Protocol on %s returned %v", status, err)
							}
						}
						check(t, x.Headers([]zh3.Field{
							{Name: ":status", Value: "403"},
							{Name: "content-type", Value: "text/plain"},
							{Name: "content-length", Value: "6"},
						}, func(x zh3.Exchange, _ int, err error) {
							check(t, err)
							check(t, x.Send([]byte("denied"), finish))
						}))
						return
					}
					if field(f, ":status") != "403" {
						t.Fatal(f)
					}
					if finishAtHeaders {
						check(t, x.Finish(nil))
					}
				}, OnData: func(x zh3.Exchange, p []byte) int {
					offered++
					if offered == 1 {
						held = x
						return 0
					}
					body += string(p)
					return len(p)
				}, OnCapsule: func(zh3.Exchange, uint64, []byte, bool) {
					t.Fatal("rejection parsed as a capsule")
				}, OnEnd: func(_ zh3.Exchange, e error) {
					check(t, e)
					if server {
						serverEnds++
					} else {
						ended++
					}
				}})
				check(t, err)
				if server {
					_, err = b.Accept(p)
				} else {
					client, err = b.Dial(b.LocalAddr(), p)
				}
				check(t, err)
			}
			check(t, rt.Start(t.Context()))
			pump(t, rt, func() bool { return offered == 1 })
			held.Resume()
			held.Resume()
			if !finishAtHeaders {
				pump(t, rt, func() bool { return ended != 0 })
				if _, err := client.Request(get, nil); err != iox.ErrWouldBlock {
					t.Fatalf("Request before CONNECT FIN = %v, want ErrWouldBlock", err)
				}
				var ready bool
				if _, err := client.WaitRequest(func(err error) {
					check(t, err)
					ready = true
				}); err != iox.ErrWouldBlock {
					t.Fatalf("WaitRequest before CONNECT FIN = %v, want ErrWouldBlock", err)
				}
				check(t, held.Finish(nil))
				pump(t, rt, func() bool { return ready })
			}
			pump(t, rt, func() bool { return ended != 0 && serverEnds != 0 })
			if body != "denied" || ended != 1 || serverEnds != 1 {
				t.Fatal(body, ended, serverEnds)
			}
		}
		t.Run(protocol+"/finish-at-headers", func(t *testing.T) { run(t, true) })
		t.Run(protocol+"/finish-after-end", func(t *testing.T) { run(t, false) })
	}
}

// A decision can outlive the request fields on both endpoints. The client
// reuses its input and the server decodes another request before choosing.
func TestOptionalProtocol(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	var pending zh3.Exchange
	var owner *zh3.Conn
	var offered, ready bool
	var sessions int
	for _, server := range []bool{true, false} {
		p, err := b.Prepare(zh3.Config{Server: server, TLS: cfg, WebTransport: &wt.Handler{
			Allow:     func(string, string) bool { return true },
			OnSession: func(wt.Session) { sessions++ },
		}, OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
			if server {
				return
			}
			owner = c
			fields := append(connect[:len(connect):len(connect)], zh3.Field{Name: "wt-available-protocols", Value: `"chat";id="a,b", "x,y"`})
			_, e := c.Request(fields, nil)
			check(t, e)
			fields[len(fields)-1].Value = `"other"`
			if _, e := c.Request(fields, nil); e != zh3.ErrState {
				t.Fatal("second session", e)
			}
		}, OnHeaders: func(x zh3.Exchange, fields []zh3.Field, _ bool) {
			if !server {
				return
			}
			if field(fields, ":method") == "CONNECT" {
				pending, offered = x, true
			} else {
				check(t, x.Headers(accept[:1], finish))
				ready = true
			}
		}})
		check(t, err)
		if server {
			_, err = b.Accept(p)
		} else {
			_, err = b.Dial(b.LocalAddr(), p)
		}
		check(t, err)
	}
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return offered })
	_, err := owner.Request(get, finish)
	check(t, err)
	pump(t, r, func() bool { return ready })
	selectProtocol := func(value string) error {
		return pending.Headers([]zh3.Field{accept[0], {Name: "wt-protocol", Value: value}}, nil)
	}
	for _, value := range []string{`"other"`, `"a,b"`, `"x"`, `chat`, `"chat","echo"`} {
		if e := selectProtocol(value); e != zh3.ErrState {
			t.Fatal(value, e)
		}
	}
	check(t, selectProtocol(`"x,y";v=1`))
	pump(t, r, func() bool { return sessions == 2 })
}

// Invalid fields must leave the request ID, send direction and session
// reservation available for the next attempt.
func TestCapsuleHandshake(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, SendBuffer: 16})
	cfg := credentials(t)
	var published int
	bad := []zh3.Field{{Name: "content-type", Value: "text/plain"}, {Name: "content-length", Value: "0"}, {Name: "transfer-encoding", Value: "chunked"}}
	for _, server := range []bool{true, false} {
		p, err := b.Prepare(zh3.Config{TLS: cfg, Server: server, WebTransport: &wt.Handler{
			Protocol: "echo",
			Allow:    func(string, string) bool { return true },
			OnSession: func(s wt.Session) {
				if s.ID() != 0 {
					t.Fatal(s.ID())
				}
				published++
			},
		}, OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
			if server {
				return
			}
			for _, f := range bad {
				if _, err := c.Request(append(connect[:len(connect):len(connect)], f), nil); err != zh3.MessageError {
					t.Fatal(f, err)
				}
			}
			// A malformed second list field invalidates the earlier match.
			invalid := append(connect[:len(connect):len(connect)], zh3.Field{Name: "wt-available-protocols", Value: "token"})
			if _, err := c.Request(invalid, nil); err != zh3.ErrState {
				t.Fatal("accepted an invalid required offer", err)
			}
			req := append([]zh3.Field(nil), connect...)
			req[6].Value = `"other";v="a,b", "echo";q="x;y"`
			_, e := c.Request(req, nil)
			check(t, e)
		}, OnHeaders: func(x zh3.Exchange, f []zh3.Field, trailer bool) {
			if !server {
				return
			}
			for _, field := range bad {
				if err := x.Headers(append(accept[:len(accept):len(accept)], field), nil); err != zh3.MessageError {
					t.Fatal(field, err)
				}
			}
			for _, status := range []string{"204", "205", "206"} {
				v := []zh3.Field{{Name: ":status", Value: status}, accept[1]}
				if err := x.Headers(v, nil); err != zh3.MessageError {
					t.Fatal(status, err)
				}
			}
			for _, choice := range [][]zh3.Field{
				accept[:1], {accept[0], accept[1], accept[1]},
				{accept[0], {Name: "wt-protocol", Value: `"echo","other"`}},
			} {
				if err := x.Headers(choice, nil); err != zh3.ErrState {
					t.Fatal(choice, err)
				}
			}
			check(t, x.Headers([]zh3.Field{accept[0], {Name: "wt-protocol", Value: `"echo";tag="a,b"`}}, nil))
		}})
		check(t, err)
		if server {
			_, err = b.Accept(p)
		} else {
			_, err = b.Dial(b.LocalAddr(), p)
		}
		check(t, err)
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return published == 2 })
}

func TestCancelPendingConnect(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, Streams: 3})
	cfg := credentials(t)
	server, err := b.Prepare(zh3.Config{
		Server: true, TLS: cfg,
		WebTransport: &wt.Handler{Allow: func(string, string) bool { return true }},
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			check(t, x.Headers(accept, nil))
		},
	})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)

	var result, ended, ready bool
	client, err := b.Prepare(zh3.Config{
		TLS: cfg,
		WebTransport: &wt.Handler{OnSession: func(s wt.Session) {
			if s.ID() != 4 || ready {
				t.Fatal("unexpected session", s.ID())
			}
			ready = true
		}},
		OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
			first, err := c.Request(connect[:6], func(_ zh3.Exchange, n int, err error) {
				if result || n != 0 || err != zh3.RequestCancelled {
					t.Error("canceled CONNECT result", n, err)
				}
				result = true
			})
			check(t, err)
			first.Cancel()
			// The old receive end must leave the new protocol offer intact.
			_, err = c.Request(connect, nil)
			check(t, err)
		},
		OnEnd: func(x zh3.Exchange, err error) {
			if x.ID() == 0 {
				if ended || err != zh3.RequestCancelled {
					t.Error("canceled CONNECT end", err)
				}
				ended = true
			}
		},
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return result && ended && ready })
}

// The refusal fits the server's writer but spans multiple QUIC packets.
// STOP_SENDING can reach the client before it finishes decoding HEADERS.
func TestStoppedConnect(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2, SendBuffer: 8192})
	cfg := credentials(t)
	detail := strings.Repeat("x", 7<<10)
	stop := func(x zh3.Exchange, _ int, err error) {
		check(t, err)
		x.Cancel()
	}
	server, err := b.Prepare(zh3.Config{
		Server: true, TLS: cfg,
		WebTransport: &wt.Handler{Allow: func(string, string) bool { return true }},
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			check(t, x.Headers([]zh3.Field{
				{Name: ":status", Value: "403"},
				{Name: "x-detail", Value: detail},
			}, func(x zh3.Exchange, _ int, err error) {
				check(t, err)
				check(t, x.Finish(stop))
			}))
		},
	})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)

	var refused, ended bool
	var cause error
	client, err := b.Prepare(zh3.Config{
		TLS:          cfg,
		WebTransport: &wt.Handler{OnSession: func(wt.Session) { t.Error("published a refused session") }},
		OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
			_, err := c.Request(connect, nil)
			check(t, err)
		},
		OnHeaders: func(_ zh3.Exchange, f []zh3.Field, _ bool) {
			refused = field(f, ":status") == "403" && field(f, "x-detail") == detail
		},
		OnEnd: func(_ zh3.Exchange, err error) { ended, cause = true, err },
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return ended })
	if !refused || cause != nil {
		t.Fatalf("received complete refusal = %v, OnEnd = %v", refused, cause)
	}
}
