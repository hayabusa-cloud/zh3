# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

`zh3` implements HTTP/3 and WebTransport in pure Go for Linux clients and servers. A single QUIC connection can carry concurrent HTTP requests and one WebTransport session.

[zqic](https://pkg.go.dev/code.hybscloud.com/zqic) provides QUIC. One [urex](https://pkg.go.dev/code.hybscloud.com/urex) event loop drives the stack, handles UDP I/O through `io_uring`, and runs your callbacks.

## Run a client and server together

The [loopback example](examples/loopback/main_linux.go) starts both endpoints on one UDP socket and generates a temporary TLS certificate. Run it from the repository root with Go 1.27 or later and Linux 6.18 or later with `io_uring` enabled.

```sh
GOWORK=off go run ./examples/loopback
```

The client sends `GET /ready` and opens a WebTransport session at `/session`. Once both succeed, the program prints the following lines and exits.

```text
GET /ready 200 ready
WebTransport session established
```

The first line shows the HTTP status `200` and response body `ready`. The second confirms that the client received the session in `OnSession`. Both operations share one QUIC connection and can finish in either order.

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

Configure a WebTransport client to trust the certificate. Connect to `127.0.0.1:4433` with `loopback.test` as the TLS server name and open `/session` with `Origin: https://loopback.test`. For example, send `ping` as a datagram. The server tries to echo each datagram once.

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

Suppose the service becomes unavailable while the server is sending `ready`. To stop sending the remaining bytes, change only `sendReady`. The HTTP routing, WebTransport handler, and event loop stay the same.

Define `reply` at package scope. In `sendReady`, create `r := &reply{x: x}` and replace `x.Send(ready, finish)` with `r.send(ready)`. Keep `r` with the readiness check. If the result becomes stale, call `r.invalidate()` on the urex loop.

```go
type reply struct {
	x        zh3.Exchange
	stale    bool
	accepted int
	err      error
}

func (r *reply) send(body []byte) error {
	current := func(zh3.Exchange) bool { return !r.stale }
	return r.x.SendWhen(body, current, r.done)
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

Once `r.send(ready)` returns `nil`, `zh3` takes responsibility for retries. Keep `ready` unchanged until `r.done` returns. If you pass a `nil` callback, keep the buffer unchanged until the connection closes.

`SendWhen` checks the [cove](https://pkg.go.dev/code.hybscloud.com/cove) condition before each attempt. `Recheck` schedules another check on the event loop even if no packet arrives.

For example, suppose QUIC accepts the two-byte DATA header and the first two body bytes, `re`. The body write returns `(2, iox.ErrWouldBlock)` to `zh3`. Only `ady` remains. The callback runs once and counts only the body bytes accepted locally.

| Next event | Result callback | Server action |
| --- | --- | --- |
| QUIC accepts `ady`. | `r.done(x, 5, nil)` | Record 5 and queue FIN. |
| The check is stale at the next attempt. | `r.done(x, 2, zh3.RequestCancelled)` | Record 2 and stop. |
| The deadline set by `x.SetDeadline` expires first. | `r.done(x, 2, context.DeadlineExceeded)` | Record 2 and stop. |

The client verifies delivery separately. It collects the body in `OnData` and checks for `ready` when `OnEnd` succeeds.

The [progress test](internal/wire/progress_test.go) uses [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) to check both frame and body counts at every split. The [guarded send test](lifetime_linux_test.go) resumes or discards a [kont](https://pkg.go.dev/code.hybscloud.com/kont) suspension and uses [sess](https://pkg.go.dev/code.hybscloud.com/sess) to show why a receiver can still be waiting after a successful send.

## Retry a blocked operation

If `r.send(ready)` itself returns [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), you are responsible for retrying. `zh3` retains neither the input nor the callback. Retry the full operation as shown below. A readiness notification reserves no capacity.

| Operation | When to retry |
| --- | --- |
| `Conn.Request` | Call `Conn.WaitRequest(fn)`. Retry immediately if the returned error is `nil`. If it is `iox.ErrWouldBlock`, retry when `fn` receives `nil`. |
| `Exchange.Send`, `Exchange.SendWhen`, `Stream.Send` | When the preceding command’s result callback reports success. |
| `Session.Open` | In `OnStreamAvailable`, using the same `uni` value. |
| `Session.Drain`, `Session.Close` | In the session’s `OnControlReady`. |
| `Conn.GoAway`, `Exchange.SetPriority` | In the connection’s `OnControlReady`. |

For an outgoing connection, pass the `Opening` to `b.Dial`. If `b.Accept` or `b.Dial` fails, reuse the `Opening` or release it with `Opening.Close`.

When a request and a WebTransport stream can both open, `zh3` [notifies their callers in registration order](wake_linux_test.go). Repeated blocked calls to `Session.Open` with the same `uni` value share one wait and keep its original place.

Received fields and data are valid only during the callback. Copy anything you need to keep. In `OnData`, return the number of bytes you consumed. Returning less than the length of the input pauses delivery on that stream until you call `Resume`.

## WebTransport sessions

The loopback client sends GET in `OnOpen`. Before it sends extended CONNECT, it checks the server’s settings in `OnSettings`.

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
