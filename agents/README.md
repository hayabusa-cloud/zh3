# Handle backpressure

When `Exchange.Send`, `Exchange.SendWhen` or `Stream.Send` returns `nil`, zh3 owns retries for the unsent suffix. Keep the input unchanged through the result callback or, without one, until connection close.

If a [pending send’s condition](ready.md#guard-the-body) changes, call `x.Recheck()` on the owner. This schedules a check even if no more packets arrive.

A refused send retains nothing and schedules no callback. If another command must follow, give the preceding command a callback so you know when to proceed.

| Call returning `iox.ErrWouldBlock` | Next action on the urex owner |
| --- | --- |
| [`Binding.Accept` or `Dial`](connection.md#retry-a-blocked-opening) | Schedule a delayed retry with the same opening or close it. There is no wake. |
| [`Conn.Request`](exchange.md) | [Check for a request slot](#wait-for-a-request-slot) with `WaitRequest`. |
| [`Exchange.Headers`, `Send`, `SendWhen` or `Finish`](exchange.md#complete-one-direction) | Retry the full command after the preceding command succeeds. |
| [`Stream.Send` or `Finish`](webtransport.md#streams-and-datagrams) | Retry the full command after the preceding send succeeds. |
| `Conn.GoAway` or `Exchange.SetPriority` | Retry in `Config.OnControlReady`. |
| `Session.Open(uni)` | [Retry from `Handler.OnStreamAvailable`](#open-a-webtransport-stream) with the same `uni`. |
| [`Session.Drain` or `Close`](webtransport.md#drain-and-close) | Retry in `Handler.OnControlReady` unless `Handler.OnClose` ends the wait. |
| [`Exchange.Datagram`](connect.md) or `Session.Datagram` | Reuse the input immediately. Decide whether to try again. No callback follows. |
| [`sess.Advance` during a local check](ready.md#wait-for-a-local-check) | Save the suspension, endpoint and exchange. Retry the same receive after the checker signals a successful send. |

## Wait for a request slot

When `Request` returns `iox.ErrWouldBlock`, call `w, err := c.WaitRequest(fn)` with a non-nil callback.

- `nil` means retry `Request` now. No callback will follow.
- `iox.ErrWouldBlock` registers `fn` once. Retry only if `fn` receives `nil`. If the retry blocks, register again.
- Any other error, including `zh3.ErrLimit` for a full wait list, leaves no registration.

If you abandon the request, call `w.Withdraw()` before the callback starts. [Check withdrawal](verification.md#backpressure) both before capacity returns and during shutdown.

## Open a WebTransport stream

To [send a reading](../README.md#send-a-reading-on-a-stream), call `s.Open(true)` in `OnSession`. On `iox.ErrWouldBlock`, keep the reading and return. Retry when `OnStreamAvailable` reports `uni == true`. For `s.Open(false)`, wait for `uni == false`.

Repeated blocked opens of the same type share one wait. Keep queued work per session and type. Clear it in `Handler.OnClose`. Once a stream opens, send on that stream and queue `Finish` from the last successful send callback.

## Shared capacity

[`Options.Streams`](../binding_linux.go) limits HTTP requests and locally opened WebTransport streams separately. CONNECT counts as a request. Both stream types share the WebTransport limit. Client requests and bidirectional WebTransport streams also compete for the peer’s bidirectional QUIC credit.

A wake reserves no stream. Eligible waits run in registration order. In [`TestSharedWakeOrder`](../wake_linux_test.go), `Streams: 2` lets CONNECT and GET use both bidirectional credits. Finishing a send-only stream wakes the send-only waiter first. Canceling GET then wakes the bidirectional stream waiter before the later request waiter.
