# Handle backpressure

For HTTP/3 responses and WebTransport streams, use the return value of `Send` to decide who retries.

- On `nil`, zh3 owns the write and resumes at the first unwritten byte. Keep the payload unchanged until the result callback returns or, without a callback, until the connection closes.
- On `iox.ErrWouldBlock`, zh3 retains nothing and schedules no callback. Retry the entire payload when the preceding command succeeds.

The same rules apply to `SendWhen`. For a [guarded response](ready.md), update the condition’s inputs on the urex event loop, then call `Recheck` if the write is pending.

| Call returning `iox.ErrWouldBlock` | Next action |
| --- | --- |
| [`sess.Advance` during a local check](ready.md#wait-for-a-local-check) | Save the receive, endpoint and exchange. Return without calling `x.Headers`. Retry the same receive on the urex event loop after the checker signals a successful send. |
| [`Binding.Accept` or `Dial`](connection.md#retry-a-blocked-opening) | No callback signals when capacity returns. Schedule a retry with the same opening on the urex event loop, or close it if you stop retrying. |
| [`Conn.Request`](exchange.md) | [Check for a request slot](#wait-for-a-request-slot) with `WaitRequest`. |
| [`Exchange.Headers`, `Send`, `SendWhen` or `Finish`](exchange.md#complete-one-direction) | Retry the full command when the previous callback reports success. |
| [`Stream.Send` or `Finish`](webtransport.md) | Retry when the previous send’s callback reports success. |
| `Conn.GoAway` or `Exchange.SetPriority` | Retry in `Config.OnControlReady`. |
| `Session.Open(uni)` | [Retry from `Handler.OnStreamAvailable`](#open-a-webtransport-stream) with the same `uni`. |
| `Session.Drain` or `Close` | Retry in `Handler.OnControlReady` unless `Handler.OnClose` ends the wait. |
| [`Exchange.Datagram`](connect.md) or `Session.Datagram` | Reuse the input immediately. There is no callback or automatic retry. |

## Open a WebTransport stream

To [send a sensor reading](../README.md#send-a-reading-on-a-stream), call `s.Open(true)` in `OnSession`. On `iox.ErrWouldBlock`, keep the reading and return. Retry in `OnStreamAvailable` when `uni` is true. For a bidirectional stream, retry `s.Open(false)` when `uni` is false.

Repeated blocked opens of the same type share one wait. Keep pending work per session and stream type. A notification reserves no stream. Clear queued opens for the session in `Handler.OnClose`.

Once the stream opens, call `Send` on that stream. Queue `Finish` from the last send’s callback after it reports success.

## Wait for a request slot

When `Conn.Request` returns `iox.ErrWouldBlock`, call `w, err := c.WaitRequest(fn)` with a non-nil callback. Check `err` before returning.

- `nil` means retry `Request` now. No callback will follow.
- `iox.ErrWouldBlock` registers `fn` once. Retry only if `fn` receives `nil`. Use `w.Withdraw()` to remove a pending callback.
- Any other error, including `zh3.ErrLimit` for a full wait list, leaves no registration.

Eligible waits run in registration order. A wake reserves no capacity. Register again if `Request` blocks on retry.

[Withdraw a wait](verification.md#backpressure) before releasing the slot. Verify that its callback never runs.
