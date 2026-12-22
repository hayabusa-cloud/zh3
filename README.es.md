# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

HTTP/3 y WebTransport en Go puro con `io_uring` en Linux.

## Descripción general

`zh3` es una implementación en Go de HTTP/3 y WebTransport sobre QUIC. Cada conexión admite varias solicitudes HTTP simultáneas y una sesión de WebTransport.

Por ejemplo, un servicio de monitorización puede transmitir lecturas de temperatura por WebTransport mientras responde a `GET /ready` por HTTP/3. Ambos manejadores se ejecutan en el mismo bucle de eventos de [urex](https://pkg.go.dev/code.hybscloud.com/urex), que gestiona el transporte [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) y utiliza `io_uring` para la E/S UDP en Linux.

La comprobación de capacidad de `GET /ready` puede durar más que el intervalo entre dos lecturas. El manejador puede guardar el siguiente paso y devolver el control al bucle para que siga enviando lecturas. Cuando llega el resultado, la aplicación reanuda el procesamiento de la solicitud en el mismo bucle.

## Instalación

Se requiere Go 1.27 o posterior y Linux 6.18 o posterior con `io_uring` habilitado. La compilación predeterminada para arm64 requiere FEAT_LSE2. Si el modo FIPS 140 de Go está activo, [`Binding.Prepare`](agents/connection.md) devuelve un error.

Para añadir `zh3` a tu módulo de Go, ejecuta `go get code.hybscloud.com/zh3`. Para probar los ejemplos, clona el [repositorio de `zh3`](https://github.com/hayabusa-cloud/zh3) y ejecuta los comandos siguientes desde la raíz del repositorio.

## Probar el servidor en local

El [ejemplo de bucle local](examples/loopback/main_linux.go) genera un certificado TLS temporal e inicia un servidor y un cliente de prueba que comparten un socket UDP. Comprueba la respuesta a `GET /ready` y el establecimiento de una sesión de WebTransport en `/session`.

```sh
GOWORK=off go run ./examples/loopback
```

El cliente puede recibir la respuesta a GET y establecer la sesión en cualquier orden. Una vez que ambas operaciones se completan correctamente, el programa muestra estas líneas y finaliza.

```text
GET /ready 200 ready
WebTransport session established
```

El cliente envía GET en cuanto `OnOpen` indica que se ha establecido la conexión. Para abrir la sesión de WebTransport, espera a que `OnSettings` confirme `Connect`, `Datagram` y `WebTransport` antes de enviar una solicitud CONNECT extendida.

## Iniciar un servidor WebTransport

Si le proporcionas un certificado y una clave privada, el mismo programa se ejecuta como servidor independiente. Para una prueba local, usa OpenSSL 3 para crear en un directorio temporal un certificado válido durante un día para `loopback.test`. El último comando muestra la ruta del certificado.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

Si ya tienes un certificado para `loopback.test`, basta con ejecutar `demo=$(mktemp -d)` para crear el directorio del ejemplo. En ambos comandos de arranque, usa las rutas de tus archivos en `-cert` y `-key`.

Inicia el servidor en la misma terminal.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

El servidor muestra su dirección UDP y espera una sola conexión. Finaliza cuando se cierra la conexión o al cabo de un minuto.

```text
Listening on 127.0.0.1:4433
```

Para probar el eco, usa un cliente compatible con el borrador 17 de WebTransport que confíe en el certificado. Conéctate a `127.0.0.1:4433` con `loopback.test` como nombre del servidor TLS, abre una sesión en `/session` con la cabecera `Origin: https://loopback.test` y envía un datagrama con el texto `ping`. El servidor intenta devolverlo una sola vez.

## Integrar zh3 en urex

Para atender ambas rutas en tu aplicación, configura sus manejadores en un mismo `zh3.Config`. La función `serve(ctx, cfg)` que aparece a continuación usa `zh3.Binding` para integrar HTTP/3 y QUIC en el bucle de eventos de urex.

1. Crea la instancia con `zh3.NewBinding`. Aplica `b.Middleware()` con `urex.Apply` antes de llamar a `urex.NewRuntime`.
2. Vincula un socket UDP a una dirección local con `sock.ListenUDP4`. Si `b.BindFD` tiene éxito, el runtime se hace cargo del socket y lo cierra al finalizar.
3. Prepara una negociación con `b.Prepare(cfg)`. Si `b.Accept(opening)` tiene éxito, transfiere los recursos a `zh3` y devuelve el control sin esperar a que se conecte un cliente.
4. Llama a `rt.Run(ctx)` para iniciar el bucle de eventos en la goroutine que realiza la llamada.

<details>
<summary>Ver el código completo del servidor en Go</summary>

Guarda el programa como `main.go` en `$demo`. El anillo pequeño y los 256 KiB de búferes registrados limitan el uso de memoria bloqueada.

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

El servidor cancela el contexto en `OnOpen` si falla la negociación, o en `OnClose` cuando se cierra una conexión ya establecida. Cuando `rt.Run(ctx)` devuelve el control, `defer rt.Shutdown()` libera los recursos del runtime.

Cada solicitud tiene su propio `zh3.Exchange`. Para `GET /ready`, `handleHeaders` pasa `sendReady` a `x.Headers`. Una vez escritas las cabeceras, `sendReady` llama a `x.Send` con el cuerpo y el siguiente callback, `finish`. Cuando QUIC acepta el cuerpo, `finish` pone FIN en la cola para marcar el final de la respuesta.

## Sesiones de WebTransport

En `/session`, el servidor mantiene abierto el flujo CONNECT durante toda la sesión. El [manejador de WebTransport](webtransport/session.go) comprueba la ruta y la cabecera `Origin` en `Allow`. Si se permite la solicitud, `OnHeaders` acepta CONNECT con una respuesta `200` sin `Content-Type` ni `Content-Length`. Las demás solicitudes que llegan a `handleHeaders` reciben un `404`.

Si `Allow` no se ha configurado o devuelve `false`, `zh3` responde con `403` sin llamar a `OnHeaders` ni a `OnEnd` en el servidor. Si el servidor rechaza CONNECT en `OnHeaders`, sí recibe `OnEnd`. En ambos casos, el servidor descarta los datos de sesión recibidos por adelantado y el cliente puede leer el cuerpo de la respuesta HTTP en `OnData`.

Una vez aceptada la solicitud CONNECT, `OnSession` recibe una sesión que ya se puede usar aunque `GET /ready` siga pendiente.

Los datagramas son útiles para las lecturas en tiempo real cuando una nueva muestra puede suplir la pérdida de la anterior. `s.Datagram` hace un solo intento de envío y copia los datos si los acepta. Así, `OnDatagram` puede devolver directamente los bytes recibidos.

### Enviar una medición por un flujo

Para transmitir la primera lectura completa, abre un [flujo de solo envío](agents/webtransport.md#streams-and-datagrams) y marca el final de la lectura con FIN. El eco de datagramas sigue activo.

Añade este bloque en `main` justo antes de `err = serve(ctx, cfg)`. Así, ambos callbacks ya estarán registrados cuando `b.Prepare` copie el manejador.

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

Si `s.Open(true)` devuelve `iox.ErrWouldBlock`, `sendReading` devuelve el control al bucle de eventos. `OnStreamAvailable` vuelve a llamar a esta función cuando `uni` es verdadero. Ante otros errores de apertura, el ejemplo omite esa lectura. Para recibir una respuesta por el mismo flujo, abre uno bidireccional con `s.Open(false)`.

Si `stream.Send` devuelve `nil`, mantén `reading` intacto hasta que termine `done`. Si el envío tiene éxito, `done` llama a `Finish` para poner FIN en la cola de ese flujo. La sesión sigue abierta. Si falla el envío o el cierre del flujo, el ejemplo llama a `Reset(1)`.

En el otro extremo, `OnStream` identifica el flujo entrante. Reúne sus bytes en `webtransport.Handler.OnData`. Un solo envío puede dar lugar a varios callbacks. Cuando `OnEnd` indique que la recepción terminó correctamente, la lectura completa debe ser `temp_c=21.5\n`.

### Cerrar un flujo o una sesión

En un flujo bidireccional, `Reset` termina el envío y `Stop` interrumpe la entrega de datos recibidos. Por ejemplo, si `Reset(31)` y `Stop(32)` tienen éxito, el callback del envío pendiente se ejecuta una sola vez con el número de bytes aceptados y `webtransport.ResetError(31)`. `OnEnd` recibe `webtransport.ResetError(32)`. Ambos resultados se conservan aunque la conexión se cierre antes de que se ejecuten los callbacks.

Si `Reset` tiene éxito, los nuevos envíos y las llamadas posteriores a `Reset` devuelven `zh3.ErrClosed`. Si `Session.Close` tiene éxito, ya no se pueden abrir flujos ni enviar datagramas a través de la sesión o del intercambio CONNECT asociado.

## Comprobar la disponibilidad de forma asíncrona

Hasta ahora, `handleHeaders` responde de inmediato a `GET /ready`. Para [comprobar primero la capacidad del servicio](agents/ready.md), devuelve el control al bucle de eventos mientras se realiza la comprobación. Así podrá seguir enviando lecturas.

Si la comprobación se realiza en el mismo proceso, crea un [par de extremos](https://pkg.go.dev/code.hybscloud.com/sess) con `ep, checker := sess.New()`. El verificador envía el resultado por `checker` y el manejador lo recibe por `ep`. Mantén una sola comprobación pendiente por par.

En la rama de `OnHeaders` que atiende `GET /ready`, [prepara la recepción](https://pkg.go.dev/code.hybscloud.com/takt) e intenta leer el resultado una vez. Si aún no ha llegado, `pending` conserva el [punto de reanudación](https://pkg.go.dev/code.hybscloud.com/kont).

```go
receive := kont.ExprPerform(sess.Recv[bool]{})
_, pending := takt.Step(receive)
available, next, err := sess.Advance(ep, pending)
```

- Si `err` es [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), `next` es el mismo `pending` que pasaste a la llamada. Guárdalo junto con `x` y `ep` y sal del manejador sin llamar a `x.Headers`. Cuando `sess.Send[bool]` tenga éxito en `checker`, avisa al bucle de urex y vuelve a llamar allí a `sess.Advance(ep, pending)`.
- Si `err` es `nil`, la recepción ha terminado. `available` contiene el resultado y `next` es `nil`.

El cliente puede terminar de enviar la solicitud mientras la comprobación sigue pendiente. En el servidor, `OnEnd(x, nil)` indica que se ha recibido toda la solicitud. Todavía puedes enviar la respuesta.

Si abandonas la comprobación, llama a `pending.Discard()` en el bucle de eventos. Esto solo pone fin a la espera local. Si el intercambio sigue abierto y aún no has puesto en cola las cabeceras de la respuesta final, envía `503` con `finish` como callback de `x.Headers` o llama a `x.Cancel()`. Consume cualquier resultado tardío antes de reutilizar el par.

Un resultado positivo puede llegar después de que el servicio haya dejado de aceptar trabajo. Actualiza el [estado de disponibilidad](https://pkg.go.dev/code.hybscloud.com/tempo) con `state = state.Step(event)` tanto al recibir el resultado como al dejar de aceptar trabajo. Define `state.Observe()` de modo que solo devuelva verdadero si la comprobación fue positiva y el servicio sigue aceptando trabajo.

## Enviar una respuesta mientras siga siendo válida

Cuando termine la comprobación, usa `state.Observe()` para elegir el código de estado antes de llamar a `x.Headers`.

- Si devuelve falso, envía `503` y pasa `finish` como callback para terminar la respuesta sin cuerpo.
- Si devuelve verdadero, envía `200`. Crea `r := &reply{x: x}` y pasa `r.sendReady` a `x.Headers` en lugar de `sendReady`.

Una vez que `zh3` acepta las cabeceras, el código de estado es definitivo. Para la respuesta `200`, `SendWhen` permite interrumpir el envío de los bytes restantes si el servicio deja de aceptar trabajo. Conserva `r` junto con la solicitud y llama a `r.invalidate()` en el bucle de eventos de urex si esto ocurre.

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

`r.sendReady` solo envía el cuerpo cuando la escritura de las cabeceras ha tenido éxito. Si `SendWhen` rechaza el envío, el ejemplo cancela el intercambio. Si devuelve `nil`, `zh3` se encarga de los reintentos. Mantén `ready` sin cambios hasta que termine `r.done` o, si no hay callback, hasta que se cierre la conexión.

Antes de cada intento de escritura, `SendWhen` evalúa la [condición](https://pkg.go.dev/code.hybscloud.com/cove) `current`. En este ejemplo, `r.invalidate()` activa `r.stale` y llama a `Recheck` para programar otra evaluación aunque no llegue ningún paquete. Si `current` consulta `state.Observe()` directamente, llama a `Recheck` cuando cambie ese estado.

Por ejemplo, supongamos que QUIC acepta los dos bytes de la cabecera de la trama DATA, luego acepta `re` y devuelve `(2, iox.ErrWouldBlock)` a `zh3`. Solo queda `ady`. El callback de resultado se ejecuta una vez y cuenta únicamente los bytes del cuerpo.

| Siguiente evento | Callback de resultado | Acción del servidor |
| --- | --- | --- |
| QUIC acepta `ady`. | `r.done(x, 5, nil)` | Registrar 5 y poner FIN en la cola. |
| El resultado ya no es válido en el siguiente intento. | `r.done(x, 2, zh3.RequestCancelled)` | Registrar 2 y detener el envío. |
| Vence primero el plazo fijado con `x.SetDeadline`. | `r.done(x, 2, context.DeadlineExceeded)` | Registrar 2 y detener el envío. |

El recuento mide el progreso local. El cliente de prueba comprueba el código de estado en `OnHeaders` y reúne los bytes del cuerpo en `OnData`. Solo indica que el servicio está disponible si `OnEnd` termina sin errores y el cuerpo completo es `ready`. Recibir un `200` seguido de `re` y un reinicio del flujo no basta.

La [prueba de escritura condicional](lifetime_linux_test.go) detiene una escritura simulada después de `re` y luego la reanuda o revoca el permiso. La [prueba de progreso](internal/wire/progress_test.go) comprueba los recuentos de bytes de la trama y del cuerpo en cada punto de corte. Puedes ejecutar ambas sin abrir un socket.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

`TestGuardedReady` también comprueba que `sess.Advance` conserva la recepción pendiente mientras la cola está vacía. Esa misma operación se completa cuando el emisor envía un valor.

## Reintentar una operación bloqueada

El valor que devuelve `SendWhen` indica a quién le corresponde reintentar el envío.

- Si devuelve `nil`, `zh3` se encarga de la escritura pendiente. Si la condición se sigue cumpliendo al reanudar la escritura, `zh3` solo envía `ady`.
- Si devuelve `iox.ErrWouldBlock`, hay un comando anterior pendiente. La nueva llamada no conserva los datos ni programa un callback. Vuelve a enviar `ready` completo cuando el comando anterior termine con éxito.

Cada operación tiene su propia señal para reintentarla. Una notificación no reserva capacidad.

| Operación | Cuándo reintentar |
| --- | --- |
| `Conn.Request` | Llama a `Conn.WaitRequest(fn)`. Si el error devuelto es `nil`, reintenta de inmediato. Si es `iox.ErrWouldBlock`, reintenta cuando `fn` reciba `nil`. |
| `Exchange.Send`, `Exchange.SendWhen`, `Stream.Send` | Cuando el callback del comando anterior indique que se completó con éxito. |
| `Session.Open` | En `OnStreamAvailable`, con el mismo valor de `uni`. |
| `Session.Drain`, `Session.Close` | En `OnControlReady` de la sesión. |
| `Conn.GoAway`, `Exchange.SetPriority` | En `OnControlReady` de la conexión. |
| `Exchange.Datagram`, `Session.Datagram` | Puedes reutilizar el búfer de inmediato. No se ejecutará ningún callback. La aplicación decide si vuelve a intentarlo. |

Para iniciar una conexión saliente, pasa el objeto `Opening` a `b.Dial`. Si falla `b.Accept` o `b.Dial`, reutiliza el mismo `Opening` o libéralo con `Opening.Close`.

Cuando se pueden abrir tanto una solicitud como un flujo de WebTransport, `zh3` [notifica a quienes esperan por orden de registro](wake_linux_test.go). Si varias llamadas a `Session.Open` con el mismo valor de `uni` se bloquean, comparten una sola espera y conservan la posición inicial.

Los campos y datos recibidos solo son válidos durante el callback. Copia lo que necesites conservar. En `OnData`, devuelve el número de bytes consumidos. Si devuelves menos de los recibidos, se pausa la entrega de datos en ese flujo. Llama a `Resume` en el bucle de eventos cuando puedas aceptar más datos.

## Atender a varios clientes

En el ejemplo, el bucle de eventos se detiene al cerrarse la única conexión. Para atender a varios clientes, mantén activo el contexto de urex mientras se ejecute el servicio. Gestiona los fallos de apertura en `OnOpen` y libera los recursos de cada conexión en `OnClose` sin cancelar el contexto compartido.

Por ejemplo, `zh3.Options{Connections: 2, Streams: 2}` admite hasta dos conexiones en total, entre pendientes y establecidas. Para cada nuevo cliente, llama a `b.Prepare(cfg)` y pasa el objeto obtenido a `b.Accept(opening)`.

Incluso después de que termine `OnClose`, QUIC puede mantener ocupado un espacio durante el cierre o el drenaje de la conexión. Si `b.Accept` devuelve `iox.ErrWouldBlock`, no recibirás un aviso cuando se libere un espacio. Conserva `opening` y [programa un nuevo intento](agents/connection.md#retry-a-blocked-opening) para más tarde en el bucle de eventos de urex. Si decides no volver a intentarlo, llama a `opening.Close()`.

En cada conexión, `GET /ready` y CONNECT pueden agotar el cupo de dos solicitudes HTTP simultáneas. El servidor aún puede abrir hasta dos flujos de WebTransport si los límites QUIC del otro extremo lo permiten. Los flujos de solo envío y los bidireccionales comparten ese límite independiente.

Para [cerrar una conexión de forma gradual](agents/connection.md#drain-before-closing), usa `Conn.GoAway` para limitar las nuevas solicitudes HTTP y `Session.Drain` para pedir al otro extremo que vaya finalizando la sesión. Llama a `Conn.Close` cuando termine el trabajo pendiente.

## Protocolos admitidos

HTTP/3 usa QPACK estático y limita cada sección de campos decodificada a 8 KiB. Las prioridades de las solicitudes son opcionales.

CONNECT ordinario solo transporta datos del flujo. Para usar CONNECT extendido, activa `Config.ExtendedConnect` en ambos extremos. Activa `Config.Datagrams` para negociar tramas DATAGRAM de QUIC. Al configurar WebTransport se activan ambas opciones.

Las cápsulas DATAGRAM viajan por el flujo CONNECT incluso si `Config.Datagrams` está desactivado. `zh3` admite datagramas HTTP para `connect-udp`, `connect-ip` y WebTransport una vez negociado. Indica en `Config.DatagramProtocols` los demás protocolos de CONNECT extendido que los admiten.

Para `connect-udp` y `connect-ip`, responde desde `OnHeaders` en el servidor antes de esperar datos del túnel. `OnCapsule` recibe fragmentos de la carga útil. Si se omite, `OnData` recibe los bytes codificados. En ambos casos se aplican las mismas restricciones sobre los campos y los códigos de estado HTTP.

WebTransport sigue el [borrador 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). QPACK dinámico, el envío proactivo del servidor y el uso de varias sesiones de WebTransport por conexión están deshabilitados.

[Guía de uso](AGENTS.md) · [Mediciones](benchmarks.md) · [MIT](LICENSE)
