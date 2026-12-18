# Send a guarded response

After the headers for [`GET /ready`](../README.md#send-a-response-while-it-is-still-valid) succeed, use `x.SendWhen(body, current, done)` if readiness can change during the write. Otherwise use `x.Send`. Keep `current` pure. Update its inputs and call `x.Recheck()` on the `urex` owner.

- If submission fails, no callback follows. On `iox.ErrWouldBlock`, [retry the full send](../README.md#retry-a-blocked-operation) when the preceding command succeeds.
- If submission returns nil, zh3 owns retries. Keep the body unchanged until `done` returns or, without a callback, until connection close.
- If `done` reports success, queue FIN with `x.Finish(nil)` and check the result. On error, record the accepted byte count and stop.

If QUIC accepts the DATA header and `re`, only `ady` remains. If the next check fails, `done(x, 2, zh3.RequestCancelled)` runs once. Verify delivery separately by checking for `ready` after the client’s `OnEnd` succeeds.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Lifetime|DataProgress)$' .
```
