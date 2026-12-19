# Handle backpressure

If `Send` returns `iox.ErrWouldBlock`, it schedules no callback. If `WaitRequest` returns it, the callback is registered.

| Blocked call | Next action |
| --- | --- |
| [`Binding.Accept` or `Dial`](connection.md) | Reuse the opening when capacity returns or close it. |
| [`Conn.Request`](exchange.md) | [Check for a request slot](#wait-for-a-request-slot) with `WaitRequest`. |
| [`Exchange.Headers`, `Send`, `SendWhen` or `Finish`](exchange.md#complete-one-direction) | Retry the whole refused command from the pending command’s successful result callback. |
| [`Stream.Send` or `Finish`](webtransport.md) | Retry from the pending send’s callback on success. |
| `Conn.GoAway` or `Exchange.SetPriority` | Retry in `Config.OnControlReady`. |
| `Session.Open(uni)` | Retry in `Handler.OnStreamAvailable` with the same `uni`. Blocked opens of one type share a wait. |
| `Session.Drain` or `Close` | Retry in `Handler.OnControlReady` unless `Handler.OnClose` ends the wait. |
| [`Exchange.Datagram`](connect.md) or `Session.Datagram` | Reuse the input immediately. There is no callback or automatic retry. |

Once [`Send` or `SendWhen`](ready.md) returns `nil`, zh3 retries the remaining bytes.

## Wait for a request slot

Call `w, err := c.WaitRequest(fn)` with a non-nil callback.

- `nil` means retry `Request` now. No callback will follow.
- `iox.ErrWouldBlock` registers `fn` once. Retry only if `fn` receives `nil`. Use `w.Withdraw()` to remove a pending callback.
- Any other error, including `zh3.ErrLimit` for a full wait list, leaves no registration.

Eligible waits run in registration order. A wake reserves no capacity. Register again if `Request` blocks on retry.

[Withdraw a wait](verification.md#backpressure) before releasing the slot. Verify that its callback never runs.
