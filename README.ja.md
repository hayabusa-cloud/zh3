# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | **日本語** | [Français](README.fr.md)

Linux の `io_uring` を利用し、HTTP/3 と WebTransport を Go だけで実装しています。

## 概要

`zh3` は HTTP/3 と WebTransport のための Go ライブラリです。1 本の QUIC 接続で、複数の HTTP リクエストと 1 つの WebTransport セッションを並行して処理できます。

Linux 上では、1 つの [urex](https://pkg.go.dev/code.hybscloud.com/urex) イベントループがハンドラーを実行し、トランスポート層の [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) を駆動します。UDP の送受信には `io_uring` を使います。QUIC がレスポンス本文の一部だけを受け付けた場合、`zh3` は受け付けたバイト数を記録し、未送信の先頭バイトから書き込みを再開します。

たとえば監視サービスでは、新しい処理を受け付けられるか確認している間も、WebTransport で温度の測定値を配信し続けられます。`GET /ready` のハンドラーは確認を開始してイベントループに制御を戻します。結果が届くと、サービスは同じループ上で HTTP/3 レスポンスを送信キューに入れます。

## インストール

Go 1.27 以降と、`io_uring` が有効な Linux 6.18 以降が必要です。arm64 のデフォルトビルドには FEAT_LSE2 が必要です。Go の FIPS 140 モードが有効な場合、[`Binding.Prepare`](agents/connection.md) はエラーを返します。

Go モジュールに `zh3` を追加するには、`go get code.hybscloud.com/zh3` を実行します。サンプルを試すには、[`zh3` リポジトリ](https://github.com/hayabusa-cloud/zh3)をクローンし、リポジトリのルートで以下のコマンドを実行してください。

## ローカルでサーバーを試す

[ループバックのサンプル](examples/loopback/main_linux.go)では、一時的な TLS 証明書を生成し、1 つの UDP ソケットを共有するサーバーとテスト用クライアントを起動します。`GET /ready` の応答と、`/session` での WebTransport セッションの確立を確認します。

```sh
GOWORK=off go run ./examples/loopback
```

GET の応答の受信とセッションの確立は、どちらが先に完了してもかまいません。両方が成功すると、次の 2 行を出力して終了します。

```text
GET /ready 200 ready
WebTransport session established
```

クライアントは `OnOpen` で接続の成功を確認すると、すぐに GET を送信します。WebTransport セッションを開くには、`OnSettings` で `Connect`、`Datagram`、`WebTransport` がすべて有効であることを確認してから、拡張 CONNECT リクエストを送信します。

## WebTransport サーバーの起動

証明書と秘密鍵を指定すると、同じプログラムをサーバー単体で実行できます。ローカルで試すには、OpenSSL 3 を使って一時ディレクトリに有効期間が 1 日の `loopback.test` 用証明書を作成します。最後のコマンドで証明書のパスを表示します。

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

`loopback.test` 用の ECDSA または Ed25519 証明書がすでにある場合は、`demo=$(mktemp -d)` だけを実行してサンプル用のディレクトリを作成します。サーバーを起動する 2 つのコマンドでは、`-cert` と `-key` に手元のファイルのパスを指定してください。

同じシェルでサーバーを起動します。

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

サーバーは UDP アドレスを表示し、接続を 1 件待ち受けます。接続が閉じるか、1 分が経過すると終了します。

```text
Listening on 127.0.0.1:4433
```

エコーを試すには、WebTransport ドラフト 17 に対応したクライアントでこの証明書を信頼するように設定します。TLS サーバー名を `loopback.test` にして `127.0.0.1:4433` に接続し、`Origin: https://loopback.test` を指定して `/session` でセッションを開きます。`ping` というデータグラムを送ると、サーバーは 1 回だけ返信を試みます。

## zh3 を urex に組み込む

自分のアプリケーションで両方のルートを扱うには、各ハンドラーを 1 つの `zh3.Config` に設定します。次の `serve(ctx, cfg)` は `zh3.Binding` を使って HTTP/3 と QUIC を urex のイベントループに組み込みます。

1. `zh3.NewBinding` でバインディングを作成し、`urex.NewRuntime` を呼ぶ前に `urex.Apply` で `b.Middleware()` を適用します。
2. `sock.ListenUDP4` で UDP ソケットをバインドします。`b.BindFD` が成功すると、ランタイムがソケットの所有権を引き継ぎ、終了時に閉じます。
3. `b.Prepare(cfg)` でハンドシェイク 1 回分のリソースを確保します。`b.Accept(opening)` は登録に成功すると、所有権を `zh3` に移し、クライアントの接続を待たずに戻ります。
4. `rt.Run(ctx)` を呼び、呼び出し元の goroutine でイベントループを起動します。

<details>
<summary>Go サーバーのコード全体を表示する</summary>

プログラムを `$demo` ディレクトリに `main.go` という名前で保存します。リングを小さくし、登録バッファを 256 KiB に設定することで、ロックするメモリの量を抑えます。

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

先に起動したサーバーが終了したら、同じシェルでリポジトリのルートから保存したプログラムを実行します。

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

サーバーはハンドシェイクに失敗すると `OnOpen` で、確立した接続が閉じると `OnClose` でコンテキストをキャンセルします。イベントループが終了すると、`rt.Run(ctx)` がランタイムを停止します。`defer` で `rt.Shutdown()` を登録しておくと、初期設定に失敗した場合にも停止処理が実行されます。停止時に `urex.ErrDrainTimeout` が返ったら、[同じゴルーチンで再試行してください](agents/connection.md#drain-before-closing)。

リクエストごとに `zh3.Exchange` が 1 つあります。`GET /ready` の場合、`handleHeaders` は `sendReady` を `x.Headers` に渡します。ヘッダーの書き込みに成功すると、`sendReady` が本文と次のコールバック `finish` を引数に `x.Send` を呼び出します。QUIC が本文を受け付けると、`finish` が FIN をキューに入れてレスポンスの終わりを示します。

## WebTransport セッション

`/session` では、セッションが続く間、サーバーは CONNECT ストリームを開いたままにします。[WebTransport ハンドラー](webtransport/session.go) の `Allow` でパスと `Origin` ヘッダーを確認します。許可したリクエストに対しては、`OnHeaders` が `Content-Type` と `Content-Length` を含まない `200` レスポンスを返して CONNECT を受け入れます。`handleHeaders` に届いたその他のリクエストには `404` を返します。

`Allow` が未設定の場合や `false` を返した場合、`zh3` はサーバーの `OnHeaders` と `OnEnd` を呼び出さずに `403` を返します。サーバーが `OnHeaders` 内で CONNECT を拒否した場合は、`OnEnd` も呼び出されます。どちらの場合もサーバーは先に届いたセッションデータを破棄し、クライアントは `OnData` で HTTP レスポンスの本文を読み取れます。

CONNECT が成功すれば、`GET /ready` の処理中でも `OnSession` に渡されたセッションをすぐに使えます。

測定値が 1 件届かなくても次の値で代用できる場合は、リアルタイム配信にデータグラムを使えます。`s.Datagram` は送信を 1 回だけ試み、受け付けた場合はデータをコピーします。そのため、`OnDatagram` で受け取ったバイト列をそのまま送り返せます。

### ストリームで測定値を送信する

最初の測定値をひとまとまりで届けるには、[送信専用ストリーム](agents/webtransport.md#streams-and-datagrams)を開き、FIN で測定値の終わりを示します。その間もデータグラムのエコーは続きます。

次のコードを `main` の `err = serve(ctx, cfg)` の直前に追加します。これで `b.Prepare` がハンドラーをコピーする時点で両方のコールバックが設定されています。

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

`s.Open(true)` が `iox.ErrWouldBlock` を返すと、`sendReading` はイベントループに制御を戻します。`OnStreamAvailable` は `uni` が真のときにこの関数をもう一度呼び出します。ストリームを開く際に別のエラーが発生した場合は、今回の測定値の送信を見送ります。同じストリームで応答を受け取るには、`s.Open(false)` で双方向ストリームを開きます。

`stream.Send` が `nil` を返したら、`done` が戻るまで `reading` の内容を変更しないでください。送信に成功すると `done` が `Finish` を呼び出し、このストリームの FIN をキューに入れます。セッションは開いたままです。送信またはストリームの終了に失敗した場合、この例では `Reset(1)` を呼び出します。

受信側では、`OnStream` で新しいストリームを受け取り、`webtransport.Handler.OnData` でそのストリームのバイト列を集めます。1 回の送信に対してコールバックが複数回呼ばれることがあります。`OnEnd` が正常終了を通知した時点で、受信したデータを連結すると `temp_c=21.5\n` になります。

### ストリームやセッションを閉じる

双方向ストリームでは `Reset` が送信を終了し、`Stop` が受信データの受け渡しを停止します。たとえば `Reset(31)` と `Stop(32)` がともに成功すると、処理中の送信のコールバックが 1 回だけ呼び出され、受け付けたバイト数と `webtransport.ResetError(31)` が渡されます。`OnEnd` には `webtransport.ResetError(32)` が渡されます。コールバックの実行前に接続が閉じても、どちらの結果も変わりません。

`Reset` が成功すると、以降の送信と `Reset` の呼び出しは `zh3.ErrClosed` を返します。`Session.Close` が成功した時点で、そのセッションでは新しいストリームを開くこともデータグラムを送ることもできなくなります。対応する CONNECT リクエスト経由のデータグラム送信も受け付けなくなります。

## 受け付け可能かどうかを非同期で確認する

ここまでの例では `handleHeaders` が `GET /ready` にすぐに応答します。[処理に余力があるかを先に確認する](agents/ready.md)場合は、結果を待つ間にハンドラーからいったん戻ります。これでイベントループは測定値の配信を続けられます。

プロセス内で確認するには、`ep, checker := sess.New()` で[エンドポイントの組](https://pkg.go.dev/code.hybscloud.com/sess)を作成します。確認する側は `checker` で結果を送り、ハンドラーは `ep` で受け取ります。1 組につき同時に実行するチェックは 1 件までです。

`OnHeaders` で `GET /ready` を処理する分岐に入ったら、[受信の準備](https://pkg.go.dev/code.hybscloud.com/takt)をして 1 回だけ受信を試みます。結果がまだ届いていなければ、`pending` が[処理の再開位置](https://pkg.go.dev/code.hybscloud.com/kont)を保持します。

```go
receive := kont.ExprPerform(sess.Recv[bool]{})
_, pending := takt.Step(receive)
available, next, err := sess.Advance(ep, pending)
```

- `err` が [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock) なら、`next` は元の `pending` と同じ値です。この値を `x` と `ep` と一緒に保存し、`x.Headers` を呼ばずに戻ります。`sess.Advance(ep, pending)` は urex のイベントループ上で再試行します。`checker` 側で `sess.Send[bool]` が成功すると結果を受け取れるようになります。[再試行の予約](agents/ready.md#wait-for-a-local-check)は別途必要です。
- `err` が `nil` なら受信は完了です。`available` に結果が入り、`next` は `nil` になります。

チェックの途中でクライアントがリクエストの送信を終えることがあります。サーバー側の `OnEnd(x, nil)` はリクエストの受信完了を示し、その後でもレスポンスを送信できます。

チェックを打ち切る場合は、イベントループ上で `pending.Discard()` を呼びます。これで終了するのはローカルでの待機だけです。HTTP のやり取りが続いていて、最終レスポンスのヘッダーをまだキューに入れていない場合は、`finish` をコールバックに指定して `x.Headers` で `503` を返すか、`x.Cancel()` を呼びます。遅れて届いた結果は、エンドポイントの組を再利用する前に受け取ってください。

チェックに合格した直後に、サービスが新規リクエストの受け付けを停止することがあります。遅れて届いた結果で再び受付可能と判断しないように、リクエストごとに[サービスの状態](https://pkg.go.dev/code.hybscloud.com/tempo)を保持します。

## チェックの結果が有効な間だけレスポンスを送信する

チェックの開始前に `r := &reply{x: x}` を作成します。urex のイベントループ上で、結果の受信に成功したら `r.checked(available)` を呼びます。新規リクエストの受け付けを停止したら、チェックが終わっていなくても `r.invalidate()` を呼びます。

各リクエストは `checking` から始まります。チェックに合格すると `200` を返せます。チェックが不合格になった場合や、サービスが新規リクエストの受け付けを停止した場合、そのリクエストの状態は `unavailable` に変わり、以降は変化しません。ヘッダーの送信を要求する前なら、本文なしで `503` を返します。`zh3` が `200` を受け付けた後はステータスが確定しますが、`SendWhen` で残りの本文の送信を中止できます。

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

`200` のレスポンスヘッダーの書き込みに成功すると、`r.sendReady` が本文の送信を要求します。この例では `SendWhen` が送信を受け付けなかった場合、リクエストとレスポンスの両方をキャンセルします。`nil` は本文が送信キューに入ったことを示します。`r.done` から戻るまで、コールバックを指定しない場合は接続が閉じるまで、`ready` を変更しないでください。

`zh3` は初回の書き込み前と再試行の前に毎回[条件](https://pkg.go.dev/code.hybscloud.com/cove) `current` を評価します。最初の評価で条件を満たさなければ、`zh3` はリクエストとレスポンスの両方をキャンセルし、`r.done(x, 0, zh3.RequestCancelled)` を呼びます。`r.invalidate()` が `Recheck` を呼ぶと、保留中の書き込みはパケットの到着を待たずに状態の変化を検出できます。

たとえば、QUIC が 2 バイトの DATA フレームヘッダーに続いて `re` を受け付け、`zh3` に `(2, iox.ErrWouldBlock)` を返したとします。残りは `ady` だけです。結果を通知するコールバックは 1 回だけ呼び出され、バイト数には本文だけが含まれます。

| 次のイベント | 結果のコールバック | サーバーの処理 |
| --- | --- | --- |
| QUIC が `ady` を受け付ける。 | `r.done(x, 5, nil)` | 5 を記録し、FIN をキューに入れる。 |
| 次の試行時にチェックの結果が無効になっている。 | `r.done(x, 2, zh3.RequestCancelled)` | 2 を記録して送信を終了する。 |
| `x.SetDeadline` で設定した期限が先に来る。 | `r.done(x, 2, context.DeadlineExceeded)` | 2 を記録して送信を終了する。 |

このバイト数は送信側での進捗を示します。ループバックのクライアントは `OnHeaders` でステータスを確認し、`OnData` で本文を集めます。`OnEnd` が正常終了を通知し、本文全体が `ready` と一致した場合にだけ、サービスがリクエストを受け付けられると判断します。`200` と `re` を受け取った後でストリームがリセットされた場合は、その判断はできません。

[条件付き書き込みのテスト](lifetime_linux_test.go)では、受け付けを停止した後にチェック合格の結果が届いても、受付可能な状態に戻らないことを確認します。また、`re` の直後で書き込みを一時停止し、送信を完了する場合と中止する場合を試します。[進捗のテスト](internal/wire/progress_test.go)では、すべての分割位置でフレーム全体と本文のバイト数を照合します。どちらもソケットを開かずに実行できます。

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

## ブロックされた操作の再試行

誰が再試行するかは `SendWhen` の戻り値で判断できます。

- `nil` が返ったら、再試行は `zh3` が引き受けます。上の例では、QUIC が `re` を受け付けた後も条件を満たしていれば、残りの `ady` だけを送信します。
- `iox.ErrWouldBlock` が返ったら、直前のコマンドがまだ完了していません。今回の呼び出しでは入力を保持せず、コールバックも呼び出しません。直前のコマンドが成功したら、`ready` 全体を再送信します。

再試行のタイミングは操作によって異なります。通知を受けても空き容量は予約されません。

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

受信したフィールドとデータはコールバックの実行中だけ有効です。保持する場合はコピーしてください。`OnData` では処理したバイト数を返します。入力の長さより小さい値を返すと、そのストリームのデータの受け渡しが一時停止します。続きを受け取れるようになったら、イベントループ上で `Resume` を呼び出します。

## 複数のクライアントに対応する

この例では、1 本の接続が閉じるとイベントループが停止します。複数のクライアントに対応するには、サービスの稼働中は urex のコンテキストを維持します。接続の確立に失敗した場合は `OnOpen` で処理し、接続ごとのリソースは `OnClose` で解放します。どちらの場合も共有コンテキストはキャンセルしません。

たとえば `zh3.Options{Connections: 2, Streams: 2}` では、接続待ちと確立済みの接続を合わせて 2 本まで扱えます。新しいクライアントごとに `b.Prepare(cfg)` を呼び出し、得られた値を `b.Accept(opening)` に渡します。

`OnClose` が戻った後も、QUIC の接続が終了処理中またはドレイン中であれば、接続枠がまだ空いていないことがあります。`b.Accept` が `iox.ErrWouldBlock` を返した場合、接続枠が空いても通知はありません。`opening` を保持し、urex のイベントループで[時間を置いて再試行](agents/connection.md#retry-a-blocked-opening)します。再試行をやめる場合は `opening.Close()` を呼び出してください。

1 本の接続で `GET /ready` と CONNECT が HTTP リクエストの枠を両方使っていても、相手の QUIC の上限内であれば、サーバーは WebTransport ストリームをさらに 2 本開けます。この別枠を送信専用ストリームと双方向ストリームで共有します。

[接続を段階的に閉じる](agents/connection.md#drain-before-closing)には、`Conn.GoAway` で新規 HTTP リクエストを制限し、`Session.Drain` で相手にセッションの終了準備を促します。進行中の処理が完了したら `Conn.Close` を呼び出します。

## 対応プロトコル

HTTP/3 は静的 QPACK を使用し、デコード後のフィールドセクションのサイズをそれぞれ 8 KiB に制限します。リクエストの優先度は必要に応じて有効にできます。

通常の CONNECT ではストリームデータのみを転送します。拡張 CONNECT を使うには、クライアントとサーバーの両方で `Config.ExtendedConnect` を有効にします。QUIC の DATAGRAM フレームをネゴシエートするには `Config.Datagrams` を有効にします。WebTransport を設定すると、両方の設定が有効になります。

DATAGRAM カプセルは CONNECT ストリーム上で伝送されるため、`Config.Datagrams` が無効でも使えます。`zh3` は `connect-udp`、`connect-ip`、ネゴシエーション済みの WebTransport で HTTP データグラムをサポートします。HTTP データグラムに対応する他の拡張 CONNECT プロトコルは `Config.DatagramProtocols` に指定してください。

`connect-udp` と `connect-ip` では、トンネルのデータを待つ前にサーバーの `OnHeaders` で応答してください。`OnCapsule` でペイロードの断片を受け取ります。未設定の場合は `OnData` でエンコード済みのバイト列を受け取ります。どちらの場合も HTTP フィールドとステータスコードに同じ制約が適用されます。

WebTransport は[ドラフト 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html) を対象とします。動的 QPACK、サーバープッシュ、1 接続での複数の WebTransport セッションは無効です。

[利用ガイド](AGENTS.md) · [計測方法](benchmarks.md) · [MIT](LICENSE)
