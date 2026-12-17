// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
)

// BenchmarkExchange measures from admission through peer consumption
// on a warm connection. One iteration sends one frame on each stream.
func BenchmarkExchange(b *testing.B) {
	b.Run("single", func(b *testing.B) { measure(b, 1, false) })
	b.Run("pair", func(b *testing.B) { measure(b, 2, false) })
	b.Run("paused", func(b *testing.B) { measure(b, 2, true) })
}

func measure(b *testing.B, count int, pause bool) {
	r, binding := host(b, zh3.Options{Connections: 2})
	cfg := credentials(b)
	var send [2]zh3.Exchange
	var got [2]int
	var waiting zh3.Exchange
	var outstanding bool
	var opened, completed int
	payload := make([]byte, 1024)
	done := func(_ zh3.Exchange, n int, e error) {
		if e != nil || n != len(payload) {
			b.Fatal(n, e)
		}
		completed++
	}
	server, err := binding.Prepare(zh3.Config{TLS: cfg, Server: true,
		OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
			check(b, x.Headers([]zh3.Field{{Name: ":status", Value: "200"}}, func(x zh3.Exchange, _ int, e error) {
				check(b, e)
				send[x.ID()/4] = x
				opened++
			}))
		}})
	check(b, err)
	_, err = binding.Accept(server)
	check(b, err)
	client, err := binding.Prepare(zh3.Config{TLS: cfg,
		OnOpen: func(c *zh3.Conn, err error) {
			check(b, err)
			for range count {
				_, err = c.Request(get, finish)
				check(b, err)
			}
		},
		OnData: func(x zh3.Exchange, p []byte) int {
			if outstanding && x.ID() == 0 {
				waiting = x
				return 0
			}
			got[x.ID()/4] += len(p)
			return len(p)
		}})
	check(b, err)
	_, err = binding.Dial(binding.LocalAddr(), client)
	check(b, err)
	check(b, r.Start(b.Context()))
	pump(b, r, func() bool { return opened == count })
	run := func() {
		got = [2]int{}
		completed = 0
		outstanding = pause
		for _, x := range send[:count] {
			if err := x.Send(payload, done); err != nil {
				b.Fatal(err)
			}
		}
		for completed != count || got[0]+got[1] != count*len(payload) {
			if err := r.Poll(); err != nil && err != iox.ErrWouldBlock {
				b.Fatal(err)
			}
			if outstanding && waiting != (zh3.Exchange{}) && got[1] == len(payload) {
				outstanding = false
				waiting.Resume()
				waiting = zh3.Exchange{}
			}
		}
	}
	for range 8 {
		run()
	}
	b.ReportAllocs()
	b.SetBytes(int64(count * len(payload)))
	var samples [8192]int64
	n := 0
	for b.Loop() {
		t := time.Now()
		run()
		samples[n%len(samples)] = time.Since(t).Nanoseconds()
		n++
	}
	if n >= 1000 {
		values := samples[:min(n, len(samples))]
		slices.Sort(values)
		b.ReportMetric(float64(values[len(values)*999/1000]), "p99.9-ns")
	}
}

// BenchmarkWaitRequest measures registration and withdrawal in the last
// free wait slot with all request streams occupied.
func BenchmarkWaitRequest(b *testing.B) {
	for _, n := range []int{1, 256} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			rt, binding := host(b, zh3.Options{Connections: 2, Streams: n})
			cfg := credentials(b)
			server, err := binding.Prepare(zh3.Config{TLS: cfg, Server: true})
			check(b, err)
			_, err = binding.Accept(server)
			check(b, err)
			var c *zh3.Conn
			client, err := binding.Prepare(zh3.Config{TLS: cfg, OnOpen: func(conn *zh3.Conn, e error) {
				check(b, e)
				c = conn
			}})
			check(b, err)
			_, err = binding.Dial(binding.LocalAddr(), client)
			check(b, err)
			check(b, rt.Start(b.Context()))
			pump(b, rt, func() bool { return c != nil })
			for range n {
				_, err := c.Request(get, nil)
				check(b, err)
			}
			wake := func(error) {}
			for range n - 1 {
				if _, err := c.WaitRequest(wake); err != iox.ErrWouldBlock {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				wait, err := c.WaitRequest(wake)
				if err != iox.ErrWouldBlock {
					b.Fatal(err)
				}
				wait.Withdraw()
			}
		})
	}
}
