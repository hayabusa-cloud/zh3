// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"crypto/tls"
	"slices"
	"strings"
	"testing"

	"code.hybscloud.com/zh3"
)

func TestRequestTargets(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	request := func(method, scheme, authority, path string) []zh3.Field {
		return []zh3.Field{{Name: ":method", Value: method}, {Name: ":scheme", Value: scheme},
			{Name: ":authority", Value: authority}, {Name: ":path", Value: path}}
	}
	local := []zh3.Field{get[0], {Name: ":scheme", Value: "file"}, get[3]}
	valid := [][]zh3.Field{
		local,
		{get[0], {Name: ":scheme", Value: "FiLe"}, {Name: ":path", Value: "/a%3Fb//c"}},
		request("GET", "file", "peer.test", "/ready"),
		get,
		request("OPTIONS", "https", "peer.test", "*"),
		request("GET", "https", "[::1]:443", "//a/%23?next=/b?x=1&y=%2F"),
		request("GET", "https", "[::]", "/"),
		request("GET", "https", "[1:2:3:4:5:6:7::]", "/"),
		request("GET", "https", "[2001:DB8:0:1:2:3:4:5]", "/"),
		request("GET", "https", "[::ffff:192.0.2.255]", "/"),
		request("GET", "https", "[1:2:3:4:5:6:192.0.2.1]", "/"),
		request("GET", "http", "peer.test:", "/a:b@c;d"),
		request("GET", "h3+test-1.0", "[v1.abc:def]", "/"),
		request("GET", "ftp", "name@peer.test", "/a%20b"),
		append(get, zh3.Field{Name: "host", Value: "PEER.test"}),
		{get[0], get[1], get[3], {Name: "host", Value: "peer.test"}},
	}
	received := 0
	server, err := b.Prepare(zh3.Config{Server: true, TLS: cfg, OnHeaders: func(x zh3.Exchange, fields []zh3.Field, _ bool) {
		if !slices.Equal(fields, valid[x.ID()/4]) {
			t.Fatalf("stream %d changed target %v", x.ID(), fields)
		}
		received++
		check(t, x.Headers([]zh3.Field{{Name: ":status", Value: "204"}}, finish))
	}})
	check(t, err)
	_, err = b.Accept(server)
	check(t, err)
	var client *zh3.Conn
	p, err := b.Prepare(zh3.Config{TLS: cfg, OnOpen: func(c *zh3.Conn, e error) { check(t, e); client = c }})
	check(t, err)
	_, err = b.Dial(b.LocalAddr(), p)
	check(t, err)
	check(t, r.Start(t.Context()))
	pump(t, r, func() bool { return client != nil })

	reject := func(fields []zh3.Field) {
		t.Helper()
		if _, err := client.Request(fields, nil); err != zh3.MessageError {
			t.Fatalf("Request(%v) = %v, want MessageError", fields, err)
		}
	}
	for _, path := range []string{"ready", "*", "?q=1", "/a#b", "/?q=x#y", "/a b", "/%", "/%0G", "/?q=%0"} {
		reject(request("GET", "https", "peer.test", path))
	}
	for _, scheme := range []string{"1abc", "h_ttps", "https:", "h ttp"} {
		reject(request("GET", scheme, "peer.test", "/"))
	}
	for _, authority := range []string{"name@peer.test", ":443", "peer.test/a", "peer.test?x", "peer.test:abc", "a b", "a%xx", "::1", "[xyz]", "[::1]x", "[::1%zone]", "[v1.]", "[vfz.abc]"} {
		reject(request("GET", "HTTPS", authority, "/"))
	}
	reject([]zh3.Field{get[0], get[1], get[3], {Name: "host", Value: "name@peer.test"}})
	reject(append(get, zh3.Field{Name: "host", Value: "peer.test"}, zh3.Field{Name: "host", Value: "peer.test"}))
	for _, scheme := range []string{"http", "HTTPS", "ftp", "h3+test"} {
		reject([]zh3.Field{get[0], {Name: ":scheme", Value: scheme}, get[3]})
	}
	for _, literal := range []string{
		"", ":", ":1", "1:", ":::", "::1::1", "1:2:3", "1:2:3:4:5:6:7:8:9",
		"1:2:3:4:5:6:7::8", "::10000", "127.0.0.1", "1.2.3.4::", "::1.2.3.4:5",
		"::1.2.3", "::1.2.3.4.5", "::1.2.3.", "::1.2.03.4", "::1.2.x.4",
	} {
		reject(request("GET", "https", "["+literal+"]", "/"))
	}
	for _, fields := range [][]zh3.Field{
		{get[0], get[1], get[3]},
		request("GET", "https", "[::g]", "/"),
		request("GET", "https", "[::ffff:127.0.0.257]", "/"),
	} {
		if n := testing.AllocsPerRun(100, func() { reject(fields) }); n != 0 {
			t.Errorf("Request(%v) allocated %v times per refusal", fields, n)
		}
	}
	for _, path := range []string{"ready", "//peer.test/ready", "/ready?x", "/%0G", "/a#b"} {
		reject([]zh3.Field{get[0], local[1], {Name: ":path", Value: path}})
	}
	reject(request("GET", "file", "", "/ready"))
	reject(append(local, zh3.Field{Name: "host"}))
	reject([]zh3.Field{{Name: ":method", Value: "CONNECT"}, local[1], get[3], {Name: ":protocol", Value: "chat"}})
	for i, fields := range valid {
		x, err := client.Request(fields, finish)
		check(t, err)
		if x.ID() != uint64(4*i) {
			t.Fatalf("request %d got stream %d", i, x.ID())
		}
	}
	pump(t, r, func() bool { return received == len(valid) })
}

