# Choose a CONNECT tunnel

Set `:method` to `CONNECT`. The remaining pseudo-fields depend on the tunnel.

- **Ordinary CONNECT** carries stream bytes only. Include the port in `:authority`. Omit `:scheme`, `:path` and `:protocol`.
- **Extended CONNECT** requires `Config.ExtendedConnect` on both endpoints. Wait for `Settings.Connect` in the client’s `OnSettings`, then include `:authority`, `:scheme`, `:path` and `:protocol`. [WebTransport](webtransport.md) manages its own capsules.

## Tunnel UDP or IP

For `connect-udp` and `connect-ip`, omit `content-length` and `content-type` on the request and successful response. Accept with `200` in `OnHeaders` before waiting for tunnel data. Leave CONNECT open. HTTP rejection bodies go to `OnData`.

| Delivery | Send | Receive |
| --- | --- | --- |
| Reliable capsules | Pass encoded capsules to [`x.Send`](exchange.md#complete-one-direction). | `OnCapsule` borrows one fragment per call. `final` marks the last fragment. Without this handler, `OnData` receives encoded bytes. |
| Best-effort QUIC DATAGRAM | Enable `Config.Datagrams` on both peers. Given `n, ok := x.DatagramLimit()`, call `x.Datagram(p)` only if `ok && len(p) <= n`. Reuse `p` on return. | `Config.OnDatagram` borrows one complete message. |

List other [datagram-capable protocols](../README.md#protocol-support) in `Config.DatagramProtocols`. Parsing a DATAGRAM capsule on an unsupported protocol ends only that exchange with `zh3.DatagramError`.

[Check capsule delivery](verification.md#connect-tunnels) with `Config.Datagrams` off. A DATAGRAM capsule still reaches `OnCapsule` even though `DatagramLimit` reports `ok == false`.
