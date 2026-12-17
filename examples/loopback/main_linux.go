// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Command loopback serves GET /ready and opens a WebTransport session on
// the same HTTP/3 connection. Both endpoints share one runtime and UDP socket.
// With -cert and -key it serves one external client on 127.0.0.1:4433.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"math/big"
	"os"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/webtransport"
)

func main() {
	cert := flag.String("cert", "", "TLS certificate file for server mode")
	key := flag.String("key", "", "TLS private key file for server mode")
	flag.Parse()
	if flag.NArg() != 0 || (*cert == "") != (*key == "") {
		flag.Usage()
		os.Exit(2)
	}
	if *cert != "" {
		pair, err := tls.LoadX509KeyPair(*cert, *key)
		if err == nil {
			err = runServer(pair)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "loopback:", err)
			os.Exit(1)
		}
		return
	}
	runLoopback()
}

func listen(port uint16, connections int) (*zh3.Binding, *urex.Runtime) {
	b, err := zh3.NewBinding(zh3.Options{Connections: connections})
	must(err)
	opt := urex.DefaultRuntimeOptions()
	opt.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
	}}
	rt, err := urex.NewRuntime(b.Middleware()(urex.NoopHandler{}), opt)
	must(err)
	socket, err := sock.NewNetUDPSocket(false)
	must(err)
	must(socket.Bind(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, port)))
	must(b.BindFD(socket.FD().Raw()))
	return b, rt
}

func serverConfig(cfg *tls.Config) zh3.Config {
	return zh3.Config{
		Server:    true,
		TLS:       cfg,
		OnHeaders: serve,
		WebTransport: &webtransport.Handler{
			Allow: func(path, origin string) bool {
				return path == "/session" && origin == "https://loopback.test"
			},
			OnDatagram: func(s webtransport.Session, p []byte) {
				// Echo once. A dropped datagram needs no retry.
				_ = s.Datagram(p)
			},
		},
	}
}

func accept(b *zh3.Binding, cfg zh3.Config) {
	server, err := b.Prepare(cfg)
	must(err)
	_, err = b.Accept(server)
	must(err)
}

func runServer(cert tls.Certificate) error {
	b, rt := listen(4433, 1)
	defer func() { must(rt.Shutdown()) }()
	cfg := serverConfig(&tls.Config{Certificates: []tls.Certificate{cert}})
	// Only a successful opening is followed by OnClose.
	var openErr error
	cfg.OnOpen = func(_ *zh3.Conn, err error) {
		if err != nil {
			openErr = err
			rt.Stop()
		}
	}
	cfg.OnClose = func(*zh3.Conn, error) { rt.Stop() }
	accept(b, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fmt.Println("Listening on", b.LocalAddr())
	switch err := rt.Run(ctx); err {
	case nil:
		return openErr
	case context.DeadlineExceeded:
		return nil
	default:
		return err
	}
}

func runLoopback() {
	cfg := localTLS()
	b, rt := listen(0, 2)
	defer func() { must(rt.Shutdown()) }()
	accept(b, serverConfig(cfg))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Report success only after both independent observations.
	var received, established bool
	var body [5]byte
	used := 0
	client, err := b.Prepare(zh3.Config{TLS: cfg,
		OnOpen: func(c *zh3.Conn, err error) {
			must(err)
			_, err = c.Request([]zh3.Field{
				{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "https"},
				{Name: ":authority", Value: "loopback.test"}, {Name: ":path", Value: "/ready"},
			}, finish)
			must(err)
		},
		OnSettings: func(c *zh3.Conn, s zh3.Settings) {
			// Extended CONNECT waits for the server's permission.
			if !s.Connect || !s.WebTransport || !s.Datagram {
				panic("missing WebTransport settings")
			}
			_, err := c.Request([]zh3.Field{
				{Name: ":method", Value: "CONNECT"}, {Name: ":protocol", Value: "webtransport-h3"},
				{Name: ":scheme", Value: "https"}, {Name: ":authority", Value: "loopback.test"},
				{Name: ":path", Value: "/session"}, {Name: "origin", Value: "https://loopback.test"},
			}, nil)
			must(err)
		},
		WebTransport: &webtransport.Handler{OnSession: func(s webtransport.Session) {
			established = true
			if received {
				cancel()
			}
		}},
		OnHeaders: func(_ zh3.Exchange, fields []zh3.Field, _ bool) {
			if value(fields, ":status") != "200" {
				panic("unexpected status")
			}
		},
		OnData: func(_ zh3.Exchange, p []byte) int {
			// The span is borrowed. Retain the bytes in application storage.
			n := copy(body[used:], p)
			used += n
			return n
		},
		OnEnd: func(x zh3.Exchange, err error) {
			if x.ID() != 0 {
				return
			}
			must(err)
			received = string(body[:used]) == "ready"
			if received && established {
				cancel()
			}
		},
	})
	must(err)
	_, err = b.Dial(b.LocalAddr(), client)
	must(err)
	if err = rt.Run(ctx); err != context.Canceled {
		must(err)
	}
	fmt.Printf("GET /ready 200 %s\nWebTransport session established\n", body)
}

func serve(x zh3.Exchange, f []zh3.Field, trailer bool) {
	if trailer {
		return
	}
	status, done := "404", finish
	switch {
	case value(f, ":protocol") == "webtransport-h3":
		// Leave CONNECT open for the session.
		status, done = "200", nil
	case value(f, ":method") == "GET" && value(f, ":path") == "/ready":
		status, done = "200", sendReady
	}
	if err := x.Headers([]zh3.Field{{Name: ":status", Value: status}}, done); err != nil {
		x.Cancel()
	}
}

var ready = []byte("ready")

func sendReady(x zh3.Exchange, _ int, err error) {
	if err != nil || x.Send(ready, finish) != nil {
		x.Cancel()
	}
}

func finish(x zh3.Exchange, _ int, err error) {
	if err != nil || x.Finish(nil) != nil {
		x.Cancel()
	}
}

func value(fields []zh3.Field, name string) string {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// Trust only this example's ephemeral certificate.
func localTLS() *tls.Config {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"loopback.test"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	must(err)
	cert, err := x509.ParseCertificate(der)
	must(err)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{ServerName: "loopback.test", MinVersion: tls.VersionTLS13, RootCAs: pool, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}}}
}
