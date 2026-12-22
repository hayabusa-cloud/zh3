# Guard a response

For [`GET /ready`](../README.md#send-a-response-while-it-is-still-valid), send `200` and `ready` if the service accepts work, or `503` otherwise. Decide the status before calling `x.Headers`. Once zh3 accepts the final headers, you can still cancel a stale response, but you cannot replace its status.

## Wait for a local check

Skip this step if the handler already knows the answer. For an in-process check, create `ep, checker := sess.New()` at setup. Allow one outstanding check per pair. The checker uses `sess.Send[bool]` to send its verdict and notifies the `urex` owner on success.

1. In the initial `OnHeaders`, start the receive with `_, pending := takt.Step(kont.ExprPerform(sess.Recv[bool]{}))`. Keep the `*kont.Suspension[bool]` with this exchange.
2. Try `ready, next, err := sess.Advance(ep, pending)`. On `iox.ErrWouldBlock`, keep the same suspension and return. Retry on the owner when notified.
3. On success, `next` is nil and `ready` holds the verdict.

If you abandon a pending check, call `pending.Discard()` on the owner. This ends only the local wait. If the exchange is still open and you haven’t queued final headers, send `503` with `x.Headers` and call `x.Finish(nil)` when the callback reports success. Alternatively, cancel the exchange with `x.Cancel()`. Consume any late verdict before reusing the pair.

If the service can start draining during the check, use a `tempo.Residual` to track both events. Apply each event with `state = state.Step(event)`. Let `state.Observe()` return true only after a positive verdict and before draining starts. A positive verdict that arrives during drain still yields `503`.

## Guard the body

When the `200` headers succeed, call `x.SendWhen(body, current, done)` from the `x.Headers` callback. Define `current` as a pure `cove.Req[zh3.Exchange]` that reads `state.Observe()`. On a change, update the state on the owner and call `x.Recheck()` to run the check without another packet. Use `x.Send` if readiness cannot change.

- If `SendWhen` returns `iox.ErrWouldBlock`, [retry the full send](README.md) when the pending command succeeds.
- If it returns `nil`, zh3 owns retries. Keep `body` unchanged until `done` returns or, without a callback, until connection close.

For example, QUIC accepts the DATA header, then accepts `re` and returns `(2, iox.ErrWouldBlock)` to zh3. The original `SendWhen` already returned `nil`. Leave `ady` to zh3. The result counts only body bytes, even on error.

| Next event | Result | Caller action |
| --- | --- | --- |
| QUIC accepts `ady` | `done(x, 5, nil)` | Call `x.Finish(nil)` and check its return value. |
| `current` returns false | `done(x, 2, zh3.RequestCancelled)` | Record two bytes and stop. |
| The exchange deadline expires | `done(x, 2, context.DeadlineExceeded)` | Record two bytes and stop. |

[Check local progress](verification.md#guarded-writes) against the accepted prefix. On the client, collect the bytes in `OnData`. Report readiness only after status `200`, a successful `OnEnd` and the exact body `ready`.
