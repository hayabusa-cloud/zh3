# Open and drain a connection

1. Create a binding with `zh3.NewBinding`. [Apply `b.Middleware()`](../README.md#mount-zh3-on-urex) before `urex.NewRuntime`. Defer `rt.Shutdown()`.
2. Pass a bound UDP descriptor to `b.BindFD`. Success transfers ownership to the runtime. On failure, close the socket yourself.
3. Configure TLS 1.3. On the server, set `cfg.Server = true` and supply a certificate and private key in `cfg.TLS.Certificates`. On the client, set `cfg.TLS.ServerName` and `cfg.TLS.RootCAs`. Leave `NextProtos` empty or specify only `h3`.
4. Call `p, err := b.Prepare(cfg)` for each connection. Check `err` before using `p`. Preparation fails in Go’s FIPS 140 mode. See the [zqic TLS requirements](https://github.com/hayabusa-cloud/zqic/blob/v0.1.1/transport.md#opening-a-connection).
5. Pass `p` to `b.Accept(p)` on the server or `b.Dial(peer, p)` on the client. Success consumes `p` before the handshake completes. On refusal, reuse it or call `p.Close()`.
6. Start the loop with `rt.Run(ctx)`. Clients can [issue requests](exchange.md) after `OnOpen` succeeds. Wait for `OnSettings` before [Extended CONNECT](connect.md).

`Options.Connections` counts pending and active connections together. The default is one.

On the returned connection, `c.SetDeadline(t)` covers the handshake and subsequent work. Clear it with `c.SetDeadline(time.Time{})`.

## Retry a blocked opening

If the handshake fails, the binding releases its slot after `OnOpen` returns. For an established connection, it releases the slot after `OnClose` returns. QUIC can keep its own slot longer while the connection closes or drains.

If `b.Accept(p)` or `b.Dial(peer, p)` returns `iox.ErrWouldBlock`, you still own `p`. No callback signals when capacity returns. Retry with backoff on the urex event loop. For example, an application driver can set `urex.DriverState.Deadline` to the time of the next attempt. If you stop retrying, call `p.Close()`.

## Drain before closing

A server’s `c.GoAway(cut)` rejects requests at or above `cut`. Choose a multiple of four above every admitted request ID. Cutoffs cannot increase. A [blocked call](README.md) leaves the cutoff unchanged.

After `OnGoAway`, the client stops issuing requests and decides which to replay elsewhere. Existing [WebTransport sessions](webtransport.md) can still open streams above the cutoff.

Call `c.Close()` after outstanding work finishes or `c.Abort(err)` to force teardown.

[Check both opening outcomes](verification.md#connection-lifetime). If `OnOpen` reports an error, no `OnClose` follows. Otherwise pending commands settle before `OnClose`.
