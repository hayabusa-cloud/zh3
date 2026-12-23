# Choose a CONNECT tunnel

Set `:method` to `CONNECT` in [`c.Request`](exchange.md). Keep the send direction open while waiting for the reply. A successful request callback confirms only local acceptance of the fields.

- **Ordinary CONNECT** carries stream bytes only. Start sending tunnel data after a `2xx` response. Include the port in `:authority`. Omit `:scheme`, `:path` and `:protocol`.
- **Extended CONNECT** requires `Config.ExtendedConnect` on both endpoints. Wait for `Settings.Connect` in the client’s `OnSettings`, then include `:authority`, `:scheme`, `:path` and `:protocol`. [WebTransport](webtransport.md) manages its own capsules.

## Handle a rejection

- **Client.** On a final non-`2xx` status in `OnHeaders`, call `x.Finish(nil)` if the request side is open. If the peer stopped the writer, `Finish` returns `zh3.ErrClosed` and you can still read the response. Read the body in `Config.OnData` even with `OnCapsule` installed. Check `Config.OnEnd` for completion.
- **Server.** If you reject with `x.Headers`, [finish the HTTP response](exchange.md#complete-one-direction) after the headers and any body. You can reply before the client finishes sending.

`OnEnd` completes only the receive direction. An open request still occupies a [request slot](README.md#shared-capacity).

## Tunnel UDP or IP

For `connect-udp` and `connect-ip`, omit `content-length` and `content-type` on the request and successful response. Accept with `200` in the server’s `OnHeaders` before waiting for tunnel data.

| Delivery | Send | Receive |
| --- | --- | --- |
| Reliable capsules | Pass encoded capsules to [`x.Send`](exchange.md#complete-one-direction). | `OnCapsule` borrows one payload fragment per call. Copy fragments you keep. `final` marks the end of a capsule, even an empty one. Without this handler, `OnData` receives encoded bytes. |
| Best-effort QUIC DATAGRAM | Enable `Config.Datagrams` on both peers. Given `n, ok := x.DatagramLimit()`, call `x.Datagram(p)` only if `ok && len(p) <= n`. [Reuse `p` on return](README.md), even on `iox.ErrWouldBlock`. | `Config.OnDatagram` borrows one complete message. |

List other [datagram-capable protocols](../README.md#protocol-support) in `Config.DatagramProtocols`. With `OnCapsule` installed, a DATAGRAM capsule on an unsupported protocol ends only that exchange with `zh3.DatagramError`.

[Check capsule delivery](verification.md#connect-tunnels) with `Config.Datagrams` off. A DATAGRAM capsule still reaches `OnCapsule` even though `DatagramLimit` reports `ok == false`.
