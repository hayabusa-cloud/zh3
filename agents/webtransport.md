# Use WebTransport

Configure a [`webtransport.Handler`](../webtransport/session.go) through `Config.WebTransport` on each peer. This enables Extended CONNECT and HTTP Datagrams for one draft 17 session per connection.

- In the client’s `OnSettings`, check `Connect`, `Datagram` and `WebTransport`. Send [CONNECT](../examples/loopback/main_linux.go) with `:scheme` set to `https` and `:protocol` to `webtransport-h3`.
- On the server, check the path and origin in `Allow`. If `Allow` is nil or returns false, zh3 sends `403` without calling the server’s `OnHeaders` or `OnEnd`. To accept, send `200` in `OnHeaders` without `content-type` or `content-length`. Leave CONNECT open.
- If `Handler.Protocol` is set, offer the quoted token in `wt-available-protocols` and select it in `wt-protocol`.

## Streams and datagrams

Use the session `s` passed to `OnSession`.

| Need | Action |
| --- | --- |
| Reliable bytes | Call `s.Open(false)` for a bidirectional stream or `s.Open(true)` for a send-only stream. Peer streams arrive in `OnStream`. Call `Finish` after the last successful `Send` result. |
| Stream capacity | On `iox.ErrWouldBlock`, retry `Open` in `OnStreamAvailable` with the same `uni`. Blocked opens of one type share a wake. |
| Best effort | `s.Datagram(p)` tries once. Reuse `p` on return, even on error. |
| Stop one direction | `Reset(code)` ends sending. `Stop(code)` ends receiving. The [send result and `OnEnd`](../session_lifetime_linux_test.go) keep their respective codes. |

`OnDatagram` receives one complete message from a QUIC DATAGRAM frame or a DATAGRAM capsule on CONNECT. Copy the bytes before returning if you need them later. zh3 discards capsules with payloads larger than 8 KiB.

`OnDrain` asks one session to wind down. [`OnGoAway`](connection.md#drain-before-closing) applies to the connection. Retry blocked `s.Drain()` or `s.Close(code, reason)` in `Handler.OnControlReady` unless `OnClose` ends the wait. A successful close immediately prevents new streams and datagrams.

```sh
GOWORK=off go test -count=1 -run '^Test(Session|Connect|OptionalProtocol|StreamWakeOrder|DirectionResultsAtClose|CloseAfterDrain)$' .
```
