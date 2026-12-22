# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

## Overview

`zh3` implements HTTP/3 and WebTransport in pure Go for Linux clients and servers. One QUIC connection can carry concurrent HTTP requests and one WebTransport session.

For example, a client can send `GET /ready` while opening a session for live updates. It can start using the session as soon as `OnSession` runs, even if the HTTP response is still arriving.

[zqic](https://pkg.go.dev/code.hybscloud.com/zqic) provides QUIC. A single [urex](https://pkg.go.dev/code.hybscloud.com/urex) event loop handles UDP I/O through `io_uring` and runs your callbacks. Keep each callback short so other streams can make progress.

## Installation

Use Go 1.27 or later and Linux 6.18 or later with `io_uring` enabled. Default arm64 builds require FEAT_LSE2. [`Binding.Prepare`](agents/connection.md) returns an error in Go’s FIPS 140 mode.

To add zh3 to your own Go module, run `go get code.hybscloud.com/zh3`. To try it from a checkout, go straight to the example below.

## Run a client and server together

The [loopback example](examples/loopback/main_linux.go) starts both endpoints on one UDP socket and generates a temporary TLS certificate. Run it from the repository root.

```sh
GOWORK=off go run ./examples/loopback
```

The client sends `GET /ready` and opens a WebTransport session at `/session`. After both succeed, the program prints these lines and exits.

```text
GET /ready 200 ready
WebTransport session established
```

The client checks the HTTP status in `OnHeaders`, collects the body in `OnData` and verifies `ready` when `OnEnd` reports success. The session can open before or after that check.

## Start a WebTransport server

To connect from a separate client, run the same example with a certificate and private key. For a local test, use OpenSSL 3 to create a one-day certificate for `loopback.test` in a temporary directory. The last command prints the certificate path for the client.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

In the same shell, start the server from the repository root. If you already have a certificate for `loopback.test`, pass your own files to `-cert` and `-key`.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

The server prints its UDP address and waits for one connection. It exits when the connection closes or after one minute.

```text
Listening on 127.0.0.1:4433
```

Use a WebTransport draft 17 client that trusts the certificate. Connect to `127.0.0.1:4433` with `loopback.test` as the TLS server name and open `/session` with `Origin: https://loopback.test`. For example, send `ping` as a datagram. The server tries to echo each datagram once.

## Mount zh3 on urex

In this example, `serve(ctx, cfg)` binds a UDP socket for QUIC and starts the urex event loop.

1. Mount `b.Middleware()` with `urex.Apply` before creating the runtime. This registers both QUIC and HTTP/3.
2. Open the socket with `sock.ListenUDP4`. Once `b.BindFD` succeeds, the runtime owns the socket and closes it at shutdown.
3. Prepare one handshake with `b.Prepare(cfg)`. A successful `b.Accept(opening)` transfers ownership to `zh3` and returns without waiting for a client.
4. Call `rt.Run(ctx)` to start urex and drive the event loop on the calling goroutine.

<details>
<summary>Show the complete Go server</summary>

Save the program as `main.go` next to the certificate in the temporary directory. The small ring and 256 KiB of registered buffers limit how much memory the server locks.

```go
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"slices"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/webtransport"
)

func serve(ctx context.Context, cfg zh3.Config) error {
	b, err := zh3.NewBinding(zh3.Options{Connections: 1})
	if err != nil {
		return err
	}

	handler := urex.Apply(urex.NoopHandler{}, b.Middleware())
	opts := urex.DefaultRuntimeOptions()
	opts.Options = append(opts.Options, func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
	})
	rt, err := urex.NewRuntime(handler, opts)
	if err != nil {
		return err
	}
	defer rt.Shutdown()

	socket, err := sock.ListenUDP4(&sock.UDPAddr{IP: sock.IPv4LoopBack, Port: 4433})
	if err != nil {
		return err
	}
	if err := b.BindFD(socket.FD().Raw()); err != nil {
		_ = socket.Close()
		return err
	}

	opening, err := b.Prepare(cfg)
	if err != nil {
		return err
	}
	if _, err := b.Accept(opening); err != nil {
		_ = opening.Close()
		return err
	}

	fmt.Println("Listening on", b.LocalAddr())
	return rt.Run(ctx)
}

func main() {
	certFile := flag.String("cert", "cert.pem", "TLS certificate")
	keyFile := flag.String("key", "key.pem", "TLS private key")
	flag.Parse()

	cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var openErr error
	cfg := zh3.Config{
		Server: true,
		TLS:    &tls.Config{Certificates: []tls.Certificate{cert}},
		OnOpen: func(_ *zh3.Conn, err error) {
			if err != nil {
				openErr = err
				cancel()
			}
		},
		OnClose:   func(*zh3.Conn, error) { cancel() },
		OnHeaders: handleHeaders,
		WebTransport: &webtransport.Handler{
			Allow: func(path, origin string) bool {
				return path == "/session" && origin == "https://loopback.test"
			},
			OnDatagram: func(s webtransport.Session, p []byte) {
				_ = s.Datagram(p)
			},
		},
	}

	err = serve(ctx, cfg)
	switch err {
	case context.Canceled:
		err = openErr
	case context.DeadlineExceeded:
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}

func handleHeaders(x zh3.Exchange, fields []zh3.Field, trailer bool) {
	if trailer {
		return
	}
	status, done := "404", finish
	switch {
	case slices.Contains(fields, zh3.Field{Name: ":protocol", Value: "webtransport-h3"}):
		status, done = "200", nil
	case slices.Contains(fields, zh3.Field{Name: ":method", Value: "GET"}) &&
		slices.Contains(fields, zh3.Field{Name: ":path", Value: "/ready"}):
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
```

Once the first server exits, run your copy from the repository root in the same shell.

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

`OnOpen` cancels the context if the connection fails to open. Otherwise, `OnClose` cancels it when the connection closes. Keep callbacks nonblocking so the loop can continue processing I/O.

For WebTransport, `Allow` checks the path and origin before `OnHeaders` receives CONNECT. The server responds with `200` and leaves the stream open. For `GET /ready`, `sendReady` sends the body after the headers. Once the body is accepted, `finish` queues FIN. Other requests that reach the handler receive `404`.

## Send a response while it is still valid

Suppose the service stops accepting work after you queue the `200` headers. You can no longer respond with `503`, but you can still stop sending the rest of `ready`. Use `SendWhen` to check readiness before each write attempt.

In the `GET /ready` branch of `handleHeaders`, create `r := &reply{x: x}` and set `status, done = "200", r.sendReady`. Keep `r` with this request’s readiness check. If the result becomes stale, call `r.invalidate()` on the urex event loop.

```go
type reply struct {
	x        zh3.Exchange
	stale    bool
	accepted int
	err      error
}

func (r *reply) sendReady(x zh3.Exchange, _ int, err error) {
	current := func(zh3.Exchange) bool { return !r.stale }
	if err != nil || x.SendWhen(ready, current, r.done) != nil {
		x.Cancel()
	}
}

func (r *reply) invalidate() {
	r.stale = true
	r.x.Recheck()
}

func (r *reply) done(x zh3.Exchange, n int, err error) {
	r.accepted, r.err = n, err
	if err != nil || x.Finish(nil) != nil {
		x.Cancel()
	}
}
```

`r.sendReady` submits the body only after the headers succeed. This example cancels the exchange if `SendWhen` refuses the body. On a `nil` return, zh3 takes over retries. Keep `ready` unchanged until `r.done` returns or, without a callback, until the connection closes.

The [cove](https://pkg.go.dev/code.hybscloud.com/cove) condition checks `r.stale` before each attempt. While the send is pending, `Recheck` schedules another check even if no packet arrives.

For example, QUIC accepts the two-byte DATA frame header, then accepts `re` and returns `(2, iox.ErrWouldBlock)` to zh3. Only `ady` remains. The server gets one callback with the total number of body bytes accepted locally.

| Next event | Result callback | Server action |
| --- | --- | --- |
| QUIC accepts `ady`. | `r.done(x, 5, nil)` | Record 5 and queue FIN. |
| The check is stale at the next attempt. | `r.done(x, 2, zh3.RequestCancelled)` | Record 2 and stop. |
| The deadline set by `x.SetDeadline` expires first. | `r.done(x, 2, context.DeadlineExceeded)` | Record 2 and stop. |

The client still needs the complete body. If it receives only `re` followed by a stream reset, the earlier `200` is insufficient to report readiness.

The [guarded write test](lifetime_linux_test.go) pauses a simulated writer after `re`, then resumes the write or revokes permission. The [progress test](internal/wire/progress_test.go) checks the frame and body counts at every split. Run both without opening a socket.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

The tests use [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) to count bytes and [takt](https://pkg.go.dev/code.hybscloud.com/takt) to advance a [kont](https://pkg.go.dev/code.hybscloud.com/kont) suspension. A separate [sess](https://pkg.go.dev/code.hybscloud.com/sess) receive shows why a sender’s success can leave the receiver waiting. See the [guarded response guide](agents/ready.md).

## Retry a blocked operation

If `SendWhen` itself returns [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), a previous command is still pending. The refused call retains no input and schedules no callback. Retry the entire body after the previous command succeeds. A readiness notification reserves no capacity.

| Operation | When to retry |
| --- | --- |
| `Conn.Request` | Call `Conn.WaitRequest(fn)`. Retry immediately if the returned error is `nil`. If it is `iox.ErrWouldBlock`, retry when `fn` receives `nil`. |
| `Exchange.Send`, `Exchange.SendWhen`, `Stream.Send` | When the preceding command’s result callback reports success. |
| `Session.Open` | In `OnStreamAvailable`, using the same `uni` value. |
| `Session.Drain`, `Session.Close` | In the session’s `OnControlReady`. |
| `Conn.GoAway`, `Exchange.SetPriority` | In the connection’s `OnControlReady`. |
| `Exchange.Datagram`, `Session.Datagram` | Reuse the input immediately. No callback follows. The application decides whether to try again. |

For an outgoing connection, pass the `Opening` to `b.Dial`. If `b.Accept` or `b.Dial` fails, reuse the `Opening` or release it with `Opening.Close`.

When a request and a WebTransport stream can both open, `zh3` [notifies their callers in registration order](wake_linux_test.go). Repeated blocked calls to `Session.Open` with the same `uni` value share one wait and keep its original place.

Received fields and data are valid only during the callback. Copy anything you need to keep. In `OnData`, return the number of bytes you consumed. Returning less than the length of the input pauses delivery on that stream until you call `Resume`.

## WebTransport sessions

The loopback client sends GET in `OnOpen`. It waits until `OnSettings` confirms `Connect`, `Datagram` and `WebTransport` before sending Extended CONNECT.

The loopback example configures a [WebTransport handler](webtransport/session.go) on each endpoint. The server checks the path `/session` and the `Origin` header in `Allow`, then accepts CONNECT in `OnHeaders` with a `200` response that omits `Content-Type` and `Content-Length`.

If `Allow` is unset or returns `false`, `zh3` sends `403` without calling the server’s `OnHeaders` or `OnEnd`. If the server rejects CONNECT in `OnHeaders`, it still receives `OnEnd`. In both cases the server discards early session data, and the client can read the HTTP response body through `OnData`.

After CONNECT succeeds, use the session passed to `OnSession`. Call `Open(false)` for a bidirectional stream or `Open(true)` for a send-only stream. A datagram send makes one best-effort attempt and releases the input on return.

`OnDatagram` can pass its borrowed input directly to `s.Datagram` because an accepted send copies the payload before returning.

On a bidirectional stream, `Reset` ends sending and `Stop` ends delivery of incoming data. For example, if `Reset(31)` and `Stop(32)` both succeed, the pending send callback runs once with the accepted byte count and `webtransport.ResetError(31)`. `OnEnd` reports `webtransport.ResetError(32)`. Closing the connection before the callbacks run preserves both results.

Once `Reset` succeeds, further sends and calls to `Reset` return `zh3.ErrClosed`. A successful `Session.Close` prevents new streams and stops datagram sends through both the session and its CONNECT exchange.

## Protocol support

HTTP/3 uses static QPACK and limits each decoded field section to 8 KiB. Request priorities are opt-in.

Ordinary CONNECT carries stream data only. For Extended CONNECT, enable `Config.ExtendedConnect` on both endpoints. Enable `Config.Datagrams` to negotiate QUIC DATAGRAM frames. Configuring WebTransport enables both settings.

DATAGRAM capsules travel on the CONNECT stream even when `Config.Datagrams` is off. `zh3` recognizes HTTP Datagrams for `connect-udp`, `connect-ip` and negotiated WebTransport. List any other Extended CONNECT protocols that support them in `Config.DatagramProtocols`.

For `connect-udp` and `connect-ip`, respond in the server’s `OnHeaders` callback before waiting for tunnel data. `OnCapsule` receives payload fragments. If it’s unset, `OnData` receives the encoded bytes. The same HTTP field and status restrictions apply in both cases.

WebTransport targets [draft 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). Dynamic QPACK, server push, and multiple WebTransport sessions per connection are disabled.

[Caller guide](AGENTS.md) · [Measurements](benchmarks.md) · [MIT](LICENSE)
