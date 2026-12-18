# Measuring zh3

Run from the module root on Linux 6.18+ with Go 1.27+, UDP loopback and `io_uring` available. Record the revision, Go distribution, CPU model and affinity, kernel, memory lock limit and competing load. Use the same build flags, CPU placement and power settings across runs.

```sh
export GOWORK=off GOTOOLCHAIN=local
go version
uname -srmo
lscpu
taskset -pc "$$"
ulimit -l
go test -run='^$' -bench=. -benchmem -benchtime=200ms -count=10 -cpu=1 -timeout=120s ./...
```

## Hosted measurements

After CI passes on `main`, [Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml) reuses the Linux amd64 and arm64 binaries tested with [Atomix Go](https://github.com/hayabusa-cloud/go/releases). Each job checks ten samples per workload and reports mean time and allocations. Download `zh3-benchmarks-amd64` or `zh3-benchmarks-arm64` for individual samples, the source revision, compiler, module versions and runner details.

## Workloads

| Benchmark | Timed operation |
|---|---|
| `Exchange/single` | Send 1,024 response bytes on an established connection and poll until the client consumes them and the server receives its local result. |
| `Exchange/pair` | Send the same payload on two streams per iteration. Wait for both consumers and both local results. |
| `Exchange/paused` | Pause stream 0 until stream 4 consumes its payload, explicitly resume stream 0 and wait for both completions. |
| `WaitRequest/1` and `WaitRequest/256` | With all request streams occupied and one wait slot free, register and withdraw one wait. Setup, polling and callback delivery are outside the timed loop. |
| `Frame` | Decode a split frame header and advance through the body. |
| `Progress/direct` and `Progress/cursor` | Apply the same partial counts and project the body count with direct arithmetic or the framing cursor. |
| `PriorityFields` | Read urgency and incremental delivery from a value with a quoted extension. |
| `PriorityWindow` | Apply one early priority update and bind its stream in a window of 16 or 4,096 slots. The delayed case keeps stream 0 pending while later streams advance. |
| `Protocol` | Match the second WebTransport offer while parsing quoted parameters containing delimiters. |
| `ProtocolChoices` | Retain optional offers in a reusable buffer and check the server’s selection. |
| `StaticQPACK` | Encode and decode a request field section into fixed buffers and release the decoded views. |

The exchange benchmarks share one owner and one socket. They warm up eight iterations before measurement, excluding TLS setup, stream opening and first writer acquisition. The load is closed loop. Each iteration includes two clock readings. The reported p99.9 uses the last 8,192 iterations or the full run if shorter and is omitted below 1,000 observations. Increase `-benchtime` for more samples. The paired workloads measure a batch of two requests.

Compare the same benchmark across revisions and inspect all repetitions. Use the direct progress case only to isolate cursor costs. Record allocations separately from time and throughput. Network latency, loss recovery, independent clients and open-loop queueing require separate measurements.
