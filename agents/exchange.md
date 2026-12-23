# Send an HTTP request or response

Put pseudo-fields first and use lowercase names. `Request` and `Headers` copy outgoing fields. Budget name and value bytes plus 32 bytes per field, up to 8 KiB per section or the peer’s lower `Settings.MaxFields`.

- **Client.** After `OnOpen` succeeds, call `x, err := c.Request(fields, done)`. On `iox.ErrWouldBlock`, [wait for a request slot](README.md#wait-for-a-request-slot). For a [GET without a body](../examples/loopback/main_linux.go), queue `x.Finish(nil)` when `done` reports success.
- **Server.** In `OnHeaders(x, fields, trailer)`, route only when `trailer` is false. Respond with `x.Headers(fields, done)`. To defer the response, keep `x` and clone any field strings you need after returning.

## Complete one direction

Check both the immediate return and the later result. A refusal schedules no callback. Submit the next command from the previous command’s successful callback. For a successful [CONNECT](connect.md), leave the tunnel open.

1. After the initial request or final response headers, use [`x.Send` or `x.SendWhen`](ready.md#guard-the-body) for each body chunk. Match the declared `content-length` when sending a body.
2. For optional trailers, call `x.Headers` with permitted fields and no pseudo-fields.
3. Call `x.Finish` after the last command succeeds, even for an empty body.

A send result counts locally accepted body bytes, excluding framing, even on error. Headers and FIN report zero. If `Finish` returns `iox.ErrWouldBlock` during a send, [retry only `Finish`](README.md) when that send succeeds.

With `Config.Priorities` enabled, clients can call `x.SetPriority`. Retry a blocked update in `Config.OnControlReady`.

## Receive and cancel

In the client’s `OnHeaders`, skip informational responses and trailers when recording the final `:status`.

Return the consumed prefix length from `OnData`. A short count pauses only that stream. Call `x.Resume()` on the owner once the callback has returned and you can consume more. [Check two concurrent responses](verification.md#http-exchanges) by pausing one, letting the other finish and verifying the resumed body byte for byte.

`OnEnd(x, nil)` completes the receive direction. A server can still send its reply. A client can now check the final status and complete body. On a receive error, treat even a `200` response as incomplete.

`x.Cancel()` stops both directions. Use `x.SetDeadline(t)` to limit this exchange independently of the connection. An admitted command still reports its result.
