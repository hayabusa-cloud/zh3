# Using zh3

Use `code.hybscloud.com/zh3` for HTTP/3 and WebTransport on Go 1.27+ and Linux 6.18+ with `io_uring`. Start with the [loopback example](examples/loopback/main_linux.go).

## Drive a connection

- Mount `b.Middleware()` before creating the `urex` runtime. A successful `BindFD` transfers socket ownership to the runtime. Keep operations and nonblocking callbacks on its owner. Return before polling again.
- Supply TLS credentials and trust, a deadline and a WebTransport server policy. Each successful `Accept` or `Dial` consumes one opening.
- After `Conn.Request` returns `iox.ErrWouldBlock`, call `WaitRequest(fn)`. A nil error means retry immediately. Only `iox.ErrWouldBlock` registers `fn`. Retry when `fn` receives nil. A wake reserves no capacity.
- Retry a [busy send](README.md#retry-a-blocked-operation) when the preceding command’s result callback reports success. Refusal retains nothing. After admission, zh3 owns retries. Keep the input immutable through callback return or, with a nil callback, until connection close.
- Consume or copy borrowed input before returning. A short count pauses delivery until `Resume`. Keep local send progress, receive FIN and application acknowledgment distinct.
- Use a session only after `OnSession`. Handles and stream IDs belong to one connection. Each datagram send is one best-effort attempt.
- For server `GoAway`, choose a multiple of four above every admitted request ID. Later cutoffs can only stay the same or decrease. Handle `OnGoAway` for the connection and `OnDrain` for one session. Existing sessions can still open streams above the cutoff.

## Reason about one operation

In a [guarded response](agents/ready.md), `iox` distinguishes progress from the reason to pause. A `tempo` cursor tracks the remaining bytes. A `cove` condition checks permission before each attempt. Use `kont` to retain a suspended action. Advance it on the owner with `takt`. Use `sess` to track what each peer still owes.

For complex changes, model the protocol in [Koto](https://code.hybscloud.com/Koto) and generate Go from its checked intermediate representation.

## Verify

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
