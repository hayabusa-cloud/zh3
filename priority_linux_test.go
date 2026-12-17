// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
)

// The client replaces a Priority field on the control stream. The server
// observes the update even if the initial section is parsed later.
func TestPriorityOrder(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	var local, remote zh3.Exchange
	invalid := [][]string{
		{"u=7", "i, @", "u=0"},
		{"", "u=0"},
		{"u=0", "", "i"},
		{"u=0", ""},
	}
	var ignored int
	want := zh3.Priority{Urgency: 1, Incremental: true}
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, Priorities: true,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if server {
					return
				}
				for _, lines := range invalid {
					fields := get
					for _, line := range lines {
						fields = append(fields, zh3.Field{Name: "priority", Value: line})
					}
					x, err := c.Request(fields, finish)
					check(t, err)
					if x.Priority() != (zh3.Priority{Urgency: 3}) {
						t.Fatalf("client priority for %q = %v", lines, x.Priority())
					}
				}
				fields := append(get, zh3.Field{Name: "priority", Value: "u=7"}, zh3.Field{Name: "priority", Value: "i"})
				x, e := c.Request(fields, finish)
				check(t, e)
				local = x
				if x.Priority() != (zh3.Priority{Urgency: 7, Incremental: true}) || x.SetPriority(zh3.Priority{Urgency: 8}) != zh3.ErrState {
					t.Fatal(x.Priority())
				}
				check(t, x.SetPriority(want))
				if e = x.SetPriority(zh3.Priority{}); e != iox.ErrWouldBlock {
					t.Fatal(e)
				}
			},
			OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if x.ID() == local.ID() {
					remote = x
					return
				}
				if x.Priority() != (zh3.Priority{Urgency: 3}) {
					t.Fatalf("server priority on stream %d = %v", x.ID(), x.Priority())
				}
				ignored++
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
	pump(t, r, func() bool { return ignored == len(invalid) && remote.Priority() == want })

	// Once the request is bound, updates must reach the live exchange.
	later := zh3.Priority{Urgency: 2}
	check(t, local.SetPriority(later))
	pump(t, r, func() bool { return remote.Priority() == later })
}

func TestPriorityFairness(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	var requests [2]zh3.Exchange
	var seen, offered int
	var order [2]uint64
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, Priorities: true,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if server {
					return
				}
				for _, value := range []string{"u=7", "u=0, i"} {
					_, e := c.Request(append(get, zh3.Field{Name: "priority", Value: value}), finish)
					check(t, e)
				}
			},
			OnEnd: func(x zh3.Exchange, e error) {
				if server {
					check(t, e)
					requests[x.ID()/4] = x
					seen++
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
	pump(t, r, func() bool { return seen == 2 })
	for _, x := range requests {
		check(t, x.Headers(ok, func(x zh3.Exchange, _ int, e error) { check(t, e); order[offered] = x.ID(); offered++ }))
	}
	pump(t, r, func() bool { return offered == 2 })
	if order != [2]uint64{4, 0} {
		t.Fatal(order)
	}
}
