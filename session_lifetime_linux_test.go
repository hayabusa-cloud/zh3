// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"errors"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/zh3"
	wt "code.hybscloud.com/zh3/webtransport"
)

// Expose the server's three handles after both endpoints have accepted CONNECT.
func serverSession(t *testing.T, h, peer wt.Handler) (*urex.Runtime, *zh3.Conn, zh3.Exchange, wt.Session) {
	t.Helper()
	rt, b := host(t, zh3.Options{Connections: 2, Streams: 2, SendBuffer: 16})
	cfg := credentials(t)
	var parent zh3.Exchange
	var session wt.Session
	var opened int
	h.Allow = func(string, string) bool { return true }
	h.OnSession = func(s wt.Session) { session = s; opened++ }
	peer.OnSession = func(wt.Session) { opened++ }
	server, err := b.Prepare(zh3.Config{TLS: cfg, Server: true, WebTransport: &h,
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			parent = x
			check(t, x.Headers(accept, nil))
		},
	})
	check(t, err)
	c, err := b.Accept(server)
	check(t, err)
	client, err := b.Prepare(zh3.Config{TLS: cfg, WebTransport: &peer,
		OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
			_, err := c.Request(connect, nil)
			check(t, err)
		},
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return opened == 2 })
	return rt, c, parent, session
}

func TestDirectionResultsAtClose(t *testing.T) {
	var sends, ends, seen, accepted int
	var sendErr, endErr error
	rt, c, _, s := serverSession(t, wt.Handler{
		OnEnd: func(_ wt.Stream, err error) { ends++; endErr = err },
	}, wt.Handler{
		OnData: func(_ wt.Stream, p []byte) int { seen = len(p); return 0 },
	})
	x, err := s.Open(false)
	check(t, err)
	// Pause the peer with a prefix visible and more than one window outstanding.
	payload := make([]byte, 8192)
	check(t, x.Send(payload, func(_ wt.Stream, n int, err error) {
		sends++
		accepted, sendErr = n, err
	}))
	pump(t, rt, func() bool { return seen > 0 })
	check(t, x.Reset(31))
	check(t, x.Stop(32))
	// Retire the connection before the stream gets another owner visit.
	c.Close()
	pump(t, rt, func() bool { return sends > 0 && ends > 0 })
	if accepted < seen || accepted >= len(payload) {
		t.Fatal("partial send", accepted, "peer observed", seen)
	}
	if sends != 1 || ends != 1 || sendErr != wt.ResetError(31) || endErr != wt.ResetError(32) {
		t.Fatalf("send (%d, %#v), receive (%d, %#v)", sends, sendErr, ends, endErr)
	}
}

