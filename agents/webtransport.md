# Use WebTransport

Set `Config.WebTransport` on both endpoints. `Prepare` copies the [`webtransport.Handler`](../webtransport/session.go) and enables Extended CONNECT and HTTP Datagrams for one draft 17 session per connection.

## Establish a session

- **Client.** In `OnSettings`, check `Connect`, `Datagram` and `WebTransport`. Send [Extended CONNECT](connect.md) with `:scheme` set to `https` and `:protocol` to `webtransport-h3`. See the [loopback request](../examples/loopback/main_linux.go).
- **Server.** Check the path and origin in `Allow`. If `Allow` is nil or returns false, zh3 sends `403` without calling the server’s `OnHeaders` or `OnEnd`. Accept with `200` in `OnHeaders`. Rejecting there still produces `OnEnd`.

Omit `content-type` and `content-length` on the request and successful response. If `Handler.Protocol` is set, offer its quoted token in `wt-available-protocols` and select it in `wt-protocol`.

Leave CONNECT open. Use the session `s` passed to `OnSession`. A [reset during the reply](../association_linux_test.go) can prevent establishment even after `x.Headers` returns `nil`. HTTP rejection bodies go to `Config.OnData`.

## Streams and datagrams

- `s.Open(false)` opens a bidirectional stream. `s.Open(true)` opens a send-only stream. [Retry a blocked open](README.md) in `OnStreamAvailable`. Peer streams arrive in `OnStream`.
- Call `Stream.Finish` after the last successful `Send` result. After a short `Handler.OnData` count, call `Stream.Resume` when ready.
- `Reset` stops sending. `Stop` stops receiving. `OnStop` reports the peer’s request to stop sending.
- `Handler.OnDatagram` receives complete messages from QUIC DATAGRAM frames and DATAGRAM capsules. Capsule payloads over 8 KiB are discarded. Echo borrowed bytes with `s.Datagram(p)` during the callback. It copies on success.

[Check both directions](verification.md#webtransport) with a send pending. If `Reset(31)` and `Stop(32)` both succeed, the send reports `webtransport.ResetError(31)` and `Handler.OnEnd` reports `webtransport.ResetError(32)` even if the connection closes first.

## Drain and close

`s.Drain()` asks the peer to wind down this session. Handle `OnDrain` separately from connection-wide [`OnGoAway`](connection.md#drain-before-closing).

`s.Close(code, reason)` takes a UTF-8 reason of at most 1,024 bytes. Success immediately prevents new streams and datagram sends. A [blocked close](README.md) leaves the session open. Copy the borrowed reason from `Handler.OnClose` if you keep it.
