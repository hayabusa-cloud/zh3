// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"strings"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/webtransport"
)

var connect = []zh3.Field{
	{Name: ":method", Value: "CONNECT"}, {Name: ":scheme", Value: "https"},
	{Name: ":authority", Value: "peer.test"}, {Name: ":path", Value: "/session"},
	{Name: ":protocol", Value: "webtransport-h3"}, {Name: "origin", Value: "https://peer.test"},
	{Name: "wt-available-protocols", Value: "\"echo\""},
}

var accept = []zh3.Field{{Name: ":status", Value: "200"}, {Name: "wt-protocol", Value: "\"echo\""}}

func TestSession(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, SendBuffer: 16})
	cfg := credentials(t)
	var sessions, datagrams, drains, closed, ordinary, children int
	var session webtransport.Session
	var echo, uni string
	var serverBytes string
	finishStream := func(s webtransport.Stream, n int, e error) {
		check(t, e)
		if n != 5 {
			t.Fatal(n)
		}
		check(t, s.Finish(nil))
	}
	for _, server := range []bool{true, false} {
		h := &webtransport.Handler{
			Protocol: "echo",
			Allow:    func(path, origin string) bool { return path == "/session" && origin == "https://peer.test" },
			OnSession: func(s webtransport.Session) {
				sessions++
				if server {
					return
				}
				session = s
				for _, u := range []bool{false, true} {
					x, e := s.Open(u)
					check(t, e)
					if u != x.Unidirectional() {
						t.Fatal(x.ID())
					}
					check(t, x.Send([]byte("ready"), finishStream))
					if err := x.Finish(nil); err != iox.ErrWouldBlock {
						t.Fatal("overlapping command", err)
					}
					if u && x.Stop(0) != zh3.ErrClosed {
						t.Fatal("stopped a send-only stream")
					}
				}
				check(t, s.Datagram([]byte("ping")))
			},
			OnStream: func(_ webtransport.Session, x webtransport.Stream) { children++ },
			OnData: func(x webtransport.Stream, p []byte) int {
				if x.Unidirectional() {
					uni += string(p)
				} else if server {
					serverBytes += string(p)
				} else {
					echo += string(p)
				}
				return len(p)
			},
			OnEnd: func(x webtransport.Stream, e error) {
				if e != nil {
					t.Errorf("stream %d end %v", x.ID(), e)
					return
				}
				if server && !x.Unidirectional() {
					check(t, x.Send([]byte(serverBytes), finishStream))
				}
			},
			OnDatagram: func(s webtransport.Session, p []byte) {
				if string(p) != "ping" {
					t.Fatal(string(p))
				}
				datagrams++
				if server {
					check(t, s.Datagram(p))
				}
			},
			OnDrain: func(s webtransport.Session) { drains++ },
			OnClose: func(_ webtransport.Session, code uint32, msg string, e error) {
				if server && (code != 17 || msg != "done") {
					t.Errorf("bad peer close %d %q %v", code, msg, e)
				}
				closed++
			},
		}
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, WebTransport: h,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if !server {
					if _, e := c.Request(connect, nil); e != zh3.ErrState {
						t.Fatal(e)
					}
				}
			},
			OnSettings: func(c *zh3.Conn, s zh3.Settings) {
				if !s.WebTransport || !s.Datagram {
					t.Fatal(s)
				}
				if !server {
					_, e := c.Request(connect, nil)
					check(t, e)
					if _, e = c.Request(connect, nil); e != zh3.ErrState {
						t.Fatal("second session", e)
					}
					_, e = c.Request(get, finish)
					check(t, e)
				}
			},
			OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
				if server {
					if field(f, ":method") == "CONNECT" {
						if x.Send(nil, nil) != zh3.ErrState || x.Finish(nil) != zh3.ErrState {
							t.Fatal("raw request body on pending session")
						}
						check(t, x.Headers(accept, nil))
					} else {
						check(t, x.Headers([]zh3.Field{{Name: ":status", Value: "204"}}, finish))
					}
				} else if field(f, ":status") == "204" {
					ordinary++
				}
			},
			OnClose: func(_ *zh3.Conn, e error) {
				if closed < 2 {
					t.Logf("server=%v closed %v", server, e)
				}
			},
		})
		check(t, e)
		if server {
			_, e = b.Accept(p)
		} else {
			_, e = b.Dial(b.LocalAddr(), p)
		}
		check(t, e)
	}
	check(t, rt.Start(t.Context()))
	defer func() {
		if t.Failed() {
			t.Log("sessions, datagrams, drains, closed, ordinary, children, echo, uni", sessions, datagrams, drains, closed, ordinary, children, echo, uni)
		}
	}()
	pump(t, rt, func() bool {
		return sessions == 2 && children == 2 && ordinary == 1 && echo == "ready" && uni == "ready" && datagrams == 2
	})
	for _, reason := range []string{strings.Repeat("a", 1025), "\xff"} {
		if err := session.Close(17, reason); err != zh3.MessageError {
			t.Fatal(err)
		}
	}
	check(t, session.Drain())
	pump(t, rt, func() bool { return drains == 1 })
	check(t, session.Close(17, "done"))
	pump(t, rt, func() bool { return closed == 2 })
	if session.Datagram(nil) != zh3.ErrClosed || session.Drain() != zh3.ErrClosed {
		t.Fatal("retired session retained authority")
	}
	if _, e := session.Open(false); e != zh3.ErrClosed {
		t.Fatal(e)
	}
}

// A policy refusal belongs to the binding. Only the client observes the exchange.
func TestConnect(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	var owner *zh3.Conn
	var rejected, closed bool
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{Server: server, TLS: cfg, WebTransport: &webtransport.Handler{
			Allow:     func(string, string) bool { return false },
			OnSession: func(webtransport.Session) { t.Fatal("session after rejection") }},
			OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
				if !server {
					_, e := c.Request(connect, nil)
					check(t, e)
				}
			},
			OnHeaders: func(x zh3.Exchange, f []zh3.Field, _ bool) {
				if server || field(f, ":status") != "403" {
					t.Fatal(f)
				}
				check(t, x.Finish(nil))
			},
			OnEnd: func(_ zh3.Exchange, e error) {
				if server {
					t.Errorf("server received OnEnd for an unadmitted exchange: %v", e)
					return
				}
				check(t, e)
				rejected = true
			},
			OnClose: func(_ *zh3.Conn, _ error) {
				if server {
					closed = true
				}
			},
		})
		check(t, e)
		if server {
			owner, e = b.Accept(p)
		} else {
			_, e = b.Dial(b.LocalAddr(), p)
		}
		check(t, e)
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return rejected })
	// Include any receive end still pending when the client observed FIN.
	owner.Close()
	pump(t, rt, func() bool { return closed })
}
