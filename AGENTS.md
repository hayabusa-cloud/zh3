# Using zh3

Use `code.hybscloud.com/zh3` for concurrent HTTP/3 requests and one WebTransport draft 17 session per QUIC connection. One `urex` event loop drives QUIC and runs your callbacks.

## Caller guides

- [Open a connection](agents/connection.md) with one prepared opening per `Accept` or `Dial`. Start ordinary [HTTP requests](agents/exchange.md) when `OnOpen` succeeds.
- For [Extended CONNECT](agents/connect.md), check peer support in `OnSettings`. Use a [WebTransport session](agents/webtransport.md) only once `OnSession` supplies it.
- [Handle backpressure](agents/README.md) according to the call that blocked. A wake reserves no capacity.

## Ownership

- After setup, call zh3 on the goroutine driving `urex`. Keep callbacks nonblocking and return before polling again. Scope stream IDs to their connection.
- Incoming fields, strings and bytes are borrowed for the callback. Use `strings.Clone` for strings you keep and copy bytes before retaining them or lending them to a send.
- A refused `Send` or `SendWhen` keeps nothing and schedules no callback. On a `nil` return, zh3 retries the unsent suffix. Keep the input unchanged until the result callback returns or, without one, until connection close.
- Each accepted send calls the supplied callback once. Its count includes locally accepted bytes even on error. Check [response completion](agents/exchange.md#receive-and-cancel) separately on the client.

## Compose operations

Choose the roles needed to explain what advanced, who owns the remaining work and when it may resume. [Follow a guarded response](agents/ready.md) from the local check to the client’s result.

- [`iox`](https://code.hybscloud.com/iox) separates progress from the control outcome.
- [`kont`](https://code.hybscloud.com/kont) holds a suspended action that can resume at most once.
- [`tempo`](https://code.hybscloud.com/tempo) tracks what remains due after each event.
- [`cove`](https://code.hybscloud.com/cove) checks current permission before each attempt.
- [`takt`](https://code.hybscloud.com/takt) dispatches effects and routes completions on the owner.
- [`sess`](https://code.hybscloud.com/sess) describes the order of typed actions between peers.

For complex protocols, use [Koto](https://code.hybscloud.com/Koto) as a reasoning language and intermediate representation to verify both endpoints and compile supported parts to Go.

## Verify

From the zh3 checkout on Linux with Go 1.27+, check [partial writes](agents/ready.md#guard-the-body) without opening a socket. After the DATA header and `re`, the simulated writer counts two body bytes. It either continues with `ady` or stops on revocation.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

Run the [loopback example](examples/loopback/main_linux.go) on Linux 6.18+ with UDP loopback and `io_uring`. Default arm64 builds require FEAT_LSE2. `Binding.Prepare` fails in Go’s FIPS 140 mode.

```sh
GOWORK=off go run ./examples/loopback
```

Expect `GET /ready 200 ready` and `WebTransport session established`. See [focused tests and contributor checks](agents/verification.md).
