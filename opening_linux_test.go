// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net/netip"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zh3"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func credentials(t testing.TB) *tls.Config {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	check(t, e)
	now := time.Now()
	crt := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"peer.test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, crt, crt, pub, key)
	check(t, e)
	leaf, e := x509.ParseCertificate(der)
	check(t, e)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"h3"}, RootCAs: roots, ServerName: "peer.test", Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}}}
}

func host(t testing.TB, opts zh3.Options, extra ...urex.Middleware) (*urex.Runtime, *zh3.Binding) {
	b, e := zh3.NewBinding(opts)
	check(t, e)
	o := urex.DefaultRuntimeOptions()
	o.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, e := urex.NewRuntime(urex.Apply(b.Middleware()(urex.NoopHandler{}), extra...), o)
	check(t, e)
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Errorf("runtime shutdown: %v", err)
		}
	})
	bindUDP(t, b.BindFD)
	return rt, b
}

func bindUDP(t testing.TB, bind func(int32) error) {
	t.Helper()
	fd, e := sock.NewNetUDPSocket(false)
	check(t, e)
	if e = fd.Bind(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, 0)); e == nil {
		e = bind(fd.FD().Raw())
	}
	if e != nil {
		t.Fatal(errors.Join(e, fd.Close()))
	}
}

func pump(t testing.TB, r *urex.Runtime, done func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(end) {
			t.Fatal("runtime made no further progress")
		}
		if err := r.Poll(); err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
	}
}

func TestOwnerWake(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2, Batch: 1})
	cfg := credentials(t)
	var calls [3]int
	aborted := errors.New("abort")
	var second *zh3.Conn
	prepare := func(i int) *zh3.Opening {
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: true, OnOpen: func(_ *zh3.Conn, err error) {
			calls[i]++
			if i < 2 && !errors.Is(err, aborted) {
				t.Errorf("lost cause %v", err)
			}
			if i == 0 {
				second.Abort(aborted)
			}
			if i == 2 && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("unexpected timeout %v", err)
			}
		}})
		check(t, e)
		return p
	}
	a, e := b.Accept(prepare(0))
	check(t, e)
	second, e = b.Accept(prepare(1))
	check(t, e)
	p := prepare(2)
	if _, e = b.Accept(p); e != iox.ErrWouldBlock {
		t.Fatal(e)
	}
	check(t, rt.Start(t.Context()))
	check(t, rt.Poll())
	a.Abort(aborted)
	a.Abort(aborted)
	pump(t, rt, func() bool { return calls[0]+calls[1] == 2 })
	c, e := b.Accept(p)
	check(t, e)
	a.Abort(aborted)
	c.SetDeadline(time.Now().Add(time.Millisecond))
	pump(t, rt, func() bool { return calls[2] > 0 })
	if calls != [3]int{1, 1, 1} {
		t.Fatal(calls)
	}
}

func TestDeadlineBeforePoll(t *testing.T) {
	rt, b := host(t, zh3.Options{})
	var calls int
	p, err := b.Prepare(zh3.Config{TLS: credentials(t), Server: true, OnOpen: func(_ *zh3.Conn, err error) {
		calls++
		if err != context.DeadlineExceeded {
			t.Errorf("opening got %v", err)
		}
	}})
	check(t, err)
	c, err := b.Accept(p)
	check(t, err)
	c.SetDeadline(time.Unix(1, 0))
	// Clearing a timer and another close cannot undo a terminal decision.
	c.SetDeadline(time.Time{})
	c.Close()
	if calls != 0 {
		t.Fatal("opening callback ran inline")
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return calls > 0 })
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestOpening(t *testing.T) {
	rt, b := host(t, zh3.Options{Connections: 2})
	cfg := credentials(t)
	cfg.NextProtos = []string{"h2"}
	if _, err := b.Prepare(zh3.Config{TLS: cfg}); err == nil {
		t.Fatal("accepted wrong ALPN")
	}
	cfg.NextProtos = []string{"h3"}
	opened := 0
	for _, server := range []bool{true, false} {
		p, e := b.Prepare(zh3.Config{TLS: cfg, Server: server, OnOpen: func(c *zh3.Conn, e error) { check(t, e); opened++ }})
		check(t, e)
		if server {
			_, e = b.Accept(p)
		} else {
			if _, e = b.Dial(netip.AddrPort{}, p); e == nil {
				t.Fatal("bad address")
			}
			_, e = b.Dial(b.LocalAddr(), p)
		}
		check(t, e)
	}
	check(t, rt.Start(t.Context()))
	pump(t, rt, func() bool { return opened == 2 })
}
