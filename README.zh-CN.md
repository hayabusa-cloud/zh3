# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | **简体中文** | [Español](README.es.md) | [日本語](README.ja.md) | [Français](README.fr.md)

`zh3` 用纯 Go 实现 HTTP/3 和 WebTransport，适用于 Linux 客户端和服务器。多个并发 HTTP 请求和一个 WebTransport 会话可以共用同一条 QUIC 连接。

[zqic](https://pkg.go.dev/code.hybscloud.com/zqic) 提供 QUIC 传输。一个 [urex](https://pkg.go.dev/code.hybscloud.com/urex) 事件循环驱动整个协议栈，通过 `io_uring` 收发 UDP 数据报，并执行应用的回调。

## 同时运行客户端和服务器

[回环示例](examples/loopback/main_linux.go)在同一个 UDP 套接字上启动客户端和服务器，并自动生成临时 TLS 证书。请在仓库根目录运行示例。需要 Go 1.27 或更高版本，以及启用了 `io_uring` 的 Linux 6.18 或更高版本。

```sh
GOWORK=off go run ./examples/loopback
```

客户端发送 `GET /ready` 请求，并在 `/session` 上建立 WebTransport 会话。两项操作都成功后，程序输出以下两行并退出。

```text
GET /ready 200 ready
WebTransport session established
```

第一行表示客户端已确认响应状态码为 `200`，正文为 `ready`。第二行表示 `OnSession` 已收到会话。两项操作共用一条 QUIC 连接，完成顺序不固定。

## 启动 WebTransport 服务器

如需从独立的客户端连接服务器，请在运行同一示例时指定证书和私钥。做本地测试时，可用 OpenSSL 3 在临时目录中为 `loopback.test` 生成一张有效期为一天的证书。最后一条命令会打印证书路径，供配置客户端时使用。

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

在同一终端中，从仓库根目录启动服务器。如果已有 `loopback.test` 的证书，可通过 `-cert` 和 `-key` 指定自己的证书和私钥文件。

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

服务器打印 UDP 地址后等待一个连接。连接关闭或运行满一分钟后，服务器退出。

```text
Listening on 127.0.0.1:4433
```

将 WebTransport 客户端配置为信任该证书，以 `loopback.test` 作为 TLS 服务器名连接到 `127.0.0.1:4433`，然后携带 `Origin: https://loopback.test` 在 `/session` 上建立会话。例如，可以发送一个内容为 `ping` 的数据报。服务器对每个数据报只尝试回送一次。

## 将 zh3 挂载到 urex

在这个示例中，`serve(ctx, cfg)` 为 QUIC 绑定 UDP 套接字，并启动 urex 事件循环。

1. 创建运行时之前，用 `urex.Apply` 挂载 `b.Middleware()`，同时注册 QUIC 和 HTTP/3。
2. 调用 `sock.ListenUDP4` 打开套接字。`b.BindFD` 成功后，运行时接管套接字，并在退出时将其关闭。
3. 调用 `b.Prepare(cfg)` 为一次握手分配资源。`b.Accept(opening)` 注册成功后，`zh3` 接管这些资源。该调用立即返回，无需等待客户端连接。
4. 调用 `rt.Run(ctx)` 启动 urex，在当前 goroutine 中运行事件循环。

<details>
<summary>查看完整的 Go 服务器代码</summary>

将程序保存为 `main.go`，放在临时目录中与证书相同的位置。示例使用较小的环形队列和 256 KiB 的注册缓冲区，以减少锁定的内存。

```go
package main

import (
	"context"
	"crypto/tls"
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

func serve(ctx context.Context, cfg zh3.Config) error {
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
	defer rt.Shutdown()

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

如果建连失败，`OnOpen` 会取消上下文。建连成功后，`OnClose` 会在连接关闭时取消上下文。回调应避免阻塞，以便事件循环继续处理 I/O。

对于 WebTransport，`Allow` 在 `OnHeaders` 收到 CONNECT 请求前检查路径和来源。服务器以 `200` 响应并保持流打开。对于 `GET /ready`，`sendReady` 在响应头发送成功后发送正文，随后 `finish` 将 FIN 加入队列。对于其他进入该处理器的请求，服务器返回 `404`。

## 仅在检查结果有效时发送响应

假设服务器发送 `ready` 时，服务变得不可用。只需修改 `sendReady`，就能停止发送剩余的字节。HTTP 路由、WebTransport 处理器和事件循环都无需改动。

在包级作用域定义 `reply`。在 `sendReady` 中创建 `r := &reply{x: x}`，并将 `x.Send(ready, finish)` 换成 `r.send(ready)`。将 `r` 与对应的就绪检查关联起来。如果检查结果失效，请在 urex 事件循环中调用 `r.invalidate()`。

```go
type reply struct {
	x        zh3.Exchange
	stale    bool
	accepted int
	err      error
}

func (r *reply) send(body []byte) error {
	current := func(zh3.Exchange) bool { return !r.stale }
	return r.x.SendWhen(body, current, r.done)
}

func (r *reply) invalidate() {
	r.stale = true
	r.x.Recheck()
}

func (r *reply) done(x zh3.Exchange, n int, err error) {
	r.accepted, r.err = n, err
	if err != nil || x.Finish(nil) != nil {
		x.Cancel()
	}
}
```

`r.send(ready)` 返回 `nil` 后，重试由 `zh3` 负责。请保持 `ready` 的内容不变，直到 `r.done` 返回。如果传入的回调为 `nil`，请保持缓冲区内容不变，直到连接关闭。

`SendWhen` 在每次尝试发送前检查 [cove](https://pkg.go.dev/code.hybscloud.com/cove) 条件。即使没有新数据包到达，`Recheck` 也会安排事件循环重新检查该条件。

例如，假设 QUIC 已接受两个字节的 DATA 帧头和正文的前两个字节 `re`。此时写入正文的调用向 `zh3` 返回 `(2, iox.ErrWouldBlock)`，只剩 `ady` 待写入。服务器只收到一次回调，获知本地累计接受的正文字节数。

| 后续事件 | 结果回调 | 服务器操作 |
| --- | --- | --- |
| QUIC 接受 `ady`。 | `r.done(x, 5, nil)` | 记录 5，将 FIN 加入队列。 |
| 下次尝试时检查结果已失效。 | `r.done(x, 2, zh3.RequestCancelled)` | 记录 2，停止发送。 |
| `x.SetDeadline` 设置的截止时间先到。 | `r.done(x, 2, context.DeadlineExceeded)` | 记录 2，停止发送。 |

客户端独立验证接收结果。它在 `OnData` 中收集正文，并在 `OnEnd` 成功时检查正文是否为 `ready`。

[进度测试](internal/wire/progress_test.go)使用 [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) 在每个可能的分割点核对帧和正文的字节数。[条件发送测试](lifetime_linux_test.go)恢复或丢弃 [kont](https://pkg.go.dev/code.hybscloud.com/kont) 中挂起的操作，并通过 [sess](https://pkg.go.dev/code.hybscloud.com/sess) 展示为何本地发送成功后接收方仍可能处于等待状态。

## 重试受阻的操作

如果 `r.send(ready)` 本身返回 [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock)，重试仍由调用方负责。`zh3` 不会保留输入或回调。请按下表所示的时机重试整个操作。就绪通知不会预留容量。

| 操作 | 重试时机 |
| --- | --- |
| `Conn.Request` | 调用 `Conn.WaitRequest(fn)`。若返回的错误为 `nil`，立即重试。若为 `iox.ErrWouldBlock`，等 `fn` 收到 `nil` 时重试。 |
| `Exchange.Send`、`Exchange.SendWhen`、`Stream.Send` | 上一条命令的结果回调报告成功时。 |
| `Session.Open` | 在 `OnStreamAvailable` 中使用相同的 `uni` 值重试。 |
| `Session.Drain`、`Session.Close` | 在会话的 `OnControlReady` 中重试。 |
| `Conn.GoAway`、`Exchange.SetPriority` | 在连接的 `OnControlReady` 中重试。 |

若要主动建立连接，请将 `Opening` 传给 `b.Dial`。若 `b.Accept` 或 `b.Dial` 失败，可用同一个 `Opening` 重试，或调用 `Opening.Close` 将其释放。

当 HTTP 请求和 WebTransport 流都可以发起时，`zh3` 会[按登记等待的先后顺序通知调用方](wake_linux_test.go)。使用相同的 `uni` 值多次调用 `Session.Open` 时，若调用一直受阻，只登记一次等待，并保留最初的位置。

收到的字段和数据仅在回调期间有效。如需保留，请先复制。`OnData` 应返回实际消费的字节数。若返回值小于输入长度，该流将暂停交付数据，直到调用 `Resume`。

## WebTransport 会话

回环示例中的客户端在 `OnOpen` 中发送 GET 请求，在 `OnSettings` 中检查服务器的设置后再发起扩展 CONNECT 请求。

回环示例在两端都配置了 [WebTransport 处理器](webtransport/session.go)。服务器在 `Allow` 中检查路径是否为 `/session`，并核对 `Origin` 请求头。检查通过后，服务器在 `OnHeaders` 中返回不含 `Content-Type` 和 `Content-Length` 的 `200` 响应，接受 CONNECT 请求。

若未设置 `Allow` 或它返回 `false`，`zh3` 会直接返回 `403`，不会调用服务器的 `OnHeaders` 或 `OnEnd`。若服务器在 `OnHeaders` 中拒绝 CONNECT，仍会收到 `OnEnd` 回调。两种情况下，服务器都会丢弃提前收到的会话数据，客户端仍可通过 `OnData` 读取 HTTP 响应正文。

CONNECT 成功后，使用传给 `OnSession` 的会话。调用 `Open(false)` 可打开双向流，调用 `Open(true)` 可打开仅供本端发送的单向流。每个数据报只尝试发送一次，不保证送达。调用返回后即可复用输入缓冲区。

`s.Datagram` 接受发送请求后会在返回前复制数据，因此 `OnDatagram` 可以直接传入借用的字节切片。

在双向流上，`Reset` 结束发送，`Stop` 停止交付接收的数据。例如，若 `Reset(31)` 和 `Stop(32)` 均成功，尚未完成的发送会触发一次回调，报告已接受的字节数和 `webtransport.ResetError(31)`。`OnEnd` 则报告 `webtransport.ResetError(32)`。即使连接在回调执行前关闭，这两个结果也不会改变。

`Reset` 成功后，再次发送或调用 `Reset` 都会返回 `zh3.ErrClosed`。`Session.Close` 一旦成功，便无法再通过该会话打开流或发送数据报。对应的 CONNECT 交换也不再接受新的数据报发送请求。

## 协议支持

HTTP/3 使用静态 QPACK，每个字段区解码后的大小上限为 8 KiB。可按需启用请求优先级。

普通 CONNECT 仅传输流数据。要使用扩展 CONNECT，请在客户端和服务端都启用 `Config.ExtendedConnect`。启用 `Config.Datagrams` 即可协商使用 QUIC DATAGRAM 帧。配置 WebTransport 时会自动启用这两个选项。

DATAGRAM 胶囊通过 CONNECT 流传输，即使未启用 `Config.Datagrams` 也能使用。`zh3` 支持在 `connect-udp`、`connect-ip` 和已协商的 WebTransport 中使用 HTTP 数据报。请在 `Config.DatagramProtocols` 中列出其他支持 HTTP 数据报的扩展 CONNECT 协议。

对于 `connect-udp` 和 `connect-ip`，服务端应先在 `OnHeaders` 中发送响应，再等待隧道数据。`OnCapsule` 接收载荷片段。若未设置此回调，`OnData` 会收到编码后的字节。两种方式对 HTTP 字段和状态码的限制相同。

WebTransport 以[草案第 17 版](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html)为目标。动态 QPACK、服务器推送和同一连接上的多个 WebTransport 会话均未启用。

[调用指南](AGENTS.md) · [性能测量](benchmarks.md) · [MIT](LICENSE)
