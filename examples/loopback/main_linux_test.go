// ©Hayabusa Cloud Co., Ltd. 2027. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/zh3"
	loopback "code.hybscloud.com/zh3/examples/loopback"
	"code.hybscloud.com/zh3/webtransport"
	q "code.hybscloud.com/zqic"
)

func TestCommand(t *testing.T) {
	missing := t.TempDir() + "/missing.pem"
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"-help"}, 0, "Usage of loopback"},
		{[]string{"-unknown"}, 2, "-unknown"},
		{[]string{"extra"}, 2, "Usage of loopback"},
		{[]string{"-cert", missing}, 2, "Usage of loopback"},
		{[]string{"-key", missing}, 2, "Usage of loopback"},
		{[]string{"-cert", missing, "-key", missing}, 1, "loopback: open " + missing},
	} {
		var stderr strings.Builder
		code := loopback.Command(append([]string{"loopback"}, tc.args...), &stderr)
		if code != tc.code || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want exit %d containing %q", tc.args, code, stderr.String(), tc.code, tc.want)
		}
	}
}

func testTLS(t *testing.T) *tls.Config {
	t.Helper()
	cfg, err := loopback.LocalTLS()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestServer(t *testing.T) {
	cert := testTLS(t).Certificates[0]
	// An idle server exits successfully when its listening period ends.
	if err := loopback.RunServer(cert, 0, 0); err != nil {
		t.Fatalf("idle server: %v", err)
	}
	occupied, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := uint16(occupied.LocalAddr().(*net.UDPAddr).Port)
	if err := loopback.RunServer(cert, port, time.Second); !errors.Is(err, sock.ErrAddressInUse) {
		t.Fatalf("busy port: %v", err)
	}
}

func TestServerSetupFailure(t *testing.T) {
	if err := loopback.RunLoopback(loopback.ServerConfig(nil)); !errors.Is(err, zh3.ErrState) {
		t.Fatalf("missing TLS: %v", err)
	}
	if err := loopback.RunLoopback(zh3.Config{TLS: testTLS(t)}); !errors.Is(err, zh3.ErrState) {
		t.Fatalf("accept with client opening: %v", err)
	}
}

func TestClientSetupFailure(t *testing.T) {
	cfg := testTLS(t)
	// Both preparation and dial failures must settle the pending accept.
	for _, client := range []zh3.Config{{}, loopback.ServerConfig(cfg)} {
		server := loopback.ServerConfig(cfg)
		var opened int
		server.OnOpen = func(_ *zh3.Conn, err error) {
			opened++
			if err != urex.ErrClosed {
				t.Errorf("pending accept: %v", err)
			}
		}
		if err := loopback.Run(t.Context(), 0, server, &client); !errors.Is(err, zh3.ErrState) {
			t.Fatalf("client setup: %v", err)
		}
		if opened != 1 {
			t.Fatalf("got %d opening results, want one", opened)
		}
	}
}

func TestClientOpenFailure(t *testing.T) {
	cfg := testTLS(t)
	cfg.ServerName = "other.test"
	err := loopback.RunLoopback(loopback.ServerConfig(cfg))
	var mismatch x509.HostnameError
	if !errors.As(err, &mismatch) || mismatch.Host != cfg.ServerName {
		t.Fatalf("opening with the wrong server name: %v", err)
	}
}

func TestWebTransportRequired(t *testing.T) {
	cfg := testTLS(t)
	server := loopback.ServerConfig(cfg)
	server.WebTransport = nil
	if err := loopback.RunLoopback(server); err == nil || err.Error() != "missing WebTransport settings" {
		t.Fatalf("missing settings: %v", err)
	}
	server = loopback.ServerConfig(cfg)
	server.WebTransport.Allow = nil
	if err := loopback.RunLoopback(server); err == nil || err.Error() != "CONNECT returned 403" {
		t.Fatalf("refused session: %v", err)
	}
}

func TestDatagramEcho(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg := testTLS(t)
	var echo string
	client := zh3.Config{
		TLS: cfg,
		OnSettings: func(c *zh3.Conn, s zh3.Settings) {
			if err := loopback.RequestSession(c, s); err != nil {
				t.Fatal(err)
			}
		},
		WebTransport: &webtransport.Handler{
			OnSession: func(s webtransport.Session) {
				if err := s.Datagram([]byte("ping")); err != nil {
					t.Fatal(err)
				}
			},
			OnDatagram: func(_ webtransport.Session, p []byte) {
				echo = string(p)
				cancel()
			},
		},
	}
	if err := loopback.Run(ctx, 0, loopback.ServerConfig(cfg), &client); err != context.Canceled || echo != "ping" {
		t.Fatalf("echo %q: %v", echo, err)
	}
}

func runWithResponse(t *testing.T, method string, respond func(zh3.Exchange)) error {
	t.Helper()
	server := loopback.ServerConfig(testTLS(t))
	serve := server.OnHeaders
	server.OnHeaders = func(x zh3.Exchange, fields []zh3.Field, trailer bool) {
		if !trailer && slices.Contains(fields, zh3.Field{Name: ":method", Value: method}) {
			respond(x)
			return
		}
		serve(x, fields, trailer)
	}
	return loopback.RunLoopback(server)
}

func TestRequestReset(t *testing.T) {
	for _, method := range []string{"GET", "CONNECT"} {
		err := runWithResponse(t, method, zh3.Exchange.Cancel)
		if err != (q.StreamResetError{Code: uint64(zh3.RequestCancelled)}) {
			t.Errorf("%s reset: %v", method, err)
		}
	}
}

func sendStatus(t *testing.T, x zh3.Exchange, status string, done zh3.Result) {
	t.Helper()
	if err := x.Headers([]zh3.Field{{Name: ":status", Value: status}}, done); err != nil {
		t.Fatal(err)
	}
}

func TestEarlyHints(t *testing.T) {
	for _, tc := range []struct {
		method, status string
		done           zh3.Result
		want           string
	}{
		{"GET", "200", loopback.SendReady, ""},
		{"GET", "201", loopback.SendReady, "GET returned 201"},
		{"CONNECT", "201", nil, ""},
	} {
		err := runWithResponse(t, tc.method, func(x zh3.Exchange) {
			sendStatus(t, x, "103", func(x zh3.Exchange, _ int, err error) {
				if err != nil {
					t.Fatal(err)
				}
				sendStatus(t, x, tc.status, tc.done)
			})
		})
		var got string
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("%s 103 then %s: got %q, want %q", tc.method, tc.status, got, tc.want)
		}
	}
}

func TestReadyResponse(t *testing.T) {
	// Trailers carry no :status and must leave the original 200 intact.
	trailers := func(x zh3.Exchange, _ int, err error) {
		if err != nil {
			t.Fatal(err)
		}
		if err := x.Headers([]zh3.Field{{Name: "checksum", Value: "ok"}}, loopback.Finish); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ body, want string }{
		{"ready", ""},
		{"wait", `unexpected response "wait"`},
		{"ready!", "response too long"},
	} {
		err := runWithResponse(t, "GET", func(x zh3.Exchange) {
			send := func(x zh3.Exchange, _ int, err error) {
				if err != nil {
					t.Fatal(err)
				}
				if err := x.Send([]byte(tc.body), trailers); err != nil {
					t.Fatal(err)
				}
			}
			sendStatus(t, x, "200", send)
		})
		var got string
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("body %q: got %q, want %q", tc.body, got, tc.want)
		}
	}
}

func Example() {
	if loopback.Command([]string{"loopback"}, os.Stderr) != 0 {
		panic("loopback failed")
	}
	// Output:
	// GET /ready 200 ready
	// WebTransport session established
}
