# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**English** | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

HTTP/3 and WebTransport in pure Go, backed by `io_uring` on Linux.

## Overview

`zh3` implements HTTP/3 and WebTransport over QUIC in Go. Each connection supports concurrent HTTP requests and one WebTransport session.

For example, a monitoring service can stream temperature readings over WebTransport while answering `GET /ready` over HTTP/3. Both handlers run on the same [urex](https://pkg.go.dev/code.hybscloud.com/urex) event loop, which drives the [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) transport and uses `io_uring` for UDP I/O on Linux.

A capacity check for `GET /ready` might take longer than the interval between readings. The handler can save the next step and return, leaving the loop free to send another reading. When the result arrives, the application resumes the request on the same loop.

## Installation

Use Go 1.27 or later and Linux 6.18 or later with `io_uring` enabled. Default arm64 builds require FEAT_LSE2. [`Binding.Prepare`](agents/connection.md) returns an error in Go’s FIPS 140 mode.

To add `zh3` to your Go module, run `go get code.hybscloud.com/zh3`. To try the examples, clone the [`zh3` repository](https://github.com/hayabusa-cloud/zh3) and run the commands below from its root.

## Test the server locally

The [loopback example](examples/loopback/main_linux.go) generates a temporary TLS certificate and starts a server and a test client on one UDP socket. It checks both `GET /ready` and a WebTransport session at `/session`.

```sh
GOWORK=off go run ./examples/loopback
```

The client may receive the GET response before or after the session opens. Once both operations succeed, the program prints these lines and exits.

```text
GET /ready 200 ready
WebTransport session established
```

The client sends GET when `OnOpen` reports success. To open the WebTransport session, it waits for `OnSettings` to confirm `Connect`, `Datagram` and `WebTransport` before sending an Extended CONNECT request.

## Start a WebTransport server

With a certificate and private key, the same program runs as a standalone server. For a local test, use OpenSSL 3 to create a one-day certificate for `loopback.test` in a temporary directory. The last command prints the certificate path.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

If you already have a certificate for `loopback.test`, run only `demo=$(mktemp -d)` to create the example directory and use your own paths for `-cert` and `-key` in both server commands.

Start the server in the same shell.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

The server prints its UDP address and waits for one connection. It exits when the connection closes or after one minute.

```text
Listening on 127.0.0.1:4433
```

To test the echo handler, use a WebTransport draft 17 client that trusts the certificate. Connect to `127.0.0.1:4433` with `loopback.test` as the TLS server name, open `/session` with `Origin: https://loopback.test`, and send `ping` as a datagram. The server tries to echo it once.

## Mount zh3 on urex

To serve both routes in your application, configure their handlers in one `zh3.Config`. The `serve(ctx, cfg)` function below uses a `zh3.Binding` to attach HTTP/3 and QUIC to the urex event loop.

1. Create the binding with `zh3.NewBinding`. Install `b.Middleware()` with `urex.Apply` before calling `urex.NewRuntime`.
2. Bind a UDP socket with `sock.ListenUDP4`. Once `b.BindFD` succeeds, the runtime owns the socket and closes it at shutdown.
3. Prepare one handshake with `b.Prepare(cfg)`. A successful `b.Accept(opening)` transfers the opening to `zh3` without waiting for a client.
4. Call `rt.Run(ctx)` to start the event loop on the calling goroutine.

<details>
<summary>Show the complete Go server</summary>

Save the program as `main.go` in `$demo`. The small ring and 256 KiB of registered buffers limit how much memory the server locks.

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

The server cancels its context in `OnOpen` if the handshake fails, or in `OnClose` when an established connection closes. After `rt.Run(ctx)` returns, `defer rt.Shutdown()` releases the runtime’s resources.

Each request has its own `zh3.Exchange`. For `GET /ready`, `handleHeaders` passes `sendReady` to `x.Headers`. Once the headers are written, `sendReady` calls `x.Send` with the body and the next callback, `finish`. When QUIC accepts the body, `finish` queues FIN to mark the end of the response.

## WebTransport sessions

For `/session`, the server keeps the CONNECT stream open for the lifetime of the session. The [WebTransport handler](webtransport/session.go) checks the path and `Origin` in `Allow`. If the check passes, `OnHeaders` accepts CONNECT with a `200` response that omits `Content-Type` and `Content-Length`. Other routes that reach `handleHeaders` receive `404`.

If `Allow` is unset or returns `false`, `zh3` sends `403` without calling the server’s `OnHeaders` or `OnEnd`. If the server rejects CONNECT in `OnHeaders`, it still receives `OnEnd`. In both cases the server discards early session data, and the client can read the HTTP response body through `OnData`.

Once CONNECT succeeds, `OnSession` receives a usable session, even if `GET /ready` is still pending.

Datagrams suit live readings when a new sample can replace a lost one. `s.Datagram` makes one attempt and copies the payload on success, so `OnDatagram` can echo the borrowed bytes directly.

### Send a reading on a stream

To deliver a complete initial reading, open a [send-only stream](agents/webtransport.md#streams-and-datagrams) and mark the end of the reading with FIN. The datagram echo stays active.

Add this block to `main` just before `err = serve(ctx, cfg)`. That way, both callbacks are in place when `b.Prepare` copies the handler.

```go
reading := []byte("temp_c=21.5\n")
sendReading := func(s webtransport.Session) {
	stream, err := s.Open(true)
	if err != nil {
		return
	}

	done := func(st webtransport.Stream, _ int, err error) {
		if err != nil || st.Finish(nil) != nil {
			_ = st.Reset(1)
		}
	}
	if err := stream.Send(reading, done); err != nil {
		_ = stream.Reset(1)
	}
}
cfg.WebTransport.OnSession = sendReading
cfg.WebTransport.OnStreamAvailable = func(s webtransport.Session, uni bool) {
	if uni {
		sendReading(s)
	}
}
```

If `s.Open(true)` returns `iox.ErrWouldBlock`, `sendReading` returns to the event loop. `OnStreamAvailable` calls it again when `uni` is true. Other opening errors skip this reading. To receive a reply on the same stream, open a bidirectional stream with `s.Open(false)`.

Once `stream.Send` returns `nil`, keep `reading` unchanged until `done` returns. On success, `done` calls `Finish` to queue FIN for this stream. The session stays open. If sending or finishing fails, the example calls `Reset(1)`.

On the peer, `OnStream` identifies the incoming stream. Collect its bytes in `webtransport.Handler.OnData`. A single send can span several callbacks. When `OnEnd` reports success, the complete reading should be `temp_c=21.5\n`.

### Close a stream or session

On a bidirectional stream, `Reset` ends sending and `Stop` ends delivery of incoming data. For example, if `Reset(31)` and `Stop(32)` both succeed, the pending send callback runs once with the accepted byte count and `webtransport.ResetError(31)`. `OnEnd` reports `webtransport.ResetError(32)`. Closing the connection before the callbacks run preserves both results.

Once `Reset` succeeds, further sends and calls to `Reset` return `zh3.ErrClosed`. A successful `Session.Close` prevents new streams and stops datagram sends through both the session and its CONNECT exchange.

## Check readiness asynchronously

So far, `handleHeaders` answers `GET /ready` immediately. To [check capacity first](agents/ready.md), let the handler return while the check runs. The event loop can keep sending readings in the meantime.

For an in-process check, create a [pair of endpoints](https://pkg.go.dev/code.hybscloud.com/sess) with `ep, checker := sess.New()`. Send the result on `checker` and receive it on `ep`. Allow one outstanding check per pair.

In the `GET /ready` branch of `OnHeaders`, [prepare the receive](https://pkg.go.dev/code.hybscloud.com/takt) and try it once. If the result hasn’t arrived, `pending` records [where to resume](https://pkg.go.dev/code.hybscloud.com/kont).

```go
receive := kont.ExprPerform(sess.Recv[bool]{})
_, pending := takt.Step(receive)
available, next, err := sess.Advance(ep, pending)
```

- If `err` is [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), `next` is the original `pending`. Save it with `x` and `ep`, then return without calling `x.Headers`. Once `sess.Send[bool]` succeeds on `checker`, notify the urex event loop and retry `sess.Advance(ep, pending)` there.
- If `err` is `nil`, the receive is complete. `available` holds the result and `next` is `nil`.

The client can finish sending the request while the check is pending. On the server, `OnEnd(x, nil)` signals that the request has arrived in full. You can still send the response.

If you abandon the check, call `pending.Discard()` on the event loop. This ends only the local wait. If the exchange is still open and you haven’t queued final headers, send `503` with `finish` as the callback to `x.Headers` or call `x.Cancel()`. Consume any late result before reusing the pair.

A positive result can arrive after the service starts draining. Update the [readiness state](https://pkg.go.dev/code.hybscloud.com/tempo) with `state = state.Step(event)` when the result arrives and when draining begins. Define `state.Observe()` to return true only if the check passed and the service still accepts work.

## Send a response while it is still valid

When the check finishes, use `state.Observe()` to choose the status before calling `x.Headers`.

- If it returns false, send `503` and pass `finish` as the callback to end the response without a body.
- If it returns true, send `200`. Create `r := &reply{x: x}` and pass `r.sendReady` to `x.Headers` in place of `sendReady`.

Once `zh3` accepts the headers, the status is final. For the `200` response, `SendWhen` lets you stop sending the body if the service starts draining. Keep `r` with the request and call `r.invalidate()` on the urex event loop when draining begins.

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

After the headers succeed, `r.sendReady` submits the body. If `SendWhen` refuses the send, this example cancels the exchange. On a `nil` return, `zh3` handles retries. Keep `ready` unchanged until `r.done` returns or, without a callback, until the connection closes.

Before each write attempt, `SendWhen` evaluates the [condition](https://pkg.go.dev/code.hybscloud.com/cove) `current`. Here, `r.invalidate()` sets `r.stale` and calls `Recheck` to schedule another evaluation even if no packet arrives. If `current` reads `state.Observe()` directly, call `Recheck` when that state changes.

For example, suppose QUIC accepts the two-byte DATA frame header, then accepts `re` and returns `(2, iox.ErrWouldBlock)` to `zh3`. Only `ady` remains. The result callback runs once and counts only body bytes.

| Next event | Result callback | Server action |
| --- | --- | --- |
| QUIC accepts `ady`. | `r.done(x, 5, nil)` | Record 5 and queue FIN. |
| The check is stale at the next attempt. | `r.done(x, 2, zh3.RequestCancelled)` | Record 2 and stop. |
| The deadline set by `x.SetDeadline` expires first. | `r.done(x, 2, context.DeadlineExceeded)` | Record 2 and stop. |

The count measures local progress. The loopback client checks the status in `OnHeaders` and collects the body in `OnData`. It reports readiness only after `OnEnd` succeeds and the complete body matches `ready`. Receiving `200` and `re` followed by a stream reset is insufficient.

The [guarded write test](lifetime_linux_test.go) pauses a simulated writer after `re`, then resumes the write or revokes permission. The [progress test](internal/wire/progress_test.go) checks the frame and body counts at every split. Run both without opening a socket.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

`TestGuardedReady` also checks that `sess.Advance` preserves the pending receive while the queue is empty. The same receive completes once the sender supplies a value.

## Retry a blocked operation

The return value of `SendWhen` tells you who retries.

- On `nil`, `zh3` owns the pending write. If the check still passes when writing resumes, `zh3` sends only `ady`.
- On `iox.ErrWouldBlock`, a previous command is still pending. The new call retains no input and schedules no callback. Retry the entire `ready` payload when the previous command succeeds.

Each operation has its own retry signal. A notification reserves no capacity.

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

On the receive side, fields and data are valid only during the callback. Copy anything you need to keep. In `OnData`, return the number of bytes consumed. A short count pauses delivery on that stream. Call `Resume` on the event loop when you can accept more.

## Serve multiple clients

The example stops the event loop when its one connection closes. To serve several clients, keep the urex context alive for the lifetime of the service. Handle connection failures in `OnOpen` and release per-connection resources in `OnClose` without canceling the shared context.

For example, `zh3.Options{Connections: 2, Streams: 2}` allows up to two pending or active connections in total. For each new client, call `b.Prepare(cfg)` and pass the resulting opening to `b.Accept(opening)`.

Even after `OnClose` returns, QUIC may still hold a slot while the connection closes or drains. If `b.Accept` returns `iox.ErrWouldBlock`, no callback will tell you when capacity returns. Keep `opening` and [schedule a delayed retry](agents/connection.md#retry-a-blocked-opening) on the urex event loop. If you stop retrying, call `opening.Close()`.

On each connection, `GET /ready` and CONNECT can occupy both HTTP request slots. The server can still open up to two WebTransport streams, subject to the peer’s QUIC limits. Send-only and bidirectional streams share that separate limit.

To [drain a connection](agents/connection.md#drain-before-closing), use `Conn.GoAway` to limit new HTTP requests and `Session.Drain` to ask the peer to wind down the session. Call `Conn.Close` when outstanding work finishes.

## Protocol support

HTTP/3 uses static QPACK and limits each decoded field section to 8 KiB. Request priorities are opt-in.

Ordinary CONNECT carries stream data only. For Extended CONNECT, enable `Config.ExtendedConnect` on both endpoints. Enable `Config.Datagrams` to negotiate QUIC DATAGRAM frames. Configuring WebTransport enables both settings.

DATAGRAM capsules travel on the CONNECT stream even when `Config.Datagrams` is off. `zh3` recognizes HTTP Datagrams for `connect-udp`, `connect-ip` and negotiated WebTransport. List any other Extended CONNECT protocols that support them in `Config.DatagramProtocols`.

For `connect-udp` and `connect-ip`, respond in the server’s `OnHeaders` callback before waiting for tunnel data. `OnCapsule` receives payload fragments. If it’s unset, `OnData` receives the encoded bytes. The same HTTP field and status restrictions apply in both cases.

WebTransport targets [draft 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). Dynamic QPACK, server push, and multiple WebTransport sessions per connection are disabled.

[Caller guide](AGENTS.md) · [Measurements](benchmarks.md) · [MIT](LICENSE)
