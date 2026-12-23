# Open and drain a connection

1. Create a binding with `zh3.NewBinding`. [Apply `b.Middleware()`](../README.md#mount-zh3-on-urex) before `urex.NewRuntime`. If later setup fails, call `rt.Shutdown()`.
2. Bind a UDP socket. For `Dial`, use a concrete local IP in the peer’s address family. `Dial` uses `b.LocalAddr()` and rejects a wildcard address. Pass the descriptor to `b.BindFD`. Success transfers ownership to the runtime. On failure, close it yourself.
3. Configure TLS 1.3 with `NextProtos` empty or containing only `h3`. On the server, set `cfg.Server = true` and supply a [static ECDSA or Ed25519 certificate and key](https://github.com/hayabusa-cloud/zqic/blob/v0.1.2/transport.md#opening-a-connection) in `cfg.TLS.Certificates`. On the client, set `cfg.TLS.ServerName` and `cfg.TLS.RootCAs`.
4. Call `p, err := b.Prepare(cfg)` for each connection. Check `err` before using `p`. Preparation fails in Go’s FIPS 140 mode.
5. Call `b.Accept(p)` to arm one server opening or `b.Dial(peer, p)` to start a client connection. Success consumes `p` and returns a `*zh3.Conn` before the handshake completes. On refusal, reuse `p` or call `p.Close()`.
6. Start the loop with `rt.Run(ctx)`. Handle opening failures in `OnOpen(c, err)` because no `OnClose` follows. On success the client can [issue requests](exchange.md). Wait for `OnSettings` before [Extended CONNECT](connect.md).

Use `c.SetDeadline(t)` to bound the opening and subsequent work. Clear a pending deadline with `c.SetDeadline(time.Time{})`. An already due deadline aborts the connection.

## Retry a blocked opening

`Options.Connections` counts pending and active connections together and defaults to one. A slot becomes free after a failed `OnOpen` or an established connection’s `OnClose` returns. QUIC can hold its own slot longer while closing or draining.

On `iox.ErrWouldBlock` from `Accept` or `Dial`, keep the same opening. No callback signals available capacity. Schedule a retry with backoff on the owner, for example via `urex.DriverState.Deadline`. Call `p.Close()` if you stop retrying.

## Drain before closing

On the server, call `c.GoAway(cut)` to reject requests at or above `cut`. Choose a multiple of four above every admitted request ID. Cutoffs cannot increase. On `iox.ErrWouldBlock`, the cutoff stays unchanged. Retry in `Config.OnControlReady`.

After `OnGoAway`, the client stops issuing requests and decides which to replay elsewhere. Existing [WebTransport sessions](webtransport.md#drain-and-close) can still open streams above the cutoff.

Call `c.Close()` after outstanding work finishes or `c.Abort(err)` to force teardown. [Check shutdown order](verification.md#connection-lifetime) on an established connection. The connection settles stream commands, notifies remaining request waiters of the cause and calls `OnClose`, in that order.

To stop the entire runtime from a callback, call `rt.Stop()` and return. If `errors.Is(err, urex.ErrDrainTimeout)` after `rt.Run` or `rt.Shutdown`, the runtime still owns resources. Retry `rt.Shutdown()` on the same goroutine.
