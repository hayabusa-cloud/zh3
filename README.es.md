# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

`zh3` implementa HTTP/3 y WebTransport en Go puro para clientes y servidores Linux. Una misma conexión QUIC puede transportar varias solicitudes HTTP simultáneas y una sesión de WebTransport.

[zqic](https://pkg.go.dev/code.hybscloud.com/zqic) proporciona el transporte QUIC. Un único bucle de eventos de [urex](https://pkg.go.dev/code.hybscloud.com/urex) controla la pila, gestiona la E/S UDP mediante `io_uring` y ejecuta los callbacks de la aplicación.

## Ejecutar el cliente y el servidor juntos

El [ejemplo local](examples/loopback/main_linux.go) inicia ambos extremos en un mismo socket UDP y genera un certificado TLS temporal. Ejecútalo desde la raíz del repositorio con Go 1.27 o posterior y Linux 6.18 o posterior con `io_uring` habilitado.

```sh
GOWORK=off go run ./examples/loopback
```

El cliente envía `GET /ready` y abre una sesión de WebTransport en `/session`. Cuando ambas operaciones terminan con éxito, el programa muestra estas dos líneas y finaliza.

```text
GET /ready 200 ready
WebTransport session established
```

La primera línea confirma el estado `200` y el cuerpo de la respuesta, `ready`. La segunda indica que `OnSession` ha recibido la sesión. Las dos operaciones comparten una conexión QUIC y pueden terminar en cualquier orden.

## Iniciar un servidor WebTransport

Para conectarte desde otro proceso, ejecuta el mismo ejemplo con un certificado y su clave privada. Para hacer una prueba local, usa OpenSSL 3 para generar en un directorio temporal un certificado para `loopback.test` válido durante un día. El último comando muestra la ruta del certificado que necesitarás para configurar el cliente.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

En la misma terminal, inicia el servidor desde la raíz del repositorio. Si ya tienes un certificado para `loopback.test`, indica tus propios archivos con `-cert` y `-key`.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

El servidor muestra su dirección UDP y espera una sola conexión. Finaliza cuando se cierra la conexión o al cabo de un minuto.

```text
Listening on 127.0.0.1:4433
```

Configura un cliente WebTransport para que confíe en el certificado. Conéctate a `127.0.0.1:4433` con `loopback.test` como nombre del servidor TLS y abre una sesión en `/session` con la cabecera `Origin: https://loopback.test`. Por ejemplo, envía un datagrama con el texto `ping`. El servidor intenta devolver cada datagrama una sola vez.

## Integrar zh3 en urex

En este ejemplo, `serve(ctx, cfg)` enlaza un socket UDP para QUIC e inicia el bucle de eventos de urex.

1. Antes de crear el runtime, aplica `b.Middleware()` con `urex.Apply` para registrar tanto QUIC como HTTP/3.
2. Abre el socket con `sock.ListenUDP4`. Si `b.BindFD` tiene éxito, el runtime se hace cargo del socket y lo cierra al finalizar.
3. Prepara una negociación con `b.Prepare(cfg)`. Si `b.Accept(opening)` tiene éxito, transfiere los recursos a `zh3` y retorna sin esperar a que se conecte un cliente.
4. Llama a `rt.Run(ctx)` para iniciar urex y ejecutar el bucle de eventos en la goroutine que realiza la llamada.

<details>
<summary>Ver el código completo del servidor en Go</summary>

Guarda el programa como `main.go` junto al certificado en el directorio temporal. El anillo pequeño y los 256 KiB de búferes registrados limitan el uso de memoria bloqueada.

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

Cuando el primer servidor haya finalizado, ejecuta tu copia desde la raíz del repositorio en la misma terminal.

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

Si no se puede establecer la conexión, `OnOpen` cancela el contexto. Si se establece, `OnClose` cancela el contexto cuando se cierra la conexión. Evita bloquear los callbacks para que el bucle pueda seguir procesando la E/S.

Para WebTransport, `Allow` comprueba la ruta y el origen antes de que `OnHeaders` reciba CONNECT. El servidor responde con `200` y mantiene abierto el flujo. Para `GET /ready`, `sendReady` envía el cuerpo después de las cabeceras y luego `finish` pone FIN en la cola. Las demás solicitudes que llegan al manejador reciben `404`.

## Enviar una respuesta mientras siga siendo válida

Supón que el servicio deja de estar disponible mientras el servidor envía `ready`. Basta con modificar `sendReady` para detener el envío de los bytes restantes. El enrutamiento HTTP, el manejador de WebTransport y el bucle de eventos se mantienen intactos.

Define `reply` en el ámbito del paquete. En `sendReady`, crea `r := &reply{x: x}` y sustituye `x.Send(ready, finish)` por `r.send(ready)`. Conserva `r` junto con la comprobación de disponibilidad y llama a `r.invalidate()` en el bucle de urex si el resultado deja de ser válido.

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

Cuando `r.send(ready)` devuelve `nil`, `zh3` se encarga de los reintentos. Mantén `ready` sin cambios hasta que termine `r.done`. Si el callback es `nil`, mantén el búfer sin cambios hasta que se cierre la conexión.

`SendWhen` comprueba la condición de [cove](https://pkg.go.dev/code.hybscloud.com/cove) antes de cada intento. `Recheck` programa otra comprobación en el bucle de eventos aunque no llegue ningún paquete.

Por ejemplo, supón que QUIC acepta los dos bytes de la cabecera de la trama DATA y los dos primeros bytes del cuerpo, `re`. La escritura del cuerpo devuelve `(2, iox.ErrWouldBlock)` a `zh3`. Solo queda por escribir `ady`. El servidor recibe un único callback con el total de bytes del cuerpo aceptados localmente.

| Siguiente evento | Callback de resultado | Acción del servidor |
| --- | --- | --- |
| QUIC acepta `ady`. | `r.done(x, 5, nil)` | Registrar 5 y poner FIN en la cola. |
| El resultado ya no es válido en el siguiente intento. | `r.done(x, 2, zh3.RequestCancelled)` | Registrar 2 y detener el envío. |
| Vence primero el plazo fijado con `x.SetDeadline`. | `r.done(x, 2, context.DeadlineExceeded)` | Registrar 2 y detener el envío. |

El cliente verifica la recepción por separado. Reúne el cuerpo en `OnData` y comprueba que sea `ready` cuando `OnEnd` indica que la operación se completó con éxito.

La [prueba de progreso](internal/wire/progress_test.go) usa [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) para verificar el recuento de bytes de la trama y del cuerpo en cada punto de corte posible. La [prueba de envío condicional](lifetime_linux_test.go) reanuda o descarta una operación suspendida con [kont](https://pkg.go.dev/code.hybscloud.com/kont) y usa [sess](https://pkg.go.dev/code.hybscloud.com/sess) para mostrar por qué el receptor puede seguir esperando aunque el envío haya tenido éxito.

## Reintentar una operación bloqueada

Si la propia llamada a `r.send(ready)` devuelve [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), el reintento sigue siendo responsabilidad de quien hizo la llamada. `zh3` no conserva los datos ni el callback. Reintenta la operación completa en el momento indicado en la tabla. Las notificaciones de disponibilidad no reservan capacidad.

| Operación | Cuándo reintentar |
| --- | --- |
| `Conn.Request` | Llama a `Conn.WaitRequest(fn)`. Si el error devuelto es `nil`, reintenta de inmediato. Si es `iox.ErrWouldBlock`, reintenta cuando `fn` reciba `nil`. |
| `Exchange.Send`, `Exchange.SendWhen`, `Stream.Send` | Cuando el callback del comando anterior indique que se completó con éxito. |
| `Session.Open` | En `OnStreamAvailable`, con el mismo valor de `uni`. |
| `Session.Drain`, `Session.Close` | En `OnControlReady` de la sesión. |
| `Conn.GoAway`, `Exchange.SetPriority` | En `OnControlReady` de la conexión. |

Para iniciar una conexión saliente, pasa el objeto `Opening` a `b.Dial`. Si falla `b.Accept` o `b.Dial`, reutiliza el mismo `Opening` o libéralo con `Opening.Close`.

Cuando se pueden abrir tanto una solicitud como un flujo de WebTransport, `zh3` [notifica a quienes esperan por orden de registro](wake_linux_test.go). Si varias llamadas a `Session.Open` con el mismo valor de `uni` se bloquean, comparten una sola espera y conservan la posición inicial.

Los campos y datos recibidos solo son válidos durante el callback. Copia lo que necesites conservar. En `OnData`, devuelve el número de bytes consumidos. Si devuelves menos de los recibidos, la entrega de datos en ese flujo se pausa hasta que llames a `Resume`.

## Sesiones de WebTransport

En el ejemplo local, el cliente envía GET en `OnOpen`. Antes de enviar la solicitud CONNECT extendida, comprueba los parámetros del servidor en `OnSettings`.

El ejemplo local configura un [manejador de WebTransport](webtransport/session.go) en cada extremo. El servidor comprueba la ruta `/session` y la cabecera `Origin` en `Allow`. A continuación, acepta CONNECT en `OnHeaders` con una respuesta `200` sin `Content-Type` ni `Content-Length`.

Si `Allow` no se ha configurado o devuelve `false`, `zh3` responde con `403` sin llamar a `OnHeaders` ni a `OnEnd` en el servidor. Si el servidor rechaza CONNECT en `OnHeaders`, sí recibe `OnEnd`. En ambos casos, el servidor descarta los datos de sesión recibidos por adelantado y el cliente puede leer el cuerpo de la respuesta HTTP en `OnData`.

Una vez aceptada la solicitud CONNECT, usa la sesión que recibe `OnSession`. Llama a `Open(false)` para abrir un flujo bidireccional o a `Open(true)` para abrir uno de solo envío. Cada datagrama se intenta enviar una sola vez, sin garantía de entrega. Puedes reutilizar el búfer en cuanto retorne la llamada.

`OnDatagram` puede pasar directamente los bytes recibidos a `s.Datagram` porque, si acepta el envío, copia los datos antes de retornar.

En un flujo bidireccional, `Reset` termina el envío y `Stop` interrumpe la entrega de datos recibidos. Por ejemplo, si `Reset(31)` y `Stop(32)` tienen éxito, el callback del envío pendiente se ejecuta una sola vez con el número de bytes aceptados y `webtransport.ResetError(31)`. `OnEnd` recibe `webtransport.ResetError(32)`. Ambos resultados se conservan aunque la conexión se cierre antes de que se ejecuten los callbacks.

Si `Reset` tiene éxito, los nuevos envíos y las llamadas posteriores a `Reset` devuelven `zh3.ErrClosed`. Si `Session.Close` tiene éxito, ya no se pueden abrir flujos ni enviar datagramas a través de la sesión o del intercambio CONNECT asociado.

## Protocolos admitidos

HTTP/3 usa QPACK estático y limita cada sección de campos decodificada a 8 KiB. Las prioridades de las solicitudes son opcionales.

CONNECT ordinario solo transporta datos del flujo. Para usar CONNECT extendido, activa `Config.ExtendedConnect` en ambos extremos. Activa `Config.Datagrams` para negociar tramas DATAGRAM de QUIC. Al configurar WebTransport se activan ambas opciones.

Las cápsulas DATAGRAM viajan por el flujo CONNECT incluso si `Config.Datagrams` está desactivado. `zh3` admite datagramas HTTP para `connect-udp`, `connect-ip` y WebTransport una vez negociado. Indica en `Config.DatagramProtocols` los demás protocolos de CONNECT extendido que los admiten.

Para `connect-udp` y `connect-ip`, responde desde `OnHeaders` en el servidor antes de esperar datos del túnel. `OnCapsule` recibe fragmentos de la carga útil. Si se omite, `OnData` recibe los bytes codificados. En ambos casos se aplican las mismas restricciones sobre los campos y los códigos de estado HTTP.

WebTransport sigue el [borrador 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). QPACK dinámico, el envío proactivo del servidor y el uso de varias sesiones de WebTransport por conexión están deshabilitados.

[Guía de uso](AGENTS.md) · [Mediciones](benchmarks.md) · [MIT](LICENSE)
