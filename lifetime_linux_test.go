// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/internal/wire"
)

type writeReady struct{ kont.Phantom[int] }
type guarded struct {
	cursor   wire.Cursor
	accepted [7]byte
	allowed  bool
}

func (g *guarded) Dispatch(kont.Operation) (kont.Resumed, error) {
	if !cove.Need(g, func(v *guarded) bool { return v.allowed }) {
		return nil, zh3.RequestCancelled
	}
	const plan = "\x00\x05ready"
	off := g.cursor.Offset
	n := copy(g.accepted[off:], plan[off:min(off+4, len(plan))])
	g.cursor = g.cursor.Step(n)
	if g.cursor.Offset != len(plan) {
		return nil, iox.ErrWouldBlock
	}
	return g.cursor.Observe(), nil
}

func TestGuardedReady(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		g := guarded{cursor: wire.Cursor{Header: 2}, allowed: true}
		_, pending := takt.Step(kont.ExprPerform(writeReady{}))
		_, same, err := takt.Advance(&g, pending)
		if same != pending || err != iox.ErrWouldBlock || g.cursor.Observe() != 2 || string(g.accepted[:4]) != "\x00\x05re" {
			t.Fatal(g, err)
		}
		g.allowed = !revoke
		n, next, err := takt.Advance(&g, same)
		if revoke {
			if next != pending || err != zh3.RequestCancelled || g.cursor.Observe() != 2 {
				t.Fatal(g, err)
			}
			next.Discard()
			continue
		}
		if next != nil || err != nil || n != 5 || string(g.accepted[4:]) != "ady" {
			t.Fatal(g, err)
		}
		sender, receiver := sess.New()
		_, recv := sess.Step(kont.ExprPerform(sess.Recv[string]{}))
		_, held, e := sess.Advance(receiver, recv)
		if e != iox.ErrWouldBlock || held != recv {
			t.Fatal(e)
		}
		sess.ExecExpr(sender, kont.ExprPerform(sess.Send[string]{Value: string(g.accepted[2:])}))
		value, more, e := sess.Advance(receiver, held)
		if e != nil || more != nil || value != "ready" {
			t.Fatal(value, e)
		}
	}
}

func TestLifetime(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, Streams: 1, SendBuffer: 16})
	cfg := credentials(t)
	var results, closed, firstPrefix, secondPrefix int
	var old, current zh3.Exchange
	var owner *zh3.Conn
	var revoked bool
	server, e := b.Prepare(zh3.Config{Server: true, TLS: cfg, OnData: func(x zh3.Exchange, p []byte) int {
		if x.ID() == old.ID() {
			firstPrefix = len(p)
		} else {
			secondPrefix = len(p)
		}
		return 0
	}})
	check(t, e)
	_, e = b.Accept(server)
	check(t, e)
	input := make([]byte, 1<<16)
	client, e := b.Prepare(zh3.Config{TLS: cfg, OnOpen: func(c *zh3.Conn, err error) {
		check(t, err)
		owner = c
		old, err = c.Request(get, func(x zh3.Exchange, _ int, e error) {
			check(t, e)
			allow := func(zh3.Exchange) bool { return !revoked }
			check(t, x.SendWhen(input, allow, func(x zh3.Exchange, n int, e error) {
				if !revoked || e != zh3.RequestCancelled || n < firstPrefix || n >= len(input) {
					t.Fatalf("revoked=%t, got (%d, %v), peer saw %d bytes", revoked, n, e, firstPrefix)
				}
				results++
				x.Cancel()
			}))
			// A refused send cannot replace the pending condition or result.
			if err := x.SendWhen(input, cove.False[zh3.Exchange](), nil); err != iox.ErrWouldBlock {
				t.Fatalf("busy SendWhen returned %v", err)
			}
		})
		check(t, err)
		if _, e := c.Request(get, nil); e != iox.ErrWouldBlock {
			t.Fatal(e)
		}
		w, e := c.WaitRequest(func(error) { t.Error("withdrawn wait") })
		if e != iox.ErrWouldBlock {
			t.Fatal(e)
		}
		if _, err := c.WaitRequest(func(error) { t.Error("excess waiter") }); err != zh3.ErrLimit {
			t.Fatal(err)
		}
		w.Withdraw()
		_, e = c.WaitRequest(func(e error) {
			check(t, e)
			current, e = c.Request(get, func(x zh3.Exchange, _ int, e error) {
				check(t, e)
				check(t, x.Send(input, func(_ zh3.Exchange, n int, e error) {
					if e != context.DeadlineExceeded || n < secondPrefix || n >= len(input) {
						t.Errorf("deadline got (%d, %v), peer saw %d bytes", n, e, secondPrefix)
					}
					results++
					owner.Close()
				}))
			})
			check(t, e)
			old.Cancel()
			old.Recheck()
			old.SetDeadline(time.Unix(1, 0))
		})
		if e != iox.ErrWouldBlock {
			t.Fatal(e)
		}
		w.Withdraw()
	}, OnClose: func(_ *zh3.Conn, e error) { closed++ }})
	check(t, e)
	_, e = b.Dial(b.LocalAddr(), client)
	check(t, e)
	check(t, rt.Start(t.Context()))
	// A paused receiver proves a nonempty prefix reached the peer. QUIC
	// may already have accepted more bytes locally on either stream.
	pump(t, rt, func() bool { return firstPrefix > 0 })
	revoked = true
	old.Recheck()
	pump(t, rt, func() bool { return secondPrefix > 0 })
	current.SetDeadline(time.Now().Add(time.Millisecond))
	pump(t, rt, func() bool { return closed > 0 })
	if results != 2 || closed != 1 || current.ID() != 4 {
		t.Fatal(results, closed, current.ID())
	}
	if old.SetPriority(zh3.Priority{}) != zh3.ErrClosed || old.Headers(nil, nil) != zh3.ErrClosed || owner.GoAway(0) != zh3.ErrClosed {
		t.Fatal("retired owner accepted work")
	}
	if old.Send(nil, nil) != zh3.ErrClosed {
		t.Fatal("stale exchange")
	}
}

