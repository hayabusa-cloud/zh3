# Verify zh3 behavior

Run the focused check for the [operation you use](../AGENTS.md#caller-guides) from the zh3 module root. The [simulated write and byte counts](../AGENTS.md#verify) work without sockets. The checks below use UDP loopback and `io_uring`.

## Focused tests

### Loopback setup

The [loopback tests](../examples/loopback/main_linux_test.go) check command arguments, server timeout, a busy UDP port, certificate name mismatch and cleanup after setup fails. The client skips `103 Early Hints` and trailers, checks the final status and body, and reports resets on GET or a pending CONNECT. WebTransport checks cover missing settings, session refusal and datagram echo.

```sh
GOWORK=off go test -count=1 -timeout=120s ./examples/loopback
```

### Backpressure

Check [request and stream waits](README.md). Withdrawing a pending request suppresses its callback. A send-only stream can become eligible while bidirectional credit is exhausted.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(RequestWakeOrder|StreamWakeOrder|SharedWakeOrder|Lifetime|AbortDuringRequestWake|CancelDuringStreamWake)$' .
```

### Connection lifetime

[Retry a refused opening](connection.md#retry-a-blocked-opening) with the same preparation. After an opening fails in `OnOpen`, no `OnClose` follows. For an established connection, commands and waits settle before `OnClose`.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(Opening|PreparationLimits|OwnerWake|AbortOpening|DeadlineBeforePoll|GoAway|CancelAtAdmission|Shutdown)$' .
```

### HTTP exchanges

[Pause one response](exchange.md#receive-and-cancel). Its sibling finishes first and the resumed response delivers the complete body exactly once.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(RequestTargets|FieldSections|ResponseLength|Multiplex|LargeBody|PriorityOrder|DeadlineDuringHeaders)$' .
```

### Guarded writes

[`TestGuardedReady`](../lifetime_linux_test.go) retries a suspended Boolean receive and checks that a late positive verdict cannot undo a drain. For an approved response, it pauses a simulated write after `re` and checks completion and revocation. [`TestProgress`](../internal/wire/progress_test.go) checks every split.

On loopback, `TestSendWhenFirstWrite` changes permission after queuing the body. The client receives either `ready` or a stream reset with no body.

`TestRecheckWithoutCredit` withholds response credit so only `Recheck` can wake the blocked send. On revocation the sender reports two accepted body bytes exactly once. The peer sees a reset with a final size of zero.

`TestDataProgress` checks several buffer sizes and `TestLifetime` checks [refusal, revocation and expiry](ready.md#guard-the-body) during larger transfers.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|SendWhenFirstWrite|RecheckWithoutCredit|Lifetime|DataProgress|Progress)$' . ./internal/wire
```

### CONNECT tunnels

A supported [DATAGRAM capsule](connect.md#tunnel-udp-or-ip) reaches `OnCapsule` with QUIC datagrams disabled. In [`TestRefusedConnect`](../connect_linux_test.go), the client can [finish sending](connect.md#handle-a-rejection) in `OnHeaders` and still read the full `403` body. If it delays `Finish` until after `OnEnd`, the only request slot stays occupied in the meantime.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(ConnectRequestLength|Tunnel|DatagramCapsule|ProxyConnectWithoutCapsuleHandler|RefusedConnect|CancelDuringDatagram)$' .
```

### WebTransport

Check [session establishment and close](webtransport.md). A refused CONNECT never publishes a session. In `TestCloseAfterDrain`, the first `Close` blocks and the retry in `Handler.OnControlReady` succeeds.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(Session|Connect|CapsuleHandshake|OptionalProtocol|StoppedConnect|ConnectAfterFIN|SessionReservationAfterReset|SessionReservationAfterStop|DirectionResultsAtClose|CloseOnAcceptance|CloseAfterDrain)$' .
```

## Full suite

For changes to zh3 itself, run the full suite. For performance changes, follow the [benchmark guide](../benchmarks.md).

```sh
export GOWORK=off
go mod tidy -diff
go vet ./...
go test -count=1 -timeout=120s ./...
go test -race -count=1 -timeout=120s ./...
```
