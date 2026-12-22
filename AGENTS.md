# Using zh3

`code.hybscloud.com/zh3` supports concurrent HTTP/3 requests and one WebTransport session per QUIC connection. One `urex` event loop drives QUIC and runs your callbacks.

## Caller guides

- [Connection setup and shutdown](agents/connection.md) · [HTTP requests and responses](agents/exchange.md)
- [CONNECT tunnels](agents/connect.md) · [WebTransport sessions](agents/webtransport.md)
- [Backpressure and retries](agents/README.md) · [Guarded responses](agents/ready.md)

## Ownership

- Call zh3 on the goroutine driving `urex`. Keep callbacks nonblocking and return before polling again. Stream IDs are local to a connection.
- Incoming fields, bytes and strings are borrowed for the callback. Copy bytes before retaining them or passing them to `Send`. Use `strings.Clone` for strings you keep.
- A refused `Send` or `SendWhen` retains nothing. On a `nil` return, zh3 retries the unsent bytes and calls the supplied callback once. Keep the input unchanged until that callback returns or, without one, until connection close.

## Reason about one write

In the [`GET /ready` example](agents/ready.md), QUIC accepts `re` before the write stalls. If the service starts draining, the server can stop before `ady`. Its callback still reports two accepted body bytes. The client checks the full body and a successful `OnEnd` before reporting readiness.

- Use [sess](https://code.hybscloud.com/sess) for the local checker’s send and the handler’s matching receive.
- Keep the [kont](https://code.hybscloud.com/kont) suspension while the receive waits.
- Use [takt](https://code.hybscloud.com/takt) to step the receive on the event loop.
- On [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), retry the receive when notified or the full refused send when the pending command succeeds.
- Use [tempo](https://code.hybscloud.com/tempo) to track the verdict and whether the service has started draining.
- Use a [cove](https://code.hybscloud.com/cove) condition with `SendWhen` to check readiness before each write attempt.

For complex protocols, use [Koto](https://code.hybscloud.com/Koto) as an intermediate representation to reason about both endpoints and compile supported operations to Go.

## Verify

Run the [loopback example](examples/loopback/main_linux.go) from the zh3 checkout with Go 1.27+, Linux 6.18+, UDP loopback and `io_uring`. Default arm64 builds require FEAT_LSE2. [`Binding.Prepare`](agents/connection.md) returns an error in Go’s FIPS 140 mode.

```sh
GOWORK=off go run ./examples/loopback
```

Expect `GET /ready 200 ready` and `WebTransport session established`. For changes to zh3 itself, see [verification](agents/verification.md).
