# Guard a response

For [`GET /ready`](../README.md#send-a-response-while-it-is-still-valid), choose `200` if the service accepts work or `503` otherwise. Once `x.Headers` accepts the final status, a change in readiness can stop the body but cannot replace the status.

## Wait for a local check

Skip this step if the handler already knows the answer. For an [asynchronous check](../README.md#check-readiness-asynchronously), create `ep, checker := sess.New()` at setup. Give each endpoint one owner and allow one outstanding check per pair.

1. In the initial `OnHeaders`, start the receive with `_, pending := takt.Step(kont.ExprPerform(sess.Recv[bool]{}))`.
2. Try `ready, next, err := sess.Advance(ep, pending)`. On `iox.ErrWouldBlock`, `next` is the same `*kont.Suspension[bool]`. Save it with `ep` and `x`, then return without sending headers.
3. After `sess.Send[bool]` succeeds on `checker`, notify the urex owner to retry the same receive. Success consumes the suspension, leaves `next == nil` and supplies the verdict in `ready`.

A successful server `OnEnd` can arrive while you wait. It completes the request body and leaves the response open.

To abandon the check, discard the live suspension once with `pending.Discard()` on the owner. If the exchange is open and final headers are still undecided, send `503` and queue `x.Finish(nil)` on header success, or call `x.Cancel()`. Consume any late verdict before reusing the pair.

## Guard the body

If the service can start draining during the check, track the verdict and drain event in a `tempo.Residual`. Apply each event with `state = state.Step(event)`. Let `state.Observe()` return true only after a positive verdict and before draining starts. A late positive verdict during drain still yields `503`.

In the successful `x.Headers` callback, call `x.Finish(nil)` for `503` or `x.SendWhen(body, current, done)` for `200`. Use a pure `cove.Req[zh3.Exchange]` for `current` that reads `state.Observe()`. When the state changes, update it on the owner and call `x.Recheck()` to schedule another check without waiting for a packet. Use `x.Send` when readiness cannot change.

- If `SendWhen` returns `iox.ErrWouldBlock`, [retry the entire body](README.md) after the preceding command succeeds.
- If it returns `nil`, leave retries to zh3. Keep `body` unchanged until `done` returns or, without a callback, until connection close.

Suppose `SendWhen` returned `nil`. QUIC accepts the two-byte DATA header, then returns `(2, iox.ErrWouldBlock)` to zh3 for `ready`. Of the four accepted bytes, only `re` counts toward the body. Leave `ady` to zh3.

| Next event | Result | Caller action |
| --- | --- | --- |
| QUIC accepts `ady` | `done(x, 5, nil)` | Call `x.Finish(nil)` and check its return value. |
| `current` returns false | `done(x, 2, zh3.RequestCancelled)` | Record two bytes and stop. |
| The exchange deadline expires | `done(x, 2, context.DeadlineExceeded)` | Record two bytes and stop. |

[Check local progress](verification.md#guarded-writes) against the accepted prefix. On the client, collect the bytes in `OnData`. Report readiness only after status `200`, a successful `OnEnd` and the exact body `ready`.
