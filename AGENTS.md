# Using zh3

Use `code.hybscloud.com/zh3` on Linux 6.18+ with Go 1.27+ and `io_uring`. Start with the [loopback example](examples/loopback/main_linux.go). The runtime owns the socket after `BindFD` succeeds.

- Mount the binding before creating the runtime. Drive all connection operations and callbacks on that runtime’s owner. Keep callbacks nonblocking and return before polling again.
- Supply TLS credentials and trust, an application deadline and an explicit server policy for WebTransport. Each successful `Accept` consumes one opening.
- A refused request or send retains nothing. Retry shared admission after `WaitRequest` signals. An admitted send owns its suffix and reports cumulative local body progress once. Keep its input immutable through callback return.
- Consume incoming spans or copy them before returning. A short count pauses the consumer until `Resume`. Keep send completion, receive FIN and application acknowledgment distinct.
- Call `GoAway` with a server cutoff greater than every request ID already admitted. Existing WebTransport sessions can still receive data streams above that cutoff.
- Use the WebTransport session only after `OnSession`. Stream IDs and session handles are local to the authenticated connection. A datagram is one best-effort attempt.

Run the following checks with access to a real Linux UDP socket and `io_uring`.

```sh
export GOWORK=off
go mod tidy -diff
go vet ./...
go test -count=1 -timeout=120s ./...
go test -race -count=1 -timeout=120s ./...
go run ./examples/loopback
```

See [benchmarks](benchmarks.md) for workload boundaries and execution settings.
