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
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/internal/wire"
	q "code.hybscloud.com/zqic"
)

// A negative verdict or the start of draining rules out this response.
type readiness uint8

const (
	checking readiness = iota
	accepting
	unavailable
)

func (s readiness) Step(available bool) readiness {
	if s == unavailable || !available {
		return unavailable
	}
	return accepting
}

func (s readiness) Observe() bool { return s == accepting }

var _ tempo.Residual[readiness, bool, bool] = checking

type writeReady struct{ kont.Phantom[int] }
type guarded struct {
	cursor   wire.Cursor
	accepted [7]byte
	state    readiness
}

func (g *guarded) Dispatch(kont.Operation) (kont.Resumed, error) {
	if !g.state.Observe() {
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
	for _, tc := range []struct {
		name      string
		available bool
		drain     bool
		wantReady bool
	}{
		{name: "no capacity"},
		{name: "drain during check", available: true, drain: true},
		{name: "ready", available: true, wantReady: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep, checker := sess.New()
			state := checking
			_, pending := takt.Step(kont.ExprPerform(sess.Recv[bool]{}))
			_, held, err := sess.Advance(ep, pending)
			if err != iox.ErrWouldBlock || held != pending || state.Observe() {
				t.Fatalf("pending check: state=%v, err=%v", state, err)
			}
			if tc.drain {
				state = state.Step(false)
			}
			_, send := takt.Step(kont.ExprPerform(sess.Send[bool]{Value: tc.available}))
			if _, next, err := sess.Advance(checker, send); err != nil || next != nil {
				t.Fatalf("send verdict: next=%v, err=%v", next, err)
			}
			available, next, err := sess.Advance(ep, held)
			if err != nil || next != nil || available != tc.available {
				t.Fatalf("receive verdict: available=%v, next=%v, err=%v", available, next, err)
			}
			state = state.Step(available)
			if got := state.Observe(); got != tc.wantReady {
				t.Fatalf("ready=%v, want %v", got, tc.wantReady)
			}
			if tc.wantReady {
				testReadyBody(t, state)
			}
		})
	}
}

func testReadyBody(t *testing.T, state readiness) {
	for _, revoke := range []bool{false, true} {
		g := guarded{cursor: wire.Cursor{Header: 2}, state: state}
		_, pending := takt.Step(kont.ExprPerform(writeReady{}))
		_, same, err := takt.Advance(&g, pending)
		if same != pending || err != iox.ErrWouldBlock || g.cursor.Observe() != 2 || string(g.accepted[:4]) != "\x00\x05re" {
			t.Fatalf("first write: accepted=%q, body=%d, err=%v", g.accepted, g.cursor.Observe(), err)
		}
		if revoke {
			g.state = g.state.Step(false)
			before := g
			_, next, err := takt.Advance(&g, same)
			if next != pending || err != zh3.RequestCancelled || g != before {
				t.Fatalf("revoked write: before=%v, after=%v, err=%v", before, g, err)
			}
			next.Discard()
			continue
		}
		n, next, err := takt.Advance(&g, same)
		if next != nil || err != nil || n != 5 || string(g.accepted[:]) != "\x00\x05ready" {
			t.Fatalf("resumed write: accepted=%q, body=%d, err=%v", g.accepted, n, err)
		}
	}
}

