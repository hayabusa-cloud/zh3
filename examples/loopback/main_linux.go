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
	"errors"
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
	var err error
	if *cert == "" {
		err = runLoopback()
	} else {
		var pair tls.Certificate
		pair, err = tls.LoadX509KeyPair(*cert, *key)
		if err == nil {
			err = runServer(pair)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loopback:", err)
		os.Exit(1)
	}
}

// The optional local client shares the server's runtime and UDP socket.
func run(ctx context.Context, port uint16, server zh3.Config, client *zh3.Config) (err error) {
	connections := 1
	if client != nil {
		connections++
	}
	b, err := zh3.NewBinding(zh3.Options{Connections: connections})
	if err != nil {
		return err
	}
	opt := urex.DefaultRuntimeOptions()
	opt.Options = []func(*uring.Options){func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
	}}
	rt, err := urex.NewRuntime(b.Middleware()(urex.NoopHandler{}), opt)
	if err != nil {
		return err
	}
	// Run shuts down on loop exit. Setup can fail before it starts.
	defer func() {
		if shutdownErr := rt.Shutdown(); shutdownErr != nil {
			err = errors.Join(err, shutdownErr)
		}
	}()

	socket, err := sock.NewNetUDPSocket(false)
	if err != nil {
		return err
	}
	// The runtime takes ownership only when BindFD succeeds.
	if err := socket.Bind(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, port)); err != nil {
		return errors.Join(err, socket.Close())
	}
	if err := b.BindFD(socket.FD().Raw()); err != nil {
		return errors.Join(err, socket.Close())
	}

	opening, err := b.Prepare(server)
	if err != nil {
		return err
	}
	if _, err := b.Accept(opening); err != nil {
		return errors.Join(err, opening.Close())
	}
	if client == nil {
		fmt.Println("Listening on", b.LocalAddr())
	} else {
		opening, err := b.Prepare(*client)
		if err != nil {
			return err
		}
		if _, err := b.Dial(b.LocalAddr(), opening); err != nil {
			return errors.Join(err, opening.Close())
		}
	}
	return rt.Run(ctx)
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

func runServer(cert tls.Certificate) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg := serverConfig(&tls.Config{Certificates: []tls.Certificate{cert}})
	// Only a successful opening is followed by OnClose.
	var openErr error
	cfg.OnOpen = func(_ *zh3.Conn, err error) {
		if err != nil {
			openErr = err
			cancel()
		}
	}
	cfg.OnClose = func(*zh3.Conn, error) { cancel() }

	switch err := run(ctx, 4433, cfg, nil); err {
	case context.Canceled:
		return openErr
	case context.DeadlineExceeded:
		return nil
	default:
		return err
	}
}

func runLoopback() error {
	cfg, err := localTLS()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var clientErr error
	fail := func(err error) {
		if err != nil && clientErr == nil {
			clientErr = err
			cancel()
		}
	}

	// Report success only after both independent observations.
	var get zh3.Exchange
	var received, established bool
	var body [5]byte
	used := 0
	client := zh3.Config{TLS: cfg,
		OnOpen: func(c *zh3.Conn, err error) {
			if err != nil {
				fail(err)
				return
			}
			get, err = c.Request([]zh3.Field{
				{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "https"},
				{Name: ":authority", Value: "loopback.test"}, {Name: ":path", Value: "/ready"},
			}, finish)
			fail(err)
		},
		OnSettings: func(c *zh3.Conn, s zh3.Settings) {
			// Extended CONNECT waits for the server's permission.
			if !s.Connect || !s.WebTransport || !s.Datagram {
				fail(errors.New("missing WebTransport settings"))
				return
			}
			_, err := c.Request([]zh3.Field{
				{Name: ":method", Value: "CONNECT"}, {Name: ":protocol", Value: "webtransport-h3"},
				{Name: ":scheme", Value: "https"}, {Name: ":authority", Value: "loopback.test"},
				{Name: ":path", Value: "/session"}, {Name: "origin", Value: "https://loopback.test"},
			}, nil)
			fail(err)
		},
		WebTransport: &webtransport.Handler{OnSession: func(s webtransport.Session) {
			established = true
			if received {
				cancel()
			}
		}},
		OnHeaders: func(_ zh3.Exchange, fields []zh3.Field, trailer bool) {
			if !trailer && value(fields, ":status") != "200" {
				fail(errors.New("unexpected status"))
			}
		},
		OnData: func(x zh3.Exchange, p []byte) int {
			if x != get {
				return len(p)
			}
			// The span is borrowed. Retain the bytes in application storage.
			n := copy(body[used:], p)
			used += n
			if n != len(p) {
				fail(errors.New("response too long"))
			}
			return n
		},
		OnEnd: func(x zh3.Exchange, err error) {
			if x != get {
				return
			}
			if err != nil {
				fail(err)
				return
			}
			if string(body[:used]) != "ready" {
				fail(fmt.Errorf("unexpected response %q", body[:used]))
				return
			}
			received = true
			if established {
				cancel()
			}
		},
	}
	if err := run(ctx, 0, serverConfig(cfg), &client); err != nil && err != context.Canceled {
		return err
	}
	if clientErr != nil {
		return clientErr
	}
	if !received || !established {
		return errors.New("loopback stopped before both operations completed")
	}
	fmt.Printf("GET /ready 200 %s\nWebTransport session established\n", body)
	return nil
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

// Trust only this example's ephemeral certificate.
func localTLS() (*tls.Config, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"loopback.test"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{ServerName: "loopback.test", MinVersion: tls.VersionTLS13, RootCAs: pool, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}}}, nil
}
