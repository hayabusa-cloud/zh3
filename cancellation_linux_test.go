// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"errors"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
	wt "code.hybscloud.com/zh3/webtransport"
)

func TestAbortDuringRequestWake(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, Streams: 3})
	cfg := credentials(t)
	server, err := b.Prepare(zh3.Config{TLS: cfg, Server: true})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)
	cause := errors.New("abort in first waiter")
	var last zh3.Wait
	var wakes, ends int
	var closed bool
	client, err := b.Prepare(zh3.Config{TLS: cfg,
		OnOpen: func(c *zh3.Conn, err error) {
			check(t, err)
			first, err := c.Request(get, nil)
			check(t, err)
			for range 2 {
				_, err := c.Request(get, nil)
				check(t, err)
			}
			wake := func(err error) {
				wakes++
				if wakes == 1 {
					check(t, err)
					c.Abort(cause)
					return
				}
				if err != cause || ends != 3 {
					t.Errorf("wait after abort got %v after %d ends", err, ends)
				}
			}
			for range 2 {
				if _, err := c.WaitRequest(wake); err != iox.ErrWouldBlock {
					t.Fatal(err)
				}
			}
			last, err = c.WaitRequest(func(error) { t.Error("called a withdrawn wait") })
			if err != iox.ErrWouldBlock {
				t.Fatal(err)
			}
			first.Cancel()
		},
		OnEnd: func(x zh3.Exchange, err error) {
			want := cause
			if x.ID() == 0 {
				want = zh3.RequestCancelled
			} else {
				last.Withdraw()
			}
			if err != want {
				t.Errorf("end %d: %v, want %v", x.ID(), err, want)
			}
			ends++
		},
		OnClose: func(_ *zh3.Conn, err error) {
			if err != cause || wakes != 2 || ends != 3 {
				t.Fatal(err, wakes, ends)
			}
			closed = true
		},
	})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), client)
	check(t, err)
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return closed })
}

func TestCancelAtAdmission(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2, Streams: 1})
	cfg := credentials(t)
	var results, ends, closes, wakes int
	var wait zh3.Wait
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{Server: server, TLS: cfg,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if server {
					if _, e := c.Request(get, nil); e != zh3.ErrState {
						t.Fatal(e)
					}
					return
				}
				if _, e := c.WaitRequest(nil); e != zh3.ErrState {
					t.Fatal(e)
				}
				w, e := c.WaitRequest(func(error) { t.Fatal("spurious wake") })
				check(t, e)
				w.Withdraw()
				x, e := c.Request(get, func(x zh3.Exchange, n int, e error) {
					if n != 0 || e != zh3.RequestCancelled {
						t.Fatal(n, e)
					}
					results++
					x.Cancel()
					c.Abort(nil)
					c.Close()
				})
				check(t, e)
				wait, e = c.WaitRequest(func(e error) {
					if e != zh3.ErrClosed || results != 1 {
						t.Fatal(e, results)
					}
					wakes++
				})
				if e != iox.ErrWouldBlock {
					t.Fatal(e)
				}
				x.Cancel()
				if x.Finish(nil) != zh3.ErrClosed {
					t.Fatal("cancel did not revoke send")
				}
			},
			OnHeaders: func(zh3.Exchange, []zh3.Field, bool) { t.Fatal("canceled request reached server") },
			OnEnd: func(_ zh3.Exchange, e error) {
				if server || e != zh3.RequestCancelled || results != 1 {
					t.Fatal(server, e, results)
				}
				ends++
			},
			OnClose: func(_ *zh3.Conn, e error) {
				if server {
					return
				}
				if e != zh3.ErrClosed || results != 1 || ends != 1 || wakes != 1 {
					t.Fatal(e, results, ends, wakes)
				}
				closes++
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
	pump(t, r, func() bool { return closes == 1 })
	wait.Withdraw()
}

func TestPreparationLimits(t *testing.T) {
	cfg := credentials(t)
	for _, tc := range []struct {
		window   int
		protocol string
		want     error
	}{
		{8, "echo", zh3.ErrLimit},
		{16, "unquoted, list", zh3.ErrState},
	} {
		_, b := host(t, zh3.Options{SendBuffer: tc.window})
		_, err := b.Prepare(zh3.Config{TLS: cfg, WebTransport: &wt.Handler{Protocol: tc.protocol}})
		if err != tc.want {
			t.Fatal(err)
		}
	}
}

func TestAbortOpening(t *testing.T) {
	r, b := host(t, zh3.Options{})
	var called int
	p, e := b.Prepare(zh3.Config{TLS: credentials(t), Server: true, OnOpen: func(c *zh3.Conn, e error) {
		if e != zh3.NoError {
			t.Fatal(e)
		}
		c.Close()
		called++
	}})
	check(t, e)
	c, e := b.Accept(p)
	check(t, e)
	c.Close()
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return called == 1 })
}
