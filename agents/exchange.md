# Send an HTTP request or response

After `OnOpen` succeeds, the client can call `c.Request(fields, done)`. Put pseudo-fields first and use lowercase field names. For a [GET without a body](../examples/loopback/main_linux.go), call `x.Finish(nil)` when `done` reports success. Check its return value.

## Retry a refused request

If `Request` returns `iox.ErrWouldBlock`, it retains nothing. Call `w, err := c.WaitRequest(fn)`.

| `err` | Next action |
| --- | --- |
| `nil` | Retry immediately. No callback will follow. |
| `iox.ErrWouldBlock` | Wait for `fn`. Retry only if it receives nil. Use `w.Withdraw()` to cancel the wait. |
| Other error | Handle it now. No callback will follow. |

A wake reserves no capacity. Register again if the retry blocks.

## Complete one direction

In the server’s initial `OnHeaders`, call `x.Headers(fields, done)`. When `done` reports success, [send the body](ready.md) and call `x.Finish` from the last successful send callback. For an empty response, finish directly from `done`.

A nil return admits a command. Its callback reports local progress. If a send returns `iox.ErrWouldBlock`, retry it when the pending command succeeds.

Return the consumed byte count from `OnData`. After a short count, call `x.Resume()` when ready. A successful `OnEnd` completes only the receive direction.

Use `x.Cancel()` or `x.SetDeadline` to stop one exchange. A pending send still reports its accepted byte count.

With `Config.Priorities` enabled, clients can call `x.SetPriority`. [Retry a blocked update](../README.md#retry-a-blocked-operation) in `Config.OnControlReady`.

```sh
GOWORK=off go test -count=1 -run '^Test(RequestWakeOrder|SharedWakeOrder|Multiplex|LargeBody|PriorityOrder|DeadlineDuringHeaders)$' .
```
