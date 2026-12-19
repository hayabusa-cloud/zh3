# Send an HTTP request or response

Put pseudo-fields first and use lowercase names. `Request` and `Headers` copy outgoing fields. Budget name and value bytes plus 32 bytes per field, up to 8 KiB per section or the peer’s lower `Settings.MaxFields`.

- **Client.** After `OnOpen` succeeds, call `x, err := c.Request(fields, done)`. On `iox.ErrWouldBlock`, [wait for a request slot](README.md#wait-for-a-request-slot). For a [GET without a body](../examples/loopback/main_linux.go), call `x.Finish(nil)` when `done` reports success.
- **Server.** In `OnHeaders(x, fields, trailer)`, route only when `trailer` is false. Respond with `x.Headers(fields, done)`. Keep successful [CONNECT](connect.md) streams open.

## Complete one direction

Check each return value. A refusal schedules no callback. Queue each subsequent command from the previous command’s callback after checking for success.

1. After final headers, use [`x.Send` or `x.SendWhen`](ready.md) for each body chunk. Match the declared `content-length` when sending a body.
2. For optional trailers, call `x.Headers` with permitted fields and no pseudo-fields.
3. Call `x.Finish` after the last command succeeds, even for an empty body.

Send results count locally accepted body bytes even on error. Headers and FIN report zero.

With `Config.Priorities` enabled, clients can call `x.SetPriority`. [Retry a blocked update](README.md) in `Config.OnControlReady`.

## Receive and cancel

Return the consumed prefix length from `OnData`. A short count pauses that stream. Call `x.Resume()` after the callback returns. A successful `OnEnd` completes only the receive direction.

`x.Cancel()` stops both directions. `x.SetDeadline(t)` limits this exchange. A pending command still reports its result.

[Check two concurrent responses](verification.md#http-exchanges). Pause one, let the other finish, then resume and verify the first body has no missing or repeated bytes.
