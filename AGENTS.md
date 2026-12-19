# Using zh3

`code.hybscloud.com/zh3` supports concurrent HTTP/3 requests and one WebTransport session per QUIC connection. One `urex` event loop drives QUIC and runs your callbacks.

## Caller guides

- [Connection setup and shutdown](agents/connection.md) · [HTTP requests and responses](agents/exchange.md)
- [CONNECT tunnels](agents/connect.md) · [WebTransport sessions](agents/webtransport.md)
- [Backpressure and retries](agents/README.md) · [Guarded responses](agents/ready.md)

## Ownership

- Call zh3 on the goroutine driving `urex`. Keep callbacks nonblocking and return before polling again. Stream IDs are local to a connection.
- Incoming fields, bytes and strings are borrowed for the callback. Copy bytes before retaining them or passing them to `Send`. Use `strings.Clone` for strings you keep.
- A refused `Send` retains nothing. On a `nil` return, zh3 owns retries and invokes the supplied callback once. Keep the input unchanged until that callback returns or, without one, until connection close.

## Reason about one write

In the [`GET /ready` example](agents/ready.md), `iox` distinguishes partial progress from the reason a write stopped. A `tempo` cursor tracks the remaining body bytes. A `cove` condition checks readiness before each attempt.

Use `kont` for a suspended action that can resume at most once. Advance it on the event loop with `takt`. Model each peer’s next send or receive with `sess`.

For complex protocols, use [Koto](https://code.hybscloud.com/Koto) as an intermediate representation to reason about both endpoints and compile supported operations to Go.

## Verify

From the zh3 checkout, run the [loopback example](examples/loopback/main_linux.go) with Go 1.27+, Linux 6.18+, UDP loopback and `io_uring`. Default arm64 builds require FEAT_LSE2.

```sh
GOWORK=off go run ./examples/loopback
```

Expect `GET /ready 200 ready` and `WebTransport session established`. For changes to zh3 itself, see [verification](agents/verification.md).
