# Using zh3

`code.hybscloud.com/zh3` supports concurrent HTTP/3 requests and one WebTransport session per QUIC connection. The [loopback example](examples/loopback/main_linux.go) runs both peers on one `urex` event loop.

## Caller guides

| Task | Key rule |
| --- | --- |
| [Open or drain a connection](agents/connection.md) | A successful `BindFD` transfers the UDP socket to the runtime. |
| [Send a request or response](agents/exchange.md) | Use `WaitRequest` for request capacity. Retry a busy send when the pending command succeeds. |
| [Guard a response](agents/ready.md) | Use `SendWhen` if readiness can change during `GET /ready`. |
| [Choose a CONNECT tunnel](agents/connect.md) | DATAGRAM capsules can travel on the stream without QUIC DATAGRAM negotiation. |
| [Use WebTransport](agents/webtransport.md) | Open streams and send datagrams through the session passed to `OnSession`. |

## Ownership

- Run operations and nonblocking callbacks on the `urex` owner. Return before polling again. Handles and stream IDs belong to one connection.
- Copy borrowed bytes before retaining them or passing them to `Send`. Use `strings.Clone` for field names and values you keep. A short `OnData` count pauses delivery until `Resume`.
- A refused `Send` retains nothing. If it returns nil, zh3 owns retries. Keep the input immutable until the result callback returns or, without one, until connection close.

## Reason about one write

`iox` distinguishes byte progress from the reason a write stopped. A `tempo` cursor tracks the remaining bytes. A `cove` condition checks permission before each attempt. Use `kont` to retain a suspended action. Advance it on the owner with `takt`. Use `sess` to track what the peer still owes after local acceptance.

For complex protocols, use [Koto](https://code.hybscloud.com/Koto) as an intermediate representation to check each endpoint and generate Go for supported operations.

## Verify

Run checks from the module root with Go 1.27+, Linux 6.18+, UDP loopback and `io_uring`.

```sh
export GOWORK=off
go mod tidy -diff
go vet ./...
go test -count=1 -timeout=120s ./...
go test -race -count=1 -timeout=120s ./...
go run ./examples/loopback
```

Expect `GET /ready 200 ready` and `WebTransport session established`. See [benchmarks](benchmarks.md) for measurement settings.
