# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

纯 Go 实现的 HTTP/3 和 WebTransport，基于 Linux 的 `io_uring`。

## 概述

`zh3` 是一个用 Go 编写的 HTTP/3 和 WebTransport 库。同一条 QUIC 连接可并发处理多个 HTTP 请求，并承载一个 WebTransport 会话。

在 Linux 上，同一个 [urex](https://pkg.go.dev/code.hybscloud.com/urex) 事件循环运行处理函数，驱动 [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) 传输层，并通过 `io_uring` 收发 UDP 数据报。如果 QUIC 只接受了部分响应正文，`zh3` 会记录已接受的字节数，从第一个未发送的字节继续写入。

例如，监控服务在检查能否接受新任务时，可以继续通过 WebTransport 发送温度读数。`GET /ready` 的处理函数发起检查后就把控制权交还给事件循环。检查结果到达后，服务在同一个事件循环中提交 HTTP/3 响应。

## 安装

需要 Go 1.27 或更高版本，以及启用了 `io_uring` 的 Linux 6.18 或更高版本。arm64 的默认构建要求处理器支持 FEAT_LSE2。启用 Go 的 FIPS 140 模式时，[`Binding.Prepare`](agents/connection.md) 会返回错误。

要在 Go 模块中引入 `zh3`，请运行 `go get code.hybscloud.com/zh3`。要试用示例，请克隆 [`zh3` 仓库](https://github.com/hayabusa-cloud/zh3)，然后在仓库根目录下运行以下命令。

## 在本地测试服务器

[回环示例](examples/loopback/main_linux.go)会生成临时 TLS 证书，并在同一个 UDP 套接字上启动服务器和测试客户端。程序会检查 `GET /ready` 的响应，并尝试在 `/session` 上建立 WebTransport 会话。

```sh
GOWORK=off go run ./examples/loopback
```

接收 GET 响应和建立会话的先后顺序不固定。两项操作都成功后，程序输出以下内容并退出。

```text
GET /ready 200 ready
WebTransport session established
```

`OnOpen` 报告连接成功后，客户端即可发送 GET 请求。要建立 WebTransport 会话，客户端还需等到 `OnSettings` 确认服务器支持 `Connect`、`Datagram` 和 `WebTransport`，再发送扩展 CONNECT 请求。

## 启动 WebTransport 服务器

指定证书和私钥后，同一个程序就能单独作为服务器运行。做本地测试时，可用 OpenSSL 3 在临时目录中为 `loopback.test` 创建有效期为一天的证书。最后一条命令会输出证书路径。

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

如果已有 `loopback.test` 的 ECDSA 或 Ed25519 证书，只需运行 `demo=$(mktemp -d)` 创建示例目录，并在两条启动命令中将 `-cert` 和 `-key` 的值换成自己的文件路径。

在同一个终端会话中启动服务器。

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

服务器打印 UDP 地址后等待一个连接。连接关闭或运行满一分钟后，服务器退出。

```text
Listening on 127.0.0.1:4433
```

要测试回送功能，请使用支持 WebTransport 草案第 17 版并信任测试证书的客户端。以 `loopback.test` 作为 TLS 服务器名连接到 `127.0.0.1:4433`，携带 `Origin: https://loopback.test` 在 `/session` 上建立会话，然后发送内容为 `ping` 的数据报。服务器会尝试回送一次。

## 将 zh3 挂载到 urex

要在自己的应用中提供这两条路由，请在同一个 `zh3.Config` 中配置处理函数。下面的 `serve(ctx, cfg)` 通过 `zh3.Binding` 将 HTTP/3 和 QUIC 接入 urex 事件循环。

1. 用 `zh3.NewBinding` 创建绑定。在调用 `urex.NewRuntime` 之前，先用 `urex.Apply` 挂载 `b.Middleware()`。
2. 用 `sock.ListenUDP4` 绑定 UDP 套接字。`b.BindFD` 成功后，运行时接管套接字，并在退出时将其关闭。
3. 用 `b.Prepare(cfg)` 为一次握手分配资源。`b.Accept(opening)` 成功后，`zh3` 接管这些资源，调用立即返回，无需等待客户端连接。
4. 调用 `rt.Run(ctx)`，在当前 goroutine 中启动事件循环。

<details>
<summary>查看完整的 Go 服务器代码</summary>

将程序保存到 `$demo` 目录下，文件名为 `main.go`。示例使用较小的环形队列和 256 KiB 的注册缓冲区，以减少锁定的内存。

```go
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"slices"
	"time"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zh3"
	"code.hybscloud.com/zh3/webtransport"
)

func serve(ctx context.Context, cfg zh3.Config) (err error) {
	b, err := zh3.NewBinding(zh3.Options{Connections: 1})
	if err != nil {
		return err
	}

	handler := urex.Apply(urex.NoopHandler{}, b.Middleware())
	opts := urex.DefaultRuntimeOptions()
	opts.Options = append(opts.Options, func(o *uring.Options) {
		o.Entries = uring.EntriesPico
		o.LockedBufferMem = 1 << 18
	})
	rt, err := urex.NewRuntime(handler, opts)
	if err != nil {
		return err
	}
	defer func() {
		if shutdownErr := rt.Shutdown(); shutdownErr != nil {
			err = errors.Join(err, shutdownErr)
		}
	}()

	socket, err := sock.ListenUDP4(&sock.UDPAddr{IP: sock.IPv4LoopBack, Port: 4433})
	if err != nil {
		return err
	}
	if err := b.BindFD(socket.FD().Raw()); err != nil {
		_ = socket.Close()
		return err
	}

	opening, err := b.Prepare(cfg)
	if err != nil {
		return err
	}
	if _, err := b.Accept(opening); err != nil {
		_ = opening.Close()
		return err
	}

	fmt.Println("Listening on", b.LocalAddr())
	return rt.Run(ctx)
}

func main() {
	certFile := flag.String("cert", "cert.pem", "TLS certificate")
	keyFile := flag.String("key", "key.pem", "TLS private key")
	flag.Parse()

	cert, err := tls.LoadX509KeyPair(*certFile, *keyFile)
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var openErr error
	cfg := zh3.Config{
		Server: true,
		TLS:    &tls.Config{Certificates: []tls.Certificate{cert}},
		OnOpen: func(_ *zh3.Conn, err error) {
			if err != nil {
				openErr = err
				cancel()
			}
		},
		OnClose:   func(*zh3.Conn, error) { cancel() },
		OnHeaders: handleHeaders,
		WebTransport: &webtransport.Handler{
			Allow: func(path, origin string) bool {
				return path == "/session" && origin == "https://loopback.test"
			},
			OnDatagram: func(s webtransport.Session, p []byte) {
				_ = s.Datagram(p)
			},
		},
	}

	err = serve(ctx, cfg)
	switch err {
	case context.Canceled:
		err = openErr
	case context.DeadlineExceeded:
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}

func handleHeaders(x zh3.Exchange, fields []zh3.Field, trailer bool) {
	if trailer {
		return
	}
	status, done := "404", finish
	switch {
	case slices.Contains(fields, zh3.Field{Name: ":protocol", Value: "webtransport-h3"}):
		status, done = "200", nil
	case slices.Contains(fields, zh3.Field{Name: ":method", Value: "GET"}) &&
		slices.Contains(fields, zh3.Field{Name: ":path", Value: "/ready"}):
		status, done = "200", sendReady
	}
	if err := x.Headers([]zh3.Field{{Name: ":status", Value: status}}, done); err != nil {
		x.Cancel()
	}
}

var ready = []byte("ready")

func sendReady(x zh3.Exchange, _ int, err error) {
	if err != nil || x.Send(ready, finish) != nil {
		x.Cancel()
	}
}

func finish(x zh3.Exchange, _ int, err error) {
	if err != nil || x.Finish(nil) != nil {
		x.Cancel()
	}
}
```

第一个服务器退出后，在同一终端中从仓库根目录运行刚保存的程序。

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

握手失败时，服务器在 `OnOpen` 中取消上下文。连接建立后，则在连接关闭时由 `OnClose` 取消上下文。事件循环退出时，`rt.Run(ctx)` 会关闭运行时。通过 `defer` 调用 `rt.Shutdown()` 也能处理初始化失败的情况。如果关闭时返回 `urex.ErrDrainTimeout`，请[在同一个 goroutine 上重试](agents/connection.md#drain-before-closing)。

每个请求都有独立的 `zh3.Exchange`。处理 `GET /ready` 时，`handleHeaders` 将 `sendReady` 作为回调传给 `x.Headers`。响应头写入成功后，`sendReady` 调用 `x.Send`，传入正文和下一个回调 `finish`。QUIC 接受全部正文后，`finish` 将 FIN 加入队列，标记响应结束。

## WebTransport 会话

对于 `/session`，服务器会在整个会话期间保持 CONNECT 流打开。[WebTransport 处理器](webtransport/session.go)在 `Allow` 中检查路径和 `Origin`。检查通过后，`OnHeaders` 返回不含 `Content-Type` 和 `Content-Length` 的 `200` 响应，接受 CONNECT 请求。其他进入 `handleHeaders` 的请求会收到 `404`。

若未设置 `Allow` 或它返回 `false`，`zh3` 会直接返回 `403`，不会调用服务器的 `OnHeaders` 或 `OnEnd`。若服务器在 `OnHeaders` 中拒绝 CONNECT，仍会收到 `OnEnd` 回调。两种情况下，服务器都会丢弃提前收到的会话数据，客户端仍可通过 `OnData` 读取 HTTP 响应正文。

CONNECT 成功后，`OnSession` 会收到一个可立即使用的会话，即使此时 `GET /ready` 尚未完成。

如果下一次采样可以替代丢失的读数，就适合用数据报传送实时读数。`s.Datagram` 只尝试发送一次，成功时会复制数据，因此 `OnDatagram` 可以直接回送借用的字节切片。

### 通过流发送测量值

要完整传送第一个读数，可以打开一条[单向发送流](agents/webtransport.md#streams-and-datagrams)，用 FIN 标记读数的结束。此时仍可继续回送数据报。

将下面的代码放在 `main` 中的 `err = serve(ctx, cfg)` 之前。这样，`b.Prepare` 复制处理器时，两个回调都已经设置好了。

```go
reading := []byte("temp_c=21.5\n")
sendReading := func(s webtransport.Session) {
	stream, err := s.Open(true)
	if err != nil {
		return
	}

	done := func(st webtransport.Stream, _ int, err error) {
		if err != nil || st.Finish(nil) != nil {
			_ = st.Reset(1)
		}
	}
	if err := stream.Send(reading, done); err != nil {
		_ = stream.Reset(1)
	}
}
cfg.WebTransport.OnSession = sendReading
cfg.WebTransport.OnStreamAvailable = func(s webtransport.Session, uni bool) {
	if uni {
		sendReading(s)
	}
}
```

如果 `s.Open(true)` 返回 `iox.ErrWouldBlock`，`sendReading` 就将控制权交还给事件循环。`OnStreamAvailable` 在 `uni` 为真时再次调用它。若打开流时发生其他错误，则跳过本次读数。若要在同一条流上接收回复，请用 `s.Open(false)` 打开双向流。

如果 `stream.Send` 返回 `nil`，请保持 `reading` 的内容不变，直到 `done` 返回。发送成功后，`done` 调用 `Finish` 将该流的 FIN 加入队列，会话仍保持打开。若发送或结束流失败，示例会调用 `Reset(1)`。

对端通过 `OnStream` 获取新流，在 `webtransport.Handler.OnData` 中收集这条流的字节。一次发送的数据可能分多次交付。`OnEnd` 报告成功时，拼接出的完整读数应为 `temp_c=21.5\n`。

### 关闭流或会话

在双向流上，`Reset` 结束发送，`Stop` 停止交付接收的数据。例如，若 `Reset(31)` 和 `Stop(32)` 均成功，尚未完成的发送会触发一次回调，报告已接受的字节数和 `webtransport.ResetError(31)`。`OnEnd` 则报告 `webtransport.ResetError(32)`。即使连接在回调执行前关闭，这两个结果也不会改变。

`Reset` 成功后，再次发送或调用 `Reset` 都会返回 `zh3.ErrClosed`。`Session.Close` 一旦成功，便无法再通过该会话打开流或发送数据报。对应的 CONNECT 交换也不再接受新的数据报发送请求。

## 异步检查服务是否就绪

目前，`handleHeaders` 收到 `GET /ready` 后会立即响应。如果需要[先检查能否接受新任务](agents/ready.md)，可以让处理函数在检查期间先返回，以便事件循环继续发送读数。

对于进程内的检查，用 `ep, checker := sess.New()` 创建[一对端点](https://pkg.go.dev/code.hybscloud.com/sess)。检查方通过 `checker` 发送结果，处理函数通过 `ep` 接收。每对端点同一时间只处理一次检查。

在 `OnHeaders` 处理 `GET /ready` 的分支中，[准备接收操作](https://pkg.go.dev/code.hybscloud.com/takt)并尝试读取一次。如果结果尚未到达，`pending` 会记录[从哪里继续执行](https://pkg.go.dev/code.hybscloud.com/kont)。

```go
receive := kont.ExprPerform(sess.Recv[bool]{})
_, pending := takt.Step(receive)
available, next, err := sess.Advance(ep, pending)
```

- 如果 `err` 为 [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock)，`next` 就是原来的 `pending`。将它与 `x` 和 `ep` 一起保存，直接返回，暂不调用 `x.Headers`。在 urex 事件循环中重试 `sess.Advance(ep, pending)`。`checker` 上的 `sess.Send[bool]` 成功后就可以读取结果，但仍需[单独安排重试](agents/ready.md#wait-for-a-local-check)。
- 如果 `err` 为 `nil`，接收已完成。`available` 保存检查结果，`next` 为 `nil`。

客户端可能在检查完成前就发完了请求。在服务器端，`OnEnd(x, nil)` 表示请求已接收完毕。此时仍可发送响应。

若要放弃检查，请在事件循环中调用 `pending.Discard()`。这只会结束本地等待。如果 HTTP 交换仍在进行，且最终响应头尚未入队，请调用 `x.Headers` 发送 `503` 并将 `finish` 作为回调传入，或调用 `x.Cancel()` 取消这次交换。复用这对端点前，请先读走迟到的检查结果。

容量检查通过时，服务可能刚好停止接受新任务。为每个请求保存[就绪状态](https://pkg.go.dev/code.hybscloud.com/tempo)，避免迟到的检查结果让服务再次显示为就绪。

## 仅在检查结果有效时发送响应

开始检查前，先创建 `r := &reply{x: x}`。在 urex 事件循环中，成功接收结果后调用 `r.checked(available)`。服务停止接受新任务时，即使检查尚未完成，也要调用 `r.invalidate()`。

每个请求的初始状态都是 `checking`。检查通过后，服务器可以发送 `200`。如果检查未通过或服务停止接受新任务，该请求的状态就保持为 `unavailable`。如果尚未提交响应头，服务器会返回 `503`，不发送正文。一旦 `zh3` 接受了 `200`，状态码就无法更改，此时仍可通过 `SendWhen` 停止发送剩余的正文。

```go
type readiness uint8

const (
	checking readiness = iota
	accepting
	unavailable
)

func (s readiness) Step(available bool) readiness {
	if s == unavailable || !available {
		return unavailable
	}
	return accepting
}

func (s readiness) Observe() bool { return s == accepting }

type reply struct {
	x        zh3.Exchange
	state    readiness
	accepted int
	err      error
}

func (r *reply) checked(available bool) {
	r.state = r.state.Step(available)
	status, done := "503", finish
	if r.state.Observe() {
		status, done = "200", r.sendReady
	}
	if err := r.x.Headers([]zh3.Field{{Name: ":status", Value: status}}, done); err != nil {
		r.x.Cancel()
	}
}

func (r *reply) invalidate() {
	r.state = r.state.Step(false)
	r.x.Recheck()
}

func (r *reply) sendReady(x zh3.Exchange, _ int, err error) {
	current := func(zh3.Exchange) bool { return r.state.Observe() }
	if err != nil || x.SendWhen(ready, current, r.done) != nil {
		x.Cancel()
	}
}

func (r *reply) done(x zh3.Exchange, n int, err error) {
	r.accepted, r.err = n, err
	if err != nil || x.Finish(nil) != nil {
		x.Cancel()
	}
}
```

成功写入 `200` 响应头后，`r.sendReady` 会提交正文。如果 `SendWhen` 拒绝发送，示例会取消这次请求和响应。返回 `nil` 表示正文已排队。请保持 `ready` 的内容不变，直到 `r.done` 返回。若未指定回调，则需保持到连接关闭。

`zh3` 会在首次写入和每次重试前检查[条件](https://pkg.go.dev/code.hybscloud.com/cove) `current`。如果首次检查未通过，`zh3` 会取消这次请求和响应，并调用 `r.done(x, 0, zh3.RequestCancelled)`。`r.invalidate()` 会调用 `Recheck`，让待处理的写入无需等待新的数据包就能重新检查条件。

例如，假设 QUIC 先接受了两字节的 DATA 帧头，再接受 `re`，随后向 `zh3` 返回 `(2, iox.ErrWouldBlock)`。此时只剩下 `ady`。结果回调只执行一次，报告的字节数仅包含正文。

| 后续事件 | 结果回调 | 服务器操作 |
| --- | --- | --- |
| QUIC 接受 `ady`。 | `r.done(x, 5, nil)` | 记录 5，将 FIN 加入队列。 |
| 下次尝试时检查结果已失效。 | `r.done(x, 2, zh3.RequestCancelled)` | 记录 2，停止发送。 |
| `x.SetDeadline` 设置的截止时间先到。 | `r.done(x, 2, context.DeadlineExceeded)` | 记录 2，停止发送。 |

这个字节数反映的是本地发送进度。回环示例中的客户端在 `OnHeaders` 中检查状态码，在 `OnData` 中收集正文。只有 `OnEnd` 报告成功且完整正文为 `ready` 时，才能确认服务就绪。若收到 `200` 和 `re` 后流被重置，则不能得出这一结论。

[条件发送测试](lifetime_linux_test.go)验证服务停止接受新任务后，迟到的检查结果无法使请求恢复就绪状态。它还模拟在接受 `re` 后暂停写入，分别验证继续发送和取消发送两种情况。[进度测试](internal/wire/progress_test.go)在每个可能的分割点核对帧和正文的字节数。以下两项测试都无需打开套接字。

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

## 重试受阻的操作

根据 `SendWhen` 的返回值，即可判断由谁负责重试。

- 返回 `nil` 时，由 `zh3` 负责重试。在上例中，QUIC 已接受 `re`，如果条件仍然成立，`zh3` 只需发送剩余的 `ady`。
- 返回 `iox.ErrWouldBlock` 时，上一条命令尚未完成。本次调用不会保留输入，也不会触发回调。请等上一条命令成功后重试发送完整的 `ready`。

每种操作都有相应的重试时机。收到通知并不意味着系统已预留容量。

| 操作 | 重试时机 |
| --- | --- |
| `Conn.Request` | 调用 `Conn.WaitRequest(fn)`。若返回的错误为 `nil`，立即重试。若为 `iox.ErrWouldBlock`，等 `fn` 收到 `nil` 时重试。 |
| `Exchange.Send`、`Exchange.SendWhen`、`Stream.Send` | 上一条命令的结果回调报告成功时。 |
| `Session.Open` | 在 `OnStreamAvailable` 中使用相同的 `uni` 值重试。 |
| `Session.Drain`、`Session.Close` | 在会话的 `OnControlReady` 中重试。 |
| `Conn.GoAway`、`Exchange.SetPriority` | 在连接的 `OnControlReady` 中重试。 |
| `Exchange.Datagram`、`Session.Datagram` | 返回后即可复用输入缓冲区。没有后续回调，由应用决定是否重试。 |

若要主动建立连接，请将 `Opening` 传给 `b.Dial`。若 `b.Accept` 或 `b.Dial` 失败，可用同一个 `Opening` 重试，或调用 `Opening.Close` 将其释放。

当 HTTP 请求和 WebTransport 流都可以发起时，`zh3` 会[按登记等待的先后顺序通知调用方](wake_linux_test.go)。使用相同的 `uni` 值多次调用 `Session.Open` 时，若调用一直受阻，只登记一次等待，并保留最初的位置。

接收的字段和数据仅在回调期间有效。如需保留，请先复制。`OnData` 应返回实际消费的字节数。若返回值小于输入长度，该流将暂停交付数据。可以继续接收时，在事件循环中调用 `Resume`。

## 同时服务多个客户端

示例中的唯一一条连接关闭时，事件循环也会停止。要同时服务多个客户端，请让 urex 上下文在服务运行期间始终有效。在 `OnOpen` 中处理连接建立失败的情况，在 `OnClose` 中释放该连接的资源，保留共享上下文。

例如，设置 `zh3.Options{Connections: 2, Streams: 2}` 后，等待建立和已经建立的连接合计最多两条。为每个新客户端调用 `b.Prepare(cfg)`，再将返回的对象传给 `b.Accept(opening)`。

即使 `OnClose` 已返回，QUIC 连接在关闭或排空期间仍可能占用一个槽位。如果 `b.Accept` 返回 `iox.ErrWouldBlock`，连接槽位空出时不会有回调通知。请保留同一个 `opening`，在 urex 事件循环中[安排延迟重试](agents/connection.md#retry-a-blocked-opening)。若放弃重试，请调用 `opening.Close()`。

在同一条连接上，即使 `GET /ready` 和 CONNECT 占用了两个 HTTP 请求槽位，只要对端的 QUIC 限制允许，服务器仍可打开最多两条 WebTransport 流。单向发送流和双向流共用这份独立的配额。

要[逐步关闭连接](agents/connection.md#drain-before-closing)，可用 `Conn.GoAway` 限制新的 HTTP 请求，用 `Session.Drain` 通知对端准备结束会话。待进行中的工作完成后，调用 `Conn.Close`。

## 协议支持

HTTP/3 使用静态 QPACK，每个字段区解码后的大小上限为 8 KiB。可按需启用请求优先级。

普通 CONNECT 仅传输流数据。要使用扩展 CONNECT，请在客户端和服务端都启用 `Config.ExtendedConnect`。启用 `Config.Datagrams` 即可协商使用 QUIC DATAGRAM 帧。配置 WebTransport 时会自动启用这两个选项。

DATAGRAM 胶囊通过 CONNECT 流传输，即使未启用 `Config.Datagrams` 也能使用。`zh3` 支持在 `connect-udp`、`connect-ip` 和已协商的 WebTransport 中使用 HTTP 数据报。请在 `Config.DatagramProtocols` 中列出其他支持 HTTP 数据报的扩展 CONNECT 协议。

对于 `connect-udp` 和 `connect-ip`，服务端应先在 `OnHeaders` 中发送响应，再等待隧道数据。`OnCapsule` 接收载荷片段。若未设置此回调，`OnData` 会收到编码后的字节。两种方式对 HTTP 字段和状态码的限制相同。

WebTransport 以[草案第 17 版](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html)为目标。动态 QPACK、服务器推送和同一连接上的多个 WebTransport 会话均未启用。

[调用指南](AGENTS.md) · [性能测量](benchmarks.md) · [MIT](LICENSE)
