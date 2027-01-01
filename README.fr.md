# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

HTTP/3 et WebTransport en Go pur, avec `io_uring` sous Linux.

## Présentation

`zh3` est une bibliothèque Go pour HTTP/3 et WebTransport. Une même connexion QUIC peut prendre en charge plusieurs requêtes HTTP simultanées et une session WebTransport.

Une seule boucle d’événements [urex](https://pkg.go.dev/code.hybscloud.com/urex) exécute les gestionnaires et pilote le transport [zqic](https://pkg.go.dev/code.hybscloud.com/zqic) sous Linux. Elle utilise `io_uring` pour les entrées et sorties UDP. Si QUIC n’accepte qu’une partie du corps de la réponse, `zh3` enregistre le nombre d’octets acceptés et reprend l’écriture au premier octet restant.

Par exemple, un service de supervision peut continuer à transmettre des mesures de température via WebTransport pendant qu’il vérifie sa capacité à accepter de nouvelles tâches. Le gestionnaire de `GET /ready` lance la vérification et rend la main à la boucle. Dès que le résultat arrive, le service met la réponse HTTP/3 en file d’attente sur cette même boucle.

## Installation

Utilisez Go 1.27 ou une version ultérieure et Linux 6.18 ou une version ultérieure, avec `io_uring` activé. Sur arm64, la compilation par défaut nécessite FEAT_LSE2. Si le mode FIPS 140 de Go est activé, [`Binding.Prepare`](agents/connection.md) renvoie une erreur.

Pour ajouter `zh3` à votre module Go, exécutez `go get code.hybscloud.com/zh3`. Pour essayer les exemples, clonez le [dépôt `zh3`](https://github.com/hayabusa-cloud/zh3) et lancez les commandes ci-dessous depuis sa racine.

## Tester le serveur en local

L’[exemple en boucle locale](examples/loopback/main_linux.go) génère un certificat TLS temporaire et lance un serveur et un client de test qui partagent un même socket UDP. Il vérifie la réponse à `GET /ready` et l’établissement d’une session WebTransport sur `/session`.

```sh
GOWORK=off go run ./examples/loopback
```

La réponse à GET peut arriver avant ou après l’établissement de la session. Dès que les deux opérations ont réussi, le programme affiche les lignes suivantes et se termine.

```text
GET /ready 200 ready
WebTransport session established
```

Le client envoie GET dès que `OnOpen` confirme l’ouverture de la connexion. Pour ouvrir la session WebTransport, il attend que `OnSettings` confirme `Connect`, `Datagram` et `WebTransport` avant d’envoyer une requête CONNECT étendue.

## Démarrer un serveur WebTransport

Si vous lui fournissez un certificat et une clé privée, le même programme lance uniquement le serveur. Pour un test local, utilisez OpenSSL 3 afin de créer dans un répertoire temporaire un certificat valable un jour pour `loopback.test`. La dernière commande affiche le chemin du certificat.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

Si vous disposez déjà d’un certificat ECDSA ou Ed25519 pour `loopback.test`, exécutez uniquement `demo=$(mktemp -d)` pour créer le répertoire de l’exemple. Dans les deux commandes de démarrage, indiquez les chemins de vos fichiers avec `-cert` et `-key`.

Démarrez le serveur dans le même shell.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

Le serveur affiche son adresse UDP et attend une seule connexion. Il s’arrête à la fermeture de la connexion ou au bout d’une minute.

```text
Listening on 127.0.0.1:4433
```

Pour tester l’écho, utilisez un client compatible avec le brouillon 17 de WebTransport et configuré pour faire confiance au certificat. Connectez-vous à `127.0.0.1:4433` avec `loopback.test` comme nom de serveur TLS. Ouvrez une session sur `/session` avec l’en-tête `Origin: https://loopback.test` et envoyez un datagramme contenant `ping`. Le serveur tente une seule fois de le renvoyer.

## Intégrer zh3 à urex

Pour traiter les deux routes dans votre application, regroupez leurs gestionnaires dans une même configuration `zh3.Config`. La fonction `serve(ctx, cfg)` ci-dessous utilise `zh3.Binding` pour intégrer HTTP/3 et QUIC à la boucle d’événements urex.

1. Créez la liaison avec `zh3.NewBinding`. Appliquez `b.Middleware()` avec `urex.Apply` avant d’appeler `urex.NewRuntime`.
2. Associez un socket UDP à une adresse locale avec `sock.ListenUDP4`. Si `b.BindFD` réussit, le runtime prend en charge le socket et le ferme à l’arrêt.
3. Préparez une négociation avec `b.Prepare(cfg)`. En cas de succès, `b.Accept(opening)` transfère les ressources à `zh3` et rend la main sans attendre la connexion d’un client.
4. Appelez `rt.Run(ctx)` pour démarrer la boucle d’événements dans la goroutine appelante.

<details>
<summary>Afficher le code complet du serveur en Go</summary>

Enregistrez le programme sous le nom `main.go` dans le répertoire `$demo`. Le petit anneau et les 256 Kio de tampons enregistrés limitent la quantité de mémoire verrouillée.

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

Une fois le premier serveur arrêté, exécutez votre copie depuis la racine du dépôt dans le même terminal.

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

Le serveur annule le contexte dans `OnOpen` si la négociation échoue ou dans `OnClose` à la fermeture de la connexion. À la sortie de la boucle, `rt.Run(ctx)` arrête le runtime. L’appel différé à `rt.Shutdown()` couvre aussi les échecs d’initialisation. Si l’arrêt renvoie `urex.ErrDrainTimeout`, [réessayez dans la même goroutine](agents/connection.md#drain-before-closing).

Chaque requête dispose de son propre `zh3.Exchange`. Pour `GET /ready`, `handleHeaders` passe `sendReady` à `x.Headers`. Une fois les en-têtes écrits, `sendReady` appelle `x.Send` avec le corps et la fonction de rappel suivante, `finish`. Lorsque QUIC accepte le corps, `finish` met FIN en file d’attente pour marquer la fin de la réponse.

## Sessions WebTransport

Sur `/session`, le serveur garde le flux CONNECT ouvert pendant toute la session. Le [gestionnaire WebTransport](webtransport/session.go) vérifie le chemin et l’en-tête `Origin` dans `Allow`. Si la requête est autorisée, `OnHeaders` accepte CONNECT en renvoyant une réponse `200` sans `Content-Type` ni `Content-Length`. Les autres requêtes transmises à `handleHeaders` reçoivent une réponse `404`.

Si `Allow` n’est pas défini ou renvoie `false`, `zh3` répond par `403` sans appeler `OnHeaders` ni `OnEnd` sur le serveur. Si le serveur refuse CONNECT dans `OnHeaders`, `OnEnd` est tout de même appelé. Dans les deux cas, le serveur ignore les données de session reçues à l’avance et le client peut lire le corps de la réponse HTTP dans `OnData`.

Dès que CONNECT aboutit, `OnSession` reçoit une session immédiatement utilisable, même si `GET /ready` est encore en attente.

Les datagrammes conviennent aux mesures en temps réel lorsqu’une mesure perdue peut être remplacée par la suivante. `s.Datagram` tente un seul envoi et copie les données en cas de succès. `OnDatagram` peut donc renvoyer directement les octets reçus.

### Envoyer une mesure sur un flux

Pour transmettre la première mesure dans son intégralité, ouvrez un [flux réservé à l’envoi](agents/webtransport.md#streams-and-datagrams) et marquez la fin de la mesure avec FIN. L’écho des datagrammes reste actif.

Ajoutez ce bloc dans `main` juste avant `err = serve(ctx, cfg)`. Les deux fonctions de rappel seront ainsi en place lorsque `b.Prepare` copiera le gestionnaire.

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

Si `s.Open(true)` renvoie `iox.ErrWouldBlock`, `sendReading` rend la main à la boucle d’événements. `OnStreamAvailable` rappelle cette fonction quand `uni` vaut vrai. Toute autre erreur d’ouverture entraîne l’abandon de cette mesure. Pour recevoir une réponse sur le même flux, ouvrez un flux bidirectionnel avec `s.Open(false)`.

Si `stream.Send` renvoie `nil`, conservez le contenu de `reading` intact jusqu’au retour de `done`. En cas de succès, `done` appelle `Finish` pour mettre FIN en file d’attente sur ce flux. La session reste ouverte. Si l’envoi ou la fermeture du flux échoue, l’exemple appelle `Reset(1)`.

Du côté du pair, `OnStream` identifie le flux entrant. Recueillez ses octets dans `webtransport.Handler.OnData`. Un seul envoi peut donner lieu à plusieurs rappels. Lorsque `OnEnd` signale la fin de la réception sans erreur, la mesure complète doit être `temp_c=21.5\n`.

### Fermer un flux ou une session

Sur un flux bidirectionnel, `Reset` met fin à l’envoi et `Stop` interrompt la livraison des données reçues. Par exemple, si `Reset(31)` et `Stop(32)` réussissent, la fonction de rappel de l’envoi en cours est appelée une seule fois avec le nombre d’octets acceptés et `webtransport.ResetError(31)`. `OnEnd` reçoit `webtransport.ResetError(32)`. Ces résultats sont préservés même si la connexion se ferme avant l’exécution des rappels.

Une fois `Reset` réussi, tout nouvel envoi ou appel à `Reset` renvoie `zh3.ErrClosed`. Dès que `Session.Close` réussit, vous ne pouvez plus ouvrir de flux dans la session ni envoyer de datagrammes via la session ou l’échange CONNECT associé.

## Vérifier la disponibilité de façon asynchrone

Jusqu’ici, `handleHeaders` répond immédiatement à `GET /ready`. Pour [vérifier d’abord la capacité du service](agents/ready.md), rendez la main à la boucle d’événements pendant la vérification. Elle pourra ainsi continuer à envoyer des mesures.

Pour une vérification au sein du même processus, créez une [paire de points de terminaison](https://pkg.go.dev/code.hybscloud.com/sess) avec `ep, checker := sess.New()`. Le vérificateur envoie le résultat sur `checker` et le gestionnaire le reçoit sur `ep`. Limitez chaque paire à une seule vérification en cours.

Dans la branche de `OnHeaders` qui traite `GET /ready`, [préparez la réception](https://pkg.go.dev/code.hybscloud.com/takt) et tentez de lire le résultat une fois. S’il n’est pas encore arrivé, `pending` conserve le [point de reprise](https://pkg.go.dev/code.hybscloud.com/kont).

```go
receive := kont.ExprPerform(sess.Recv[bool]{})
_, pending := takt.Step(receive)
available, next, err := sess.Advance(ep, pending)
```

- Si `err` vaut [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), `next` désigne le même objet que `pending`. Conservez-le avec `x` et `ep`, puis quittez le gestionnaire sans appeler `x.Headers`. Relancez `sess.Advance(ep, pending)` dans la boucle d’événements urex. Lorsque `sess.Send[bool]` réussit sur `checker`, le résultat est disponible. [Programmez la nouvelle tentative](agents/ready.md#wait-for-a-local-check) séparément.
- Si `err` vaut `nil`, la réception est terminée. `available` contient le résultat et `next` vaut `nil`.

Le client peut finir d’envoyer la requête pendant la vérification. Côté serveur, `OnEnd(x, nil)` indique que la requête a été reçue en entier. Vous pouvez encore envoyer la réponse.

Si vous abandonnez la vérification, appelez `pending.Discard()` dans la boucle d’événements. Cet appel met fin uniquement à l’attente locale. Si l’échange est encore ouvert et que vous n’avez pas encore mis en file d’attente les en-têtes de la réponse finale, envoyez `503` en passant `finish` comme fonction de rappel à `x.Headers` ou appelez `x.Cancel()`. Consommez tout résultat tardif avant de réutiliser la paire.

La vérification peut être positive au moment où le service cesse d’accepter de nouvelles requêtes. Conservez l’[état de disponibilité](https://pkg.go.dev/code.hybscloud.com/tempo) de chaque requête pour qu’un résultat tardif ne signale pas à tort que le service est disponible.

## Envoyer une réponse tant qu’elle reste valide

Créez `r := &reply{x: x}` avant de lancer la vérification. Dans la boucle d’événements urex, appelez `r.checked(available)` dès que la réception réussit. Appelez `r.invalidate()` lorsque le service cesse d’accepter de nouvelles requêtes, même si la vérification est toujours en cours.

Chaque requête commence dans l’état `checking`. Un résultat positif permet d’envoyer `200`. Si le résultat est négatif ou si le service cesse d’accepter de nouvelles requêtes, cette requête passe définitivement à l’état `unavailable`. Si les en-têtes n’ont pas encore été soumis, le serveur répond `503` sans corps. Une fois que `zh3` accepte `200`, le code de statut est définitif et `SendWhen` permet d’interrompre l’envoi du reste du corps.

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

Après l’écriture des en-têtes de la réponse `200`, `r.sendReady` demande l’envoi du corps. Dans cet exemple, si `SendWhen` refuse l’envoi, le serveur annule l’échange. Si l’appel renvoie `nil`, le corps est en file d’attente. Conservez `ready` intact jusqu’au retour de `r.done` ou, en l’absence de rappel, jusqu’à la fermeture de la connexion.

`zh3` évalue la [condition](https://pkg.go.dev/code.hybscloud.com/cove) `current` avant la première écriture et chaque nouvelle tentative. Si la condition est fausse dès le premier essai, `zh3` annule l’échange et appelle `r.done(x, 0, zh3.RequestCancelled)`. `r.invalidate()` appelle `Recheck` pour que l’écriture en attente puisse détecter le changement sans attendre l’arrivée d’un paquet.

Supposons par exemple que QUIC accepte les deux octets de l’en-tête de la trame DATA, puis `re`, et renvoie `(2, iox.ErrWouldBlock)` à `zh3`. Il reste à envoyer `ady`. La fonction de rappel qui signale le résultat ne s’exécute qu’une fois. Seuls les octets du corps sont comptés.

| Événement suivant | Appel de la fonction de rappel | Action du serveur |
| --- | --- | --- |
| QUIC accepte `ady`. | `r.done(x, 5, nil)` | Enregistrer 5 et mettre FIN en file d’attente. |
| Le résultat est périmé à la tentative suivante. | `r.done(x, 2, zh3.RequestCancelled)` | Enregistrer 2 et arrêter l’envoi. |
| L’échéance fixée par `x.SetDeadline` arrive en premier. | `r.done(x, 2, context.DeadlineExceeded)` | Enregistrer 2 et arrêter l’envoi. |

Ce nombre d’octets mesure la progression locale. Le client de test vérifie le code de statut dans `OnHeaders` et rassemble les octets du corps dans `OnData`. Il ne signale la disponibilité du service que si `OnEnd` indique une réception sans erreur et que le corps complet vaut `ready`. Un `200` suivi de `re` et d’une réinitialisation du flux ne suffit pas.

Le [test d’écriture conditionnelle](lifetime_linux_test.go) vérifie qu’un résultat positif tardif ne rétablit pas la disponibilité. Il simule aussi une pause après `re` et vérifie les deux issues possibles, la fin de l’envoi et son annulation. Le [test de progression](internal/wire/progress_test.go) vérifie le nombre d’octets de la trame et du corps à chaque point de coupure. Vous pouvez exécuter ces deux tests sans ouvrir de socket.

```sh
GOWORK=off go test -count=1 -timeout=120s -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

## Réessayer une opération bloquée

La valeur renvoyée par `SendWhen` indique à qui revient la prochaine tentative.

- Si l’appel renvoie `nil`, `zh3` se charge des nouvelles tentatives. Dans l’exemple précédent, une fois que QUIC a accepté `re`, il reste à envoyer `ady` si la condition est toujours remplie.
- Si l’appel renvoie `iox.ErrWouldBlock`, une commande précédente est encore en cours. Le nouvel appel ne conserve aucune donnée et ne déclenche aucun rappel. Renvoyez `ready` en entier dès que la commande précédente aboutit.

Chaque opération a son propre signal de reprise. Une notification ne réserve aucune capacité.

| Opération | Quand réessayer |
| --- | --- |
| `Conn.Request` | Appelez `Conn.WaitRequest(fn)`. Si l’erreur renvoyée vaut `nil`, réessayez immédiatement. Si elle vaut `iox.ErrWouldBlock`, réessayez quand `fn` reçoit `nil`. |
| `Exchange.Send`, `Exchange.SendWhen`, `Stream.Send` | Quand la fonction de rappel de la commande précédente signale sa réussite. |
| `Session.Open` | Dans `OnStreamAvailable`, avec la même valeur de `uni`. |
| `Session.Drain`, `Session.Close` | Dans `OnControlReady` de la session. |
| `Conn.GoAway`, `Exchange.SetPriority` | Dans `OnControlReady` de la connexion. |
| `Exchange.Datagram`, `Session.Datagram` | Vous pouvez réutiliser le tampon immédiatement. Aucun rappel ne suivra. L’application décide s’il faut réessayer. |

Pour ouvrir une connexion sortante, passez l’objet `Opening` à `b.Dial`. En cas d’échec de `b.Accept` ou de `b.Dial`, réutilisez le même objet `Opening` ou libérez-le avec `Opening.Close`.

Lorsqu’une requête et un flux WebTransport peuvent tous deux être ouverts, `zh3` [notifie les appelants dans l’ordre d’inscription](wake_linux_test.go). Les appels bloqués à `Session.Open` avec la même valeur de `uni` partagent une seule inscription et conservent leur place initiale.

Les champs et les données reçus ne sont valides que pendant le rappel. Copiez ce que vous souhaitez conserver. Dans `OnData`, renvoyez le nombre d’octets consommés. Si ce nombre est inférieur à la taille des données reçues, la livraison des données sur ce flux est suspendue. Appelez `Resume` dans la boucle d’événements dès que vous pouvez en recevoir davantage.

## Servir plusieurs clients

Dans l’exemple, la boucle d’événements s’arrête à la fermeture de l’unique connexion. Pour servir plusieurs clients, gardez le contexte urex actif tant que le service fonctionne. Traitez les échecs d’ouverture dans `OnOpen` et libérez les ressources propres à chaque connexion dans `OnClose` sans annuler le contexte partagé.

Par exemple, `zh3.Options{Connections: 2, Streams: 2}` autorise au total deux connexions en attente ou établies. Pour chaque nouveau client, appelez `b.Prepare(cfg)` et passez l’objet obtenu à `b.Accept(opening)`.

Même après le retour de `OnClose`, QUIC peut encore occuper un emplacement pendant la fermeture ou le drainage de la connexion. Si `b.Accept` renvoie `iox.ErrWouldBlock`, vous ne recevrez aucune notification lorsqu’un emplacement se libérera. Conservez `opening` et [programmez une nouvelle tentative](agents/connection.md#retry-a-blocked-opening) dans la boucle d’événements urex après un court délai. Si vous renoncez, appelez `opening.Close()`.

Sur chaque connexion, `GET /ready` et CONNECT peuvent occuper les deux emplacements réservés aux requêtes HTTP. Le serveur peut encore ouvrir jusqu’à deux flux WebTransport si les limites QUIC du pair le permettent. Les flux réservés à l’envoi et les flux bidirectionnels se partagent ce quota distinct.

Pour [fermer progressivement une connexion](agents/connection.md#drain-before-closing), utilisez `Conn.GoAway` pour limiter les nouvelles requêtes HTTP et `Session.Drain` pour demander au pair de préparer la fin de la session. Appelez `Conn.Close` une fois les opérations en cours terminées.

## Protocoles pris en charge

HTTP/3 utilise QPACK statique et limite chaque section de champs décodée à 8 Kio. Les priorités des requêtes sont facultatives.

Un tunnel CONNECT classique transporte uniquement les données du flux. Pour utiliser CONNECT étendu, activez `Config.ExtendedConnect` aux deux extrémités. Activez `Config.Datagrams` pour négocier les trames DATAGRAM de QUIC. La configuration de WebTransport active ces deux options.

Les capsules DATAGRAM empruntent le flux CONNECT même si `Config.Datagrams` est désactivé. `zh3` prend en charge les datagrammes HTTP pour `connect-udp`, `connect-ip` et WebTransport après négociation. Indiquez dans `Config.DatagramProtocols` les autres protocoles CONNECT étendu qui les prennent en charge.

Pour `connect-udp` et `connect-ip`, répondez dans `OnHeaders` côté serveur avant d’attendre les données du tunnel. `OnCapsule` reçoit les fragments de la charge utile. En son absence, `OnData` reçoit les octets encodés. Les mêmes restrictions sur les champs et les codes d’état HTTP s’appliquent dans les deux cas.

WebTransport cible le [brouillon 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). QPACK dynamique, le push serveur et la prise en charge de plusieurs sessions WebTransport par connexion sont désactivés.

[Guide d’utilisation](AGENTS.md) · [Mesures](benchmarks.md) · [MIT](LICENSE)