func TestSendWhenFirstWrite(t *testing.T) {
	for _, tc := range []struct {
		name             string
		allow            bool
		body             string
		sendErr, recvErr error
	}{
		{"grant", true, "ready", nil, nil},
		{"revoke", false, "", zh3.RequestCancelled, q.StreamResetError{Code: uint64(zh3.RequestCancelled)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, b := host(t, zh3.Options{Connections: 2})
			cfg := credentials(t)
			var results int
			send := func(x zh3.Exchange, _ int, err error) {
				check(t, err)
				allowed := !tc.allow
				current := func(y zh3.Exchange) bool { return y == x && allowed }
				check(t, x.SendWhen([]byte("ready"), current, func(x zh3.Exchange, n int, err error) {
					results++
					if n != len(tc.body) || err != tc.sendErr {
						t.Errorf("send got (%d, %v), want (%d, %v)", n, err, len(tc.body), tc.sendErr)
					}
					if err == nil {
						check(t, x.Finish(nil))
					}
				}))
				// Permission changes after admission, before the owner can write DATA.
				allowed = tc.allow
				x.Recheck()
			}
			server, err := b.Prepare(zh3.Config{Server: true, TLS: cfg,
				OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
					check(t, x.Headers(ok, send))
				},
			})
			check(t, err)
			_, err = b.Accept(server)
			check(t, err)
			var body []byte
			var ended bool
			client, err := b.Prepare(zh3.Config{TLS: cfg,
				OnOpen: func(c *zh3.Conn, err error) {
					check(t, err)
					_, err = c.Request(get, finish)
					check(t, err)
				},
				OnData: func(_ zh3.Exchange, p []byte) int {
					body = append(body, p...)
					return len(p)
				},
				OnEnd: func(_ zh3.Exchange, err error) {
					if err != tc.recvErr || string(body) != tc.body {
						t.Errorf("client got (%q, %v), want (%q, %v)", body, err, tc.body, tc.recvErr)
					}
					ended = true
				},
			})
			check(t, err)
			_, err = b.Dial(b.LocalAddr(), client)
			check(t, err)
			check(t, rt.Start(t.Context()))
			pump(t, rt, func() bool { return ended })
			if results != 1 {
				t.Errorf("got %d send results, want one", results)
			}
		})
	}
}

func TestRecheckWithoutCredit(t *testing.T) {
	// The 16-byte writer holds 12 bytes of HEADERS, the DATA header and "re".
	// With no response credit, no acknowledgment can wake the writer.
	fields := []zh3.Field{ok[0], {Name: "x-pad", Value: ""}}
	state := accepting
	var pending zh3.Exchange
	var reset bool
	var results, accepted int
	var cause error
	send := func(x zh3.Exchange, _ int, err error) {
		check(t, err)
		pending = x
		current := func(zh3.Exchange) bool { return state.Observe() }
		check(t, x.SendWhen([]byte("ready"), current, func(_ zh3.Exchange, n int, err error) {
			results++
			accepted, cause = n, err
		}))
	}
	rt, c, peer := requestPeer(t, zh3.Config{
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			check(t, x.Headers(fields, send))
		},
	}, 16, 0, func(r q.StreamReader) {
		if r.ID() == 0 {
			size, known := r.FinalSize()
			_, _, err := r.Peek()
			if !known || size != 0 || err != (q.StreamResetError{Code: uint64(zh3.RequestCancelled)}) {
				t.Fatalf("response final size (%d, %t), reset %v", size, known, err)
			}
			reset = true
		}
	})
	peerSettings(t, rt, c, peer)
	st, err := peer.OpenStream()
	check(t, err)
	if !peer.SendStream(st.ID, 0, requestHeaders(t, get), true) {
		t.Fatal("request refused")
	}
	pump(t, rt, func() bool { return pending != (zh3.Exchange{}) })

	// Drain queued owner work on both sides of the permission change.
	pollUntilIdle := func() {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for err := rt.Poll(); !iox.IsWouldBlock(err); err = rt.Poll() {
			check(t, err)
			if time.Now().After(end) {
				t.Fatal("runtime did not become idle")
			}
		}
	}
	pollUntilIdle()
	if results != 0 {
		t.Fatal("send completed before revocation")
	}
	state = state.Step(false)
	pending.Recheck()
	pending.Recheck()
	pollUntilIdle()
	if results != 1 || accepted != 2 || cause != zh3.RequestCancelled {
		t.Fatalf("got %d results (%d, %v), want one (2, %v)", results, accepted, cause, zh3.RequestCancelled)
	}
	pump(t, rt, func() bool { return reset })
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