func TestFieldSections(t *testing.T) {
	r, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	checkTrailerRefusals := func(x zh3.Exchange) {
		t.Helper()
		for _, f := range []zh3.Field{
			{Name: "host", Value: "peer.test"},
			{Name: "origin", Value: "https://peer.test"},
			{Name: "content-length", Value: "0"},
			{Name: "content-type", Value: "text/plain"},
			{Name: "te", Value: "trailers"},
			{Name: "trailer", Value: "checksum"},
			{Name: "priority", Value: "u=2"},
			{Name: "wt-available-protocols", Value: `"chat"`},
			{Name: "wt-protocol", Value: `"chat"`},
		} {
			if err := x.Headers([]zh3.Field{f}, nil); err != zh3.MessageError {
				t.Fatalf("%s in trailers returned %v", f.Name, err)
			}
		}
	}
	stage := 0
	complete := false
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{Server: server, TLS: cfg,
			OnOpen: func(c *zh3.Conn, e error) {
				check(t, e)
				if server {
					return
				}
				for _, target := range []string{"peer.test", "peer.test:", ":443", "peer.test:0", "peer.test:65536", "peer.test:http", "::1:443", "user@peer.test:443"} {
					fields := []zh3.Field{{Name: ":method", Value: "CONNECT"}, {Name: ":authority", Value: target}}
					if _, err := c.Request(fields, nil); err != zh3.MessageError {
						t.Fatalf("CONNECT %q gave %v", target, err)
					}
				}
				for _, fields := range [][]zh3.Field{
					nil, get[:3], append(get, get[0]), append(get, zh3.Field{Name: "host", Value: "other"}),
					append(get, zh3.Field{Name: "connection", Value: "keep-alive"}),
					append(get, zh3.Field{Name: "foo", Value: " leading"}),
					append(get, zh3.Field{Name: "te", Value: "gzip"}),
					append(get, zh3.Field{Name: "te", Value: "trailer\u017f"}),
					append(get, zh3.Field{Name: "origin", Value: "https://a"}, zh3.Field{Name: "origin", Value: "https://b"}),
					append(get, zh3.Field{Name: "host", Value: ""}),
					append(get, zh3.Field{Name: "x", Value: "bad\nvalue"}),
					append(get, zh3.Field{Name: "x", Value: "a\x1fb"}),
					append(get, zh3.Field{Name: "x", Value: "a\x7fb"}),
					append(get, zh3.Field{Name: "X", Value: "invalid"}),
					append(get, zh3.Field{Name: "content-length", Value: "18446744073709551616"}),
					append(get, zh3.Field{Name: "content-length", Value: "x"}),
					append(get, zh3.Field{Name: "content-length", Value: "1"}, zh3.Field{Name: "content-length", Value: "0"}),
					append(get, zh3.Field{Name: ":status", Value: "200"}),
					append(get, zh3.Field{Name: ":protocol", Value: "chat"}),
					append(get, zh3.Field{Name: ":unknown", Value: "unknown"}),
					append(get, zh3.Field{Name: "x", Value: "v"}, get[1]),
					{{Name: ":method", Value: "CONNECT"}, {Name: ":scheme", Value: "https"}},
				} {
					if _, err := c.Request(fields, nil); err != zh3.MessageError {
						t.Fatalf("admission of %v gave %v", fields, err)
					}
				}
				if _, err := c.Request(append(get, zh3.Field{Name: "x", Value: strings.Repeat("a", 8192)}), nil); err != zh3.ExcessiveLoad {
					t.Fatal(err)
				}
				fields := append(get, zh3.Field{Name: "te", Value: "Trailers"}, zh3.Field{Name: "x", Value: "a\t\x80\xff"})
				x, e := c.Request(fields, func(x zh3.Exchange, _ int, err error) {
					check(t, err)
					checkTrailerRefusals(x)
					check(t, x.Finish(nil))
				})
				check(t, e)
				if x.ID() != 0 {
					t.Fatal(x.ID())
				}
			},
			OnHeaders: func(x zh3.Exchange, f []zh3.Field, trailer bool) {
				if !server {
					stage++
					switch stage {
					case 1:
						if trailer || field(f, ":status") != "103" {
							t.Fatal(f)
						}
					case 2:
						if trailer || field(f, ":status") != "200" {
							t.Fatal(f)
						}
					case 3:
						if !trailer || field(f, "checksum") != "ok" {
							t.Fatal(f)
						}
					default:
						t.Fatal(f)
					}
					return
				}
				if trailer || field(f, "te") != "Trailers" || field(f, "x") != "a\t\x80\xff" {
					t.Fatalf("unexpected request section %v", f)
				}
				if x.Headers(nil, nil) != zh3.MessageError || x.Finish(nil) != zh3.MessageError || x.Send(nil, nil) != zh3.FrameUnexpected {
					t.Fatal("unfinished message")
				}
				for _, status := range []string{"", "101", "600", "0", "xyz"} {
					if e := x.Headers([]zh3.Field{{Name: ":status", Value: status}}, nil); e != zh3.MessageError {
						t.Errorf("status %q got %v", status, e)
					}
				}
				check(t, x.Headers([]zh3.Field{{Name: ":status", Value: "103"}}, func(x zh3.Exchange, _ int, e error) {
					check(t, e)
					check(t, x.Headers(ok, func(x zh3.Exchange, _ int, e error) {
						check(t, e)
						if x.Headers(nil, nil) != zh3.MessageError || x.Send([]byte("longer"), nil) != zh3.MessageError || x.Finish(nil) != zh3.MessageError {
							t.Fatal("content length")
						}
						check(t, x.Send([]byte("ready"), func(x zh3.Exchange, _ int, e error) {
							check(t, e)
							checkTrailerRefusals(x)
							check(t, x.Headers([]zh3.Field{{Name: "checksum", Value: "ok"}}, func(x zh3.Exchange, _ int, err error) {
								check(t, err)
								if x.Headers(nil, nil) != zh3.FrameUnexpected {
									t.Fatal("second trailer accepted")
								}
								check(t, x.Finish(nil))
							}))
						}))
					}))
				}))
			},
			OnEnd: func(_ zh3.Exchange, e error) {
				check(t, e)
				if !server {
					complete = true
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
	pump(t, r, func() bool { return complete })
	if stage != 3 {
		t.Fatal(stage)
	}
}

func TestResponseLength(t *testing.T) {
	head := slices.Clone(get)
	head[0].Value = "HEAD"
	tunnel := []zh3.Field{{Name: ":method", Value: "CONNECT"}, {Name: ":authority", Value: "peer.test:443"}}
	digest := []zh3.Field{{Name: "content-digest", Value: "sha-256=:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=:"}}
	for _, tc := range []struct {
		name           string
		request        []zh3.Field
		status, length string
		forbidden      string // try this length before sending the valid response
		body           string
	}{
		{"open", get, "200", "", "", "x"},
		{"empty", get, "200", "0", "", ""},
		{"head", head, "200", "5", "", ""},
		{"not-modified", get, "304", "5", "", ""},
		{"no-content", get, "204", "", "0", ""},
		{"reset-content", get, "205", "", "1", ""},
		{"tunnel", tunnel, "200", "", "5", "x"},
		{"tunnel-204", tunnel, "204", "", "", "x"},
		{"tunnel-205", tunnel, "205", "", "", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := host(t, zh3.Options{Connections: 2})
			cfg := credentials(t)
			fields := []zh3.Field{{Name: ":status", Value: tc.status}}
			if tc.length != "" {
				fields = append(fields, zh3.Field{Name: "content-length", Value: tc.length})
			}
			wantTrailer := tc.status == "200" && tc.length == "0"
			server, err := b.Prepare(zh3.Config{Server: true, TLS: cfg, OnHeaders: func(x zh3.Exchange, _ []zh3.Field, _ bool) {
				if tc.forbidden != "" {
					bad := append(fields[:1:1], zh3.Field{Name: "content-length", Value: tc.forbidden})
					if err := x.Headers(bad, nil); err != zh3.MessageError {
						t.Fatalf("Content-Length %s gave %v", tc.forbidden, err)
					}
				}
				check(t, x.Headers(fields, func(x zh3.Exchange, _ int, err error) {
					check(t, err)
					if tc.body != "" {
						check(t, x.Send([]byte(tc.body), finish))
						return
					}
					if err := x.Send([]byte("x"), nil); err != zh3.MessageError {
						t.Fatalf("unexpected DATA result %v", err)
					}
					switch {
					case wantTrailer:
						check(t, x.Headers(digest, finish))
						return
					case tc.status == "204" || tc.status == "304":
						if err := x.Headers(digest, nil); err != zh3.MessageError {
							t.Fatalf("unexpected trailer result %v", err)
						}
					}
					check(t, x.Finish(nil))
				}))
			}})
			check(t, err)
			_, err = b.Accept(server)
			check(t, err)
			var received, trailer, ended bool
			var body string
			client, err := b.Prepare(zh3.Config{TLS: cfg, OnOpen: func(c *zh3.Conn, err error) {
				check(t, err)
				_, err = c.Request(tc.request, finish)
				check(t, err)
			}, OnHeaders: func(_ zh3.Exchange, f []zh3.Field, trailing bool) {
				if trailing {
					if !received || trailer || !slices.Equal(f, digest) {
						t.Fatalf("unexpected trailers %v", f)
					}
					trailer = true
					return
				}
				if received || !slices.Equal(f, fields) {
					t.Fatalf("unexpected fields %v, want %v", f, fields)
				}
				received = true
			}, OnData: func(_ zh3.Exchange, p []byte) int {
				body += string(p)
				return len(p)
			}, OnEnd: func(_ zh3.Exchange, err error) {
				check(t, err)
				ended = true
			}})
			check(t, err)
			_, err = b.Dial(b.LocalAddr(), client)
			check(t, err)
			check(t, r.Start(t.Context()))
			pump(t, r, func() bool { return ended })
			if trailer != wantTrailer {
				t.Fatalf("trailer %v, want %v", trailer, wantTrailer)
			}
			if !received || body != tc.body {
				t.Fatalf("headers %v, body %q, want %q", received, body, tc.body)
			}
		})
	}
}

func TestShutdown(t *testing.T) {
	for _, o := range []zh3.Options{{Batch: -1}, {Connections: -1}, {Streams: -1}, {SendBuffer: 7}} {
		if _, err := zh3.NewBinding(o); err != zh3.ErrLimit {
			t.Fatal(o, err)
		}
	}
	r, b := host(t, zh3.Options{})
	if got := zh3.FrameUnexpected.Error(); got != "zh3: HTTP/3 error 0x105" {
		t.Fatal(got)
	}
	if _, err := b.Prepare(zh3.Config{}); err != zh3.ErrState {
		t.Fatal(err)
	}
	cfg := credentials(t)
	legacy := cfg.Clone()
	legacy.MaxVersion = tls.VersionTLS12
	if _, err := b.Prepare(zh3.Config{TLS: legacy}); err == nil {
		t.Fatal("prepared an opening without TLS 1.3")
	}
	p, e := b.Prepare(zh3.Config{TLS: cfg})
	check(t, e)
	if _, e = b.Accept(p); e != zh3.ErrState {
		t.Fatal(e)
	}
	check(t, p.Close())
	if p.Close() != zh3.ErrState {
		t.Fatal("preparation released twice")
	}
	calls := 0
	p, e = b.Prepare(zh3.Config{TLS: cfg, Server: true, OnOpen: func(_ *zh3.Conn, e error) {
		if e == nil {
			t.Fatal("unexpected connection")
		}
		calls++
	}})
	check(t, e)
	_, e = b.Accept(p)
	check(t, e)
	spare, e := b.Prepare(zh3.Config{TLS: cfg, Server: true})
	check(t, e)
	check(t, r.Start(t.Context()))
	check(t, r.Shutdown())
	if _, e := b.Accept(spare); e != zh3.ErrClosed {
		t.Fatal("admission after shutdown", e)
	}
	check(t, spare.Close())
	if calls != 1 {
		t.Fatal(calls)
	}
}
