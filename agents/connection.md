# Open and drain a connection

1. Create a binding with `zh3.NewBinding`. [Mount `b.Middleware()`](../README.md#mount-zh3-on-urex) before `urex.NewRuntime`. Pass the bound UDP descriptor to `b.BindFD`. Close the socket yourself only if the transfer fails.
2. Configure TLS 1.3 with server credentials or client trust. Leave `NextProtos` empty or specify only `h3`. Prepare one opening with `p, err := b.Prepare(cfg)`.
3. With `Server: true`, call `b.Accept(p)` once per incoming connection. Clients call `b.Dial(peer, p)`. Success consumes `p` and returns a connection before the handshake completes. On refusal, reuse `p` or call `p.Close()`.
4. Set a deadline with `c.SetDeadline`. Start the loop with `rt.Run(ctx)` and call `rt.Shutdown()` on exit. If `OnOpen` reports an error, no `OnClose` follows.

## Drain before closing

For server `GoAway(cut)`, choose a multiple of four above every admitted request ID. Later cutoffs cannot increase. On `iox.ErrWouldBlock`, retry in `Config.OnControlReady`.

After `OnGoAway`, stop issuing requests on that connection. The client decides which requests to replay. Existing [WebTransport sessions](webtransport.md) can still open streams above the cutoff.

Call `c.Close()` after outstanding work finishes or `c.Abort(err)` to force teardown. Pending commands settle before `OnClose`.

```sh
GOWORK=off go test -count=1 -run '^Test(Opening|AbortOpening|DeadlineBeforePoll|GoAway|Shutdown)$' .
```
