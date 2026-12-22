# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

## 概要

`zh3` は、Linux のクライアントとサーバー向けに HTTP/3 と WebTransport を Go だけで実装したパッケージです。1 つの QUIC 接続で、複数の HTTP リクエストと 1 つの WebTransport セッションを並行して扱えます。

たとえば、クライアントは `GET /ready` を送信しながら、リアルタイムに更新を受け取るためのセッションを開けます。HTTP レスポンスの受信中でも、`OnSession` が呼び出された時点でセッションを使い始められます。

QUIC の処理は [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) が担います。1 つの [urex](https://pkg.go.dev/code.hybscloud.com/urex) イベントループが、`io_uring` を使った UDP の入出力とアプリケーションのコールバックを処理します。他のストリームの処理も進められるように、各コールバックは短時間で終了させてください。

## インストール

Go 1.27 以降と、`io_uring` が有効な Linux 6.18 以降が必要です。arm64 のデフォルトビルドには FEAT_LSE2 が必要です。Go の FIPS 140 モードが有効な場合、[`Binding.Prepare`](agents/connection.md) はエラーを返します。

自分の Go モジュールに zh3 を追加するには、`go get code.hybscloud.com/zh3` を実行します。リポジトリをクローン済みであれば、次のサンプルをそのまま試せます。

## クライアントとサーバーを一緒に実行する

リポジトリのルートから[ループバックサンプル](examples/loopback/main_linux.go)を実行します。サンプルはクライアントとサーバーで 1 つの UDP ソケットを共有し、一時的な TLS 証明書を生成します。

```sh
GOWORK=off go run ./examples/loopback
```

クライアントは `GET /ready` を送信し、`/session` で WebTransport セッションを確立します。両方の処理が成功すると、プログラムは次の 2 行を出力して終了します。

```text
GET /ready 200 ready
WebTransport session established
```

クライアントは `OnHeaders` で HTTP ステータスを確認し、`OnData` で本文を集めます。`OnEnd` が受信の成功を通知した時点で、本文が `ready` と一致するかを確認します。セッションが確立するのは、この確認の前でも後でもかまいません。

## WebTransport サーバーの起動

別のプロセスから接続するには、同じサンプルに証明書と秘密鍵を指定します。ローカルで試す場合は、OpenSSL 3 を使って有効期間が 1 日の `loopback.test` 用の証明書を一時ディレクトリに作成します。最後のコマンドで、クライアントの設定に使う証明書のパスを表示します。

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

同じシェルで、リポジトリのルートからサーバーを起動します。すでに `loopback.test` 用の証明書がある場合は、`-cert` と `-key` に手元のファイルを指定できます。

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

サーバーは UDP アドレスを表示し、接続を 1 件待ち受けます。接続が閉じるか、1 分が経過すると終了します。

```text
Listening on 127.0.0.1:4433
```

WebTransport ドラフト 17 に対応したクライアントで、この証明書を信頼するように設定します。TLS サーバー名を `loopback.test` にして `127.0.0.1:4433` に接続し、`Origin: https://loopback.test` を指定して `/session` でセッションを開きます。たとえば `ping` というデータグラムを送信してみてください。サーバーはデータグラムごとに 1 回だけ返信を試みます。

## zh3 を urex に組み込む

この例では、`serve(ctx, cfg)` が QUIC 用の UDP ソケットをバインドし、urex のイベントループを起動します。

1. ランタイムを作成する前に、`urex.Apply` で `b.Middleware()` を適用し、QUIC と HTTP/3 をまとめて登録します。
2. `sock.ListenUDP4` でソケットを開きます。`b.BindFD` が成功すると、ランタイムがソケットの所有権を引き継ぎ、終了時に閉じます。
3. `b.Prepare(cfg)` でハンドシェイク 1 回分のリソースを確保します。`b.Accept(opening)` は登録に成功すると、所有権を `zh3` に移し、クライアントの接続を待たずに戻ります。
4. `rt.Run(ctx)` で urex を起動し、呼び出し元の goroutine でイベントループを実行します。

<details>
<summary>Go サーバーのコード全体を表示する</summary>

プログラムを `main.go` という名前で証明書と同じ一時ディレクトリに保存します。リングを小さくし、登録バッファを 256 KiB に設定することで、ロックするメモリの量を抑えます。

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

先に起動したサーバーが終了したら、同じシェルでリポジトリのルートから保存したプログラムを実行します。

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

接続の確立に失敗すると `OnOpen` がコンテキストをキャンセルします。成功した場合は、接続が閉じたときに `OnClose` がキャンセルします。ループが入出力の処理を続けられるよう、コールバック内ではブロックを避けてください。

WebTransport では、`OnHeaders` が CONNECT を受け取る前に `Allow` がパスとオリジンを確認します。サーバーは `200` を返し、ストリームを開いたままにします。`GET /ready` では、ヘッダーの送信後に `sendReady` が本文を送信し、その後 `finish` が FIN をキューに入れます。このハンドラーに届くその他のリクエストには `404` を返します。

## チェックの結果が有効な間だけレスポンスを送信する

ステータス `200` のヘッダーを送信キューに入れた直後に、サービスが新しいリクエストの受け付けを停止したとします。ステータスを `503` に変更することはできませんが、`ready` の残りのバイトの送信は中止できます。`SendWhen` を使うと、書き込みを試みるたびにサービスの準備状態を確認できます。

`handleHeaders` の `GET /ready` を処理する分岐で、`r := &reply{x: x}` を作成し、`status, done = "200", r.sendReady` と設定します。このリクエストの準備状態をチェックする側で `r` を保持し、結果が無効になったら urex のイベントループで `r.invalidate()` を呼び出します。

```go
type reply struct {
	x        zh3.Exchange
	stale    bool
	accepted int
	err      error
}

func (r *reply) sendReady(x zh3.Exchange, _ int, err error) {
	current := func(zh3.Exchange) bool { return !r.stale }
	if err != nil || x.SendWhen(ready, current, r.done) != nil {
		x.Cancel()
	}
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

`r.sendReady` はヘッダーの書き込みが成功してから本文を送信します。この例では `SendWhen` が送信を受け付けなかった場合、リクエストとレスポンスの両方をキャンセルします。`nil` が返ると、以降の再試行は zh3 が引き受けます。`r.done` から戻るまで、コールバックを指定しない場合は接続が閉じるまで、`ready` を変更しないでください。

[cove](https://pkg.go.dev/code.hybscloud.com/cove) の条件は、書き込みを試みるたびに `r.stale` を確認します。送信が保留中であれば、`Recheck` を呼び出すと、新たなパケットが届かなくても条件が再評価されます。

たとえば、QUIC が 2 バイトの DATA フレームヘッダーに続いて本文の `re` を受け付け、zh3 に `(2, iox.ErrWouldBlock)` を返したとします。残りは `ady` だけです。サーバー側のコールバックは 1 回だけ呼び出され、ローカルで受け付けた本文の合計バイト数が渡されます。

| 次のイベント | 結果のコールバック | サーバーの処理 |
| --- | --- | --- |
| QUIC が `ady` を受け付ける。 | `r.done(x, 5, nil)` | 5 を記録し、FIN をキューに入れる。 |
| 次の試行時にチェックの結果が無効になっている。 | `r.done(x, 2, zh3.RequestCancelled)` | 2 を記録して送信を終了する。 |
| `x.SetDeadline` で設定した期限が先に来る。 | `r.done(x, 2, context.DeadlineExceeded)` | 2 を記録して送信を終了する。 |

クライアントには本文全体が必要です。`re` だけを受信した後にストリームがリセットされた場合、先に受信した `200` だけではサービスが利用可能だと判断できません。

[条件付き書き込みのテスト](lifetime_linux_test.go)では、模擬的な書き込みを `re` の直後で止め、その後に書き込みを再開する場合と許可を取り消す場合を試します。[進捗のテスト](internal/wire/progress_test.go)では、すべての分割位置でフレーム全体と本文のバイト数を照合します。どちらもソケットを開かずに実行できます。

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

これらのテストでは [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) でバイト数を数え、[kont](https://pkg.go.dev/code.hybscloud.com/kont) で保留した処理を [takt](https://pkg.go.dev/code.hybscloud.com/takt) で進めます。[sess](https://pkg.go.dev/code.hybscloud.com/sess) の受信処理を別に実行すると、送信が成功しても受信側が待機中の場合があることを確認できます。詳しくは[条件付きレスポンスのガイド](agents/ready.md)を参照してください。

## ブロックされた操作の再試行

`SendWhen` 自体が [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock) を返した場合は、先のコマンドがまだ完了していません。受け付けられなかった呼び出しの入力は保持されず、コールバックも呼び出されません。先のコマンドが成功したら、本文全体を再度送信してください。通知を受けても空き容量は予約されません。

| 操作 | 再試行のタイミング |
| --- | --- |
| `Conn.Request` | `Conn.WaitRequest(fn)` を呼び出し、返されたエラーが `nil` なら直ちに再試行します。`iox.ErrWouldBlock` なら `fn` が `nil` を受け取ったときに再試行します。 |
| `Exchange.Send`、`Exchange.SendWhen`、`Stream.Send` | 直前のコマンドの結果コールバックが成功を報告したとき。 |
| `Session.Open` | `OnStreamAvailable` 内で同じ `uni` の値を指定します。 |
| `Session.Drain`、`Session.Close` | セッションの `OnControlReady` 内。 |
| `Conn.GoAway`、`Exchange.SetPriority` | 接続の `OnControlReady` 内。 |
| `Exchange.Datagram`、`Session.Datagram` | 入力はすぐに再利用できます。コールバックは呼び出されません。再試行するかどうかはアプリケーションが判断します。 |

接続を開始する側では `Opening` を `b.Dial` に渡します。`b.Accept` または `b.Dial` が失敗した場合は、同じ `Opening` で再試行するか、`Opening.Close` で解放します。

HTTP リクエストと WebTransport ストリームの両方を開始できる場合、`zh3` は[待機を登録した順に呼び出し元へ通知します](wake_linux_test.go)。同じ `uni` 値で `Session.Open` が繰り返しブロックされても、待機の登録は 1 件のままで、最初の順番が維持されます。

受信したフィールドとデータはコールバックの実行中だけ有効です。保持する場合はコピーしてください。`OnData` では処理したバイト数を返します。入力の長さより小さい値を返すと、`Resume` を呼び出すまでそのストリームのデータの受け渡しが止まります。

## WebTransport セッション

ループバックサンプルのクライアントは `OnOpen` で GET リクエストを送信します。`OnSettings` で `Connect`、`Datagram`、`WebTransport` がすべて有効であることを確認してから、拡張 CONNECT リクエストを送信します。

ループバックサンプルでは、両端で [WebTransport ハンドラー](webtransport/session.go)を設定します。サーバーは `Allow` でパスが `/session` であることを確認し、`Origin` ヘッダーを検証します。次に `OnHeaders` で `Content-Type` と `Content-Length` を付けずに `200` を返し、CONNECT を受け入れます。

`Allow` が未設定の場合や `false` を返した場合、`zh3` はサーバーの `OnHeaders` と `OnEnd` を呼び出さずに `403` を返します。サーバーが `OnHeaders` 内で CONNECT を拒否した場合は、`OnEnd` も呼び出されます。どちらの場合もサーバーは先に届いたセッションデータを破棄し、クライアントは `OnData` で HTTP レスポンスの本文を読み取れます。

CONNECT が成功したら、`OnSession` に渡されたセッションを使います。`Open(false)` は双方向ストリームを、`Open(true)` は送信専用ストリームを開きます。データグラムの送信は 1 回だけ試行し、到達は保証されません。呼び出しから戻ると入力バッファーを再利用できます。

`s.Datagram` は送信を受け付けると戻る前にデータをコピーするため、`OnDatagram` は受信したバイト列をそのまま渡せます。

双方向ストリームでは `Reset` が送信を終了し、`Stop` が受信データの受け渡しを停止します。たとえば `Reset(31)` と `Stop(32)` がともに成功すると、処理中の送信のコールバックが 1 回だけ呼び出され、受け付けたバイト数と `webtransport.ResetError(31)` が渡されます。`OnEnd` には `webtransport.ResetError(32)` が渡されます。コールバックの実行前に接続が閉じても、どちらの結果も変わりません。

`Reset` が成功すると、以降の送信と `Reset` の呼び出しは `zh3.ErrClosed` を返します。`Session.Close` が成功した時点で、そのセッションでは新しいストリームを開くこともデータグラムを送ることもできなくなります。対応する CONNECT リクエスト経由のデータグラム送信も受け付けなくなります。

## 対応プロトコル

HTTP/3 は静的 QPACK を使用し、デコード後のフィールドセクションのサイズをそれぞれ 8 KiB に制限します。リクエストの優先度は必要に応じて有効にできます。

通常の CONNECT ではストリームデータのみを転送します。拡張 CONNECT を使うには、クライアントとサーバーの両方で `Config.ExtendedConnect` を有効にします。QUIC の DATAGRAM フレームをネゴシエートするには `Config.Datagrams` を有効にします。WebTransport を設定すると、両方の設定が有効になります。

DATAGRAM カプセルは CONNECT ストリーム上で伝送されるため、`Config.Datagrams` が無効でも使えます。`zh3` は `connect-udp`、`connect-ip`、ネゴシエーション済みの WebTransport で HTTP データグラムをサポートします。HTTP データグラムに対応する他の拡張 CONNECT プロトコルは `Config.DatagramProtocols` に指定してください。

`connect-udp` と `connect-ip` では、トンネルのデータを待つ前にサーバーの `OnHeaders` で応答してください。`OnCapsule` でペイロードの断片を受け取ります。未設定の場合は `OnData` でエンコード済みのバイト列を受け取ります。どちらの場合も HTTP フィールドとステータスコードに同じ制約が適用されます。

WebTransport は[ドラフト 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html) を対象とします。動的 QPACK、サーバープッシュ、1 接続での複数の WebTransport セッションは無効です。

[利用ガイド](AGENTS.md) · [計測方法](benchmarks.md) · [MIT](LICENSE)
