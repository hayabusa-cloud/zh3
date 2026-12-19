# Verify changes to zh3

Run from the zh3 module root with the [loopback prerequisites](../AGENTS.md#verify). For performance changes, follow the [benchmark guide](../benchmarks.md).

## Full suite

```sh
export GOWORK=off
go mod tidy -diff
go vet ./...
go test -count=1 -timeout=120s ./...
go test -race -count=1 -timeout=120s ./...
```

## Focused tests

Choose the command for the [caller contract](../AGENTS.md#caller-guides) you changed.

### Backpressure

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(RequestWakeOrder|StreamWakeOrder|SharedWakeOrder|AbortDuringRequestWake|CancelDuringStreamWake)$' .
```

### Connection lifetime

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(Opening|PreparationLimits|AbortOpening|DeadlineBeforePoll|GoAway|Shutdown)$' .
```

### HTTP exchanges

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(RequestTargets|FieldSections|ResponseLength|Multiplex|LargeBody|PriorityOrder|DeadlineDuringHeaders)$' .
```

### Guarded writes

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|Lifetime|DataProgress|Progress)$' . ./internal/wire
```

### CONNECT tunnels

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(ConnectRequestLength|Tunnel|DatagramCapsule|ProxyConnectWithoutCapsuleHandler|RefusedConnect|CancelDuringDatagram)$' .
```

### WebTransport

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(Session|Connect|CapsuleHandshake|OptionalProtocol|ConnectAfterFIN|SessionReservationAfterReset|DirectionResultsAtClose|CloseAfterDrain)$' .
```