func TestCancelDuringStreamWake(t *testing.T) {
	var parent zh3.Exchange
	var wakes int
	var closed bool
	rt, _, parent, s := serverSession(t, wt.Handler{
		OnStreamAvailable: func(_ wt.Session, _ bool) {
			wakes++
			parent.Cancel()
		},
		OnClose: func(_ wt.Session, _ uint32, _ string, err error) {
			if err != zh3.RequestCancelled {
				t.Errorf("session close %v", err)
			}
			closed = true
		},
	}, wt.Handler{})
	// Fill both local slots while leaving QUIC credit for each stream type.
	_, err := s.Open(false)
	check(t, err)
	uni, err := s.Open(true)
	check(t, err)
	for _, sendOnly := range []bool{false, true} {
		if _, err := s.Open(sendOnly); err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	check(t, uni.Finish(nil))
	pump(t, rt, func() bool { return closed })
	if wakes != 1 {
		t.Fatal("stream wakes", wakes)
	}
}

func TestCloseOnAcceptance(t *testing.T) {
	closeSession(t, false)
}

func TestCloseAfterDrain(t *testing.T) {
	closeSession(t, true)
}

func closeSession(t *testing.T, drain bool) {
	r, b := host(t, zh3.Options{Connections: 2, SendBuffer: 16})
	cfg := credentials(t)
	var closed, opened, wake, drained int
	for _, server := range []bool{true, false} {
		var parent zh3.Exchange
		checkClosed := func(s wt.Session) {
			t.Helper()
			if _, ok := parent.DatagramLimit(); ok || parent.Datagram(nil) != zh3.ErrState || s.Datagram(nil) != zh3.ErrClosed {
				t.Fatal("admitted a datagram after close")
			}
		}
		h := &wt.Handler{Protocol: "echo", Allow: func(string, string) bool { return true },
			OnSession: func(s wt.Session) {
				opened++
				if _, ok := parent.DatagramLimit(); !ok {
					t.Fatal("session opened without datagrams")
				}
				if !server {
					return
				}
				if drain {
					check(t, s.Drain())
					if e := s.Close(11, "bye"); e != iox.ErrWouldBlock {
						t.Fatal(e)
					}
					if _, ok := parent.DatagramLimit(); !ok {
						t.Fatal("refused close revoked the session")
					}
					return
				}
				check(t, s.Close(11, "bye"))
				checkClosed(s)
			},
			OnControlReady: func(s wt.Session) {
				wake++
				check(t, s.Close(11, "bye"))
				checkClosed(s)
			},
			OnDrain: func(wt.Session) { drained++ },
			OnClose: func(s wt.Session, code uint32, msg string, e error) {
				checkClosed(s)
				if !server && (code != 11 || msg != "bye" || e != nil) {
					t.Errorf("peer observed %d %q %v", code, msg, e)
				}
				closed++
			}}
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, WebTransport: h,
			OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
				if !server {
					var e error
					parent, e = c.Request(connect, nil)
					check(t, e)
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					parent = x
					check(t, x.Headers(accept, nil))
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
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return closed == 2 })
	if opened != 2 || wake != drained || drain && wake != 1 || !drain && wake != 0 {
		t.Fatal(opened, wake, drained)
	}
}

func TestReliableAssociation(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2, Streams: 1, SendBuffer: 16})
	cfg := credentials(t)
	var resumed, resets, ends, attempts, settled int
	var retired wt.Stream
	var paused wt.Stream
	var input string
	for _, server := range []bool{true, false} {
		h := &wt.Handler{Protocol: "echo", Allow: func(string, string) bool { return true },
			OnSession: func(s wt.Session) {
				if !server {
					// CONNECT holds the peer's only bidirectional slot.
					if _, err := s.Open(false); err != iox.ErrWouldBlock {
						t.Fatal("expected a wait for QUIC stream credit", err)
					}
					return
				}
				x, e := s.Open(true)
				check(t, e)
				retired = x
				check(t, x.Send([]byte("unsent"), func(x wt.Stream, n int, err error) {
					if n != 0 || err != wt.ResetError(31) || x.Reset(31) != zh3.ErrClosed {
						t.Fatal("reset result", n, err)
					}
					settled++
				}))
				check(t, x.Reset(31))
				if x.Reset(31) != zh3.ErrClosed || x.Reset(32) != zh3.ErrClosed || x.Finish(nil) != zh3.ErrClosed {
					t.Fatal("accepted work after reset")
				}
				if _, e = s.Open(true); e != iox.ErrWouldBlock {
					t.Fatal(e)
				}
			},
			OnStreamAvailable: func(s wt.Session, uni bool) {
				if !server || !uni {
					t.Fatal("wrong waiter")
				}
				x, e := s.Open(true)
				check(t, e)
				if settled != 1 || retired.Reset(0) != zh3.ErrClosed || retired.Send(nil, nil) != zh3.ErrClosed {
					t.Fatal("reused a stream before settlement")
				}
				retired.Resume()
				check(t, x.Send([]byte("payload"), func(x wt.Stream, n int, e error) {
					check(t, e)
					if n != 7 {
						t.Fatal(n)
					}
					check(t, x.Finish(nil))
				}))
				resumed++
			},
			OnData: func(x wt.Stream, p []byte) int {
				attempts++
				if attempts == 1 {
					paused = x
					return 0
				}
				input += string(p)
				return len(p)
			},
			OnEnd: func(x wt.Stream, e error) {
				if e != nil {
					if !errors.Is(e, wt.ResetError(31)) {
						t.Errorf("reset on %v = %v", x.ID(), e)
					}
					resets++
				}
				ends++
			}}
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, WebTransport: h,
			OnSettings: func(c *zh3.Conn, _ zh3.Settings) {
				if !server {
					_, e := c.Request(connect, nil)
					check(t, e)
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					check(t, x.Headers(accept, nil))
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
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return attempts == 1 })
	paused.Resume()
	pump(t, r, func() bool { return ends == 2 })
	if resumed != 1 || resets != 1 || input != "payload" {
		t.Fatal(resumed, resets, input)
	}
}

// Stopping the reverse direction must preserve the initiating direction.
// The peer needs a stream handle before it can observe the stop.
func TestStopReply(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2, SendBuffer: 16})
	cfg := credentials(t)
	var introduced, stopped, sent, received, discarded int
	var data string
	const code = 31
	for _, server := range []bool{true, false} {
		h := &wt.Handler{Protocol: "echo", Allow: func(string, string) bool { return true },
			OnSession: func(s wt.Session) {
				if s.ID() != 0 {
					t.Fatal(s.ID())
				}
				if server {
					return
				}
				x, e := s.Open(false)
				check(t, e)
				check(t, x.Stop(code))
				check(t, x.Send([]byte("ready"), func(x wt.Stream, n int, e error) {
					check(t, e)
					if n != 5 {
						t.Fatal(n)
					}
					sent++
					check(t, x.Finish(nil))
				}))
			},
			OnStream: func(_ wt.Session, x wt.Stream) {
				if !server || x.ID() != 4 {
					t.Fatal(x.ID())
				}
				introduced++
			},
			OnStop: func(x wt.Stream, e error) {
				if !server || introduced != 1 || e != wt.ResetError(code) {
					t.Fatal(introduced, e)
				}
				if e = x.Finish(nil); e != zh3.ErrClosed {
					t.Fatal(e)
				}
				stopped++
			},
			OnData: func(_ wt.Stream, p []byte) int { data += string(p); return len(p) },
			OnEnd: func(x wt.Stream, e error) {
				if server {
					check(t, e)
					received++
				} else {
					if e != wt.ResetError(code) || x.Stop(code) != zh3.ErrClosed {
						t.Fatal(e)
					}
					discarded++
				}
			},
		}
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, WebTransport: h,
			OnSettings: func(c *zh3.Conn, v zh3.Settings) {
				if settings, ok := c.PeerSettings(); !ok || settings != v {
					t.Fatal(settings, ok)
				}
				if !server {
					_, e := c.Request(connect, nil)
					check(t, e)
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					check(t, x.Headers(accept, nil))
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
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return received > 0 && stopped > 0 && discarded > 0 })
	if data != "ready" || stopped != 1 || received != 1 || discarded != 1 || sent != 1 {
		t.Fatal(data, stopped, received, discarded, sent)
	}
}