func TestDeadlineDuringHeaders(t *testing.T) {
	for _, scope := range []string{"exchange", "connection"} {
		t.Run(scope, func(t *testing.T) {
			rt, b := host(t, zh3.Options{Connections: 2})
			cfg := credentials(t)
			var owner *zh3.Conn
			var results, ends int
			var returned, closed bool
			server, err := b.Prepare(zh3.Config{TLS: cfg, Server: true,
				OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
					check(t, x.Headers(ok[:1], func(_ zh3.Exchange, n int, err error) {
						if !returned || n != 0 || err != context.DeadlineExceeded {
							t.Errorf("response after deadline got (%d, %v), handler returned %v", n, err, returned)
						}
						results++
					}))
					if scope == "exchange" {
						x.SetDeadline(time.Now())
					} else {
						owner.SetDeadline(time.Now())
					}
					if err := x.Finish(nil); err != zh3.ErrClosed {
						t.Errorf("finish after deadline got %v", err)
					}
					returned = true
				},
				OnEnd: func(_ zh3.Exchange, err error) {
					if results != 1 || err != context.DeadlineExceeded {
						t.Errorf("receive end got %v after %d results", err, results)
					}
					ends++
				},
				OnClose: func(_ *zh3.Conn, err error) {
					if scope == "connection" && (err != context.DeadlineExceeded || ends != 1) {
						t.Errorf("close got %v after %d ends", err, ends)
					}
					closed = true
				},
			})
			check(t, err)
			owner, err = b.Accept(server)
			check(t, err)
			client, err := b.Prepare(zh3.Config{TLS: cfg, OnOpen: func(c *zh3.Conn, err error) {
				check(t, err)
				_, err = c.Request(get, nil)
				check(t, err)
			}})
			check(t, err)
			_, err = b.Dial(b.LocalAddr(), client)
			check(t, err)
			check(t, rt.Start(t.Context()))
			pump(t, rt, func() bool { return ends > 0 })
			if ends != 1 || results != 1 || closed != (scope == "connection") {
				t.Fatal(ends, results, closed)
			}
		})
	}
}

func TestGoAway(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	var srv *zh3.Conn
	var observed, retries int
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if server {
					srv = c
				} else {
					_, e = c.Request(get, finish)
					check(t, e)
				}
			},
			OnHeaders: func(_ zh3.Exchange, _ []zh3.Field, _ bool) {
				if server {
					if srv.GoAway(3) != zh3.ErrState || srv.GoAway(0) != zh3.ErrState {
						t.Fatal("bad cutoff")
					}
					check(t, srv.GoAway(8))
					if srv.GoAway(4) != iox.ErrWouldBlock {
						t.Fatal("busy control stream")
					}
					if srv.GoAway(12) != zh3.ErrState {
						t.Fatal("increasing cutoff")
					}
				}
			},
			OnControlReady: func(c *zh3.Conn) {
				retries++
				check(t, c.GoAway(4))
			},
			OnGoAway: func(c *zh3.Conn, id uint64) {
				if _, e := c.Request(get, nil); e != zh3.ErrClosed || id != uint64(8-4*observed) {
					t.Fatal(id, e)
				}
				observed++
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
	pump(t, rt, func() bool { return observed == 2 })
	if retries != 1 || srv.GoAway(0) != zh3.ErrState {
		t.Fatal(retries)
	}
}
