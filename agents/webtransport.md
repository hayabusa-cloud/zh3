# Use WebTransport

Set `Config.WebTransport` on both endpoints before `Prepare` copies the [`webtransport.Handler`](../webtransport/session.go). This enables Extended CONNECT, HTTP Datagrams and QUIC reliable resets for one draft 17 session per connection. If you set `Options.SendBuffer`, choose a power of two of at least 16 bytes.

## Establish a session

- **Client.** In `OnSettings`, check `Connect`, `Datagram` and `WebTransport`. Send [Extended CONNECT](connect.md) with `:scheme` set to `https` and `:protocol` to `webtransport-h3`. Check the return from [`c.Request`](../examples/loopback/main_linux.go). If the peer advertises all three settings but lacks QUIC reliable reset support, `Request` returns `zh3.ErrState` before opening a stream. Ordinary HTTP requests are still available.
- **Server.** Check the path and `Origin` in `Allow`, including the case of a missing origin. If `Allow` is nil or returns false, zh3 sends `403` without calling the server’s `OnHeaders` or `OnEnd`. Accept with `200` in `OnHeaders`. Rejecting there still produces `OnEnd`.

Omit `content-type` and `content-length` on the request and successful response. If `Handler.Protocol` is set, offer its quoted token in `wt-available-protocols` and select it in `wt-protocol`.

While CONNECT is pending or accepted, leave `Send` and `Finish` on the exchange to zh3. A [reset during the reply](../association_linux_test.go) can prevent establishment even after `x.Headers` returns `nil`. Start session work in `OnSession(s)`. Use `s.ID()` to match the CONNECT exchange. On the client, handle [HTTP rejection](connect.md#handle-a-rejection) through the HTTP callbacks in `Config`.

## Streams and datagrams

Use a stream for ordered bytes. Use `s.Datagram(p)` for a message you can afford to lose.

- Open a bidirectional stream with `s.Open(false)` or a send-only stream with `s.Open(true)`. [Retry a blocked open](README.md#open-a-webtransport-stream) in `OnStreamAvailable` with the same boolean. Peer streams arrive in `OnStream`.
- For [one reading per stream](../README.md#send-a-reading-on-a-stream), call `Stream.Finish` after the last successful send result. Use its callback to check local completion. A send-only stream has no local `Handler.OnEnd`.
- When receiving, copy any bytes you keep from `Handler.OnData`. A short count pauses delivery. Call `Stream.Resume` after the callback returns and you can consume more. Check `Handler.OnEnd` for the receive result.
- `Reset` stops sending. `Stop` stops receiving. `OnStop` reports the peer’s request to stop sending.
- `Handler.OnDatagram` borrows one complete message from a QUIC DATAGRAM frame or DATAGRAM capsule. Capsule payloads over 8 KiB are discarded. You can echo the bytes with `s.Datagram(p)` during the callback. It copies on success and never retries.

[Check both directions](verification.md#webtransport) with a send pending. If `Reset(31)` and `Stop(32)` both succeed, the send reports `webtransport.ResetError(31)` and `Handler.OnEnd` reports `webtransport.ResetError(32)` even if the connection closes first.

## Drain and close

`s.Drain()` asks the peer to wind down this session. Handle `OnDrain` separately from connection-wide [`OnGoAway`](connection.md#drain-before-closing).

`s.Close(code, reason)` takes a UTF-8 reason of at most 1,024 bytes. Success immediately prevents new streams and datagram sends. A blocked close leaves the session open. Retry a blocked `Drain` or `Close` in `Handler.OnControlReady`. `Handler.OnClose` ends the wait. Clone its borrowed reason if you keep it.
