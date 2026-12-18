# Choose a CONNECT tunnel

**Ordinary CONNECT** carries stream bytes only. Set `:method` to `CONNECT` and include the port in `:authority`. Omit `:scheme`, `:path` and `:protocol`.

**Extended CONNECT** requires `Config.ExtendedConnect` on both endpoints. Wait for `Settings.Connect` in the client’s `OnSettings`, then include `:scheme`, `:path` and `:protocol`. [WebTransport](webtransport.md) manages its own capsules.

## Tunnel UDP or IP

For `connect-udp` and `connect-ip`, omit `content-length` and `content-type` on the request and successful response. Accept with `200` in `OnHeaders` before waiting for tunnel data. Leave CONNECT open. HTTP rejection bodies use `OnData`.

| Delivery | Send | Receive |
| --- | --- | --- |
| Reliable capsules | Pass encoded capsules to `x.Send`, even with `Config.Datagrams` off. | `OnCapsule` receives fragments until `final`. Without it, `OnData` receives encoded bytes. |
| Best-effort QUIC DATAGRAM | Enable `Config.Datagrams`. Given `n, ok := x.DatagramLimit()`, call `x.Datagram(p)` only if `ok && len(p) <= n`. Reuse `p` on return. | `OnDatagram` borrows one message. |

List other [datagram-capable protocols](../README.md#protocol-support) in `Config.DatagramProtocols`. A DATAGRAM capsule parsed on an unsupported protocol ends only that exchange with `zh3.DatagramError`.

```sh
GOWORK=off go test -count=1 -run '^Test(ConnectRequestLength|Tunnel|DatagramCapsule|ProxyConnectWithoutCapsuleHandler|RefusedConnect)$' .
```
