# Guard a response

For [`GET /ready`](../README.md#send-a-response-while-it-is-still-valid), call `x.SendWhen(body, current, done)` when the `x.Headers` result reports success. Use `x.Send` if readiness cannot change. Keep `current` pure. Update its inputs on the `urex` owner and call `x.Recheck()` to schedule another check.

- On `iox.ErrWouldBlock`, [retry the full send](exchange.md#complete-one-direction) when the pending command succeeds. A refusal schedules no callback.
- If the call returns nil, zh3 owns retries. Keep the body unchanged until `done` returns or, without a callback, until connection close.

Suppose QUIC accepts the DATA header and `re`. Only `ady` remains. The callback runs once and counts only body bytes.

| Next event | Result | Caller action |
| --- | --- | --- |
| QUIC accepts `ady` | `done(x, 5, nil)` | Call `x.Finish(nil)` and check its result. |
| `current` returns false | `done(x, 2, zh3.RequestCancelled)` | Record two bytes and stop. |

The client verifies delivery by checking for `ready` when `OnEnd` succeeds.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Lifetime|DataProgress|Progress)$' . ./internal/wire
```
