// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"bytes"
	"strconv"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3"
)

var get = []zh3.Field{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "https"}, {Name: ":authority", Value: "peer.test"}, {Name: ":path", Value: "/ready"}}
var ok = []zh3.Field{{Name: ":status", Value: "200"}, {Name: "content-length", Value: "5"}}

func field(fields []zh3.Field, key string) string {
	for _, f := range fields {
		if f.Name == key {
			return f.Value
		}
	}
	return ""
}

func finish(x zh3.Exchange, _ int, err error) {
	if err == nil {
		_ = x.Finish(nil)
	}
}

func TestReady(t *testing.T) { ready(t, 1, 4096, []byte("ready")) }
func TestDataProgress(t *testing.T) {
	for _, n := range []int{4, 8, 16, 32} {
		ready(t, 1, n, []byte("ready"))
	}
}

func TestMultiplex(t *testing.T) { ready(t, 2, 8, []byte("ready")) }

func TestLargeBody(t *testing.T) {
	// Cross multiple 16 KiB owner turns and wrap the 4 KiB receive ring.
	// A paused sibling must not prevent the other response from finishing.
	ready(t, 2, 65536, bytes.Repeat([]byte("ready"), 8193))
}

func ready(t *testing.T, count, window int, payload []byte) {
	t.Helper()
	fields := []zh3.Field{{Name: ":status", Value: "200"}, {Name: "content-length", Value: strconv.Itoa(len(payload))}}
	rt, b := host(t, zh3.Options{Connections: 2, SendBuffer: window})
	cfg := credentials(t)
	var completed, results, ended, settings int
	var body [2][]byte
	var held zh3.Exchange
	pause := count == 2
	open := func(c *zh3.Conn, e error) { check(t, e) }
	hs := func(_ *zh3.Conn, _ zh3.Settings) { settings++ }
	closed := func(_ *zh3.Conn, e error) {
		if completed != count {
			t.Errorf("early close %v", e)
		}
	}
	data := func(x zh3.Exchange, n int, e error) {
		check(t, e)
		if n != len(payload) {
			t.Fatal(n)
		}
		results++
		check(t, x.Finish(nil))
	}
	response := func(x zh3.Exchange, n int, e error) {
		check(t, e)
		if n != 0 {
			t.Fatal(n)
		}
		check(t, x.Send(payload, data))
		if err := x.Finish(nil); err != iox.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	server, e := b.Prepare(zh3.Config{TLS: cfg, Server: true, OnOpen: open, OnClose: closed, OnSettings: hs,
		OnHeaders: func(x zh3.Exchange, f []zh3.Field, trailer bool) {
			if trailer || field(f, ":path") != "/ready" {
				t.Fatal(f)
			}
			check(t, x.Headers(fields, response))
		},
		OnEnd: func(_ zh3.Exchange, e error) { check(t, e); ended++ }})
	check(t, e)
	_, e = b.Accept(server)
	check(t, e)
	client, e := b.Prepare(zh3.Config{TLS: cfg, OnClose: closed, OnSettings: hs,
		OnOpen: func(c *zh3.Conn, e error) {
			check(t, e)
			for i := range count {
				x, e := c.Request(get, finish)
				check(t, e)
				if x.ID() != uint64(4*i) {
					t.Fatal(x.ID())
				}
			}
		},
		OnHeaders: func(_ zh3.Exchange, f []zh3.Field, trailer bool) {
			if trailer || field(f, ":status") != "200" {
				t.Fatal(f)
			}
		},
		OnData: func(x zh3.Exchange, p []byte) int {
			i := x.ID() / 4
			if i == 0 && pause {
				held = x
				return 0
			}
			body[i] = append(body[i], p...)
			return len(p)
		},
		OnEnd: func(x zh3.Exchange, e error) {
			check(t, e)
			if got := body[x.ID()/4]; !bytes.Equal(got, payload) {
				t.Fatalf("stream %d received %d bytes, expected %d", x.ID(), len(got), len(payload))
			}
			completed++
		}})
	check(t, e)
	_, e = b.Dial(b.LocalAddr(), client)
	check(t, e)
	check(t, rt.Start(t.Context()))
	if pause {
		pump(t, rt, func() bool { return held != (zh3.Exchange{}) && completed == 1 })
		pause = false
		held.Resume()
	}
	pump(t, rt, func() bool { return completed == count && ended == count && settings == 2 })
	if results != count {
		t.Fatal(results)
	}
	if held != (zh3.Exchange{}) && held.Finish(nil) != zh3.ErrClosed {
		t.Fatal("stale exchange")
	}
}
