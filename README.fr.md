# zh3

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/zh3.svg)](https://pkg.go.dev/code.hybscloud.com/zh3)
[![CI](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/ci.yml)
[![Benchmarks](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/zh3/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/zh3/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/zh3)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

## Présentation

`zh3` implémente HTTP/3 et WebTransport en Go pur pour les clients et serveurs Linux. Une même connexion QUIC peut transporter plusieurs requêtes HTTP simultanées et une session WebTransport.

Un client peut par exemple envoyer `GET /ready` tout en ouvrant une session pour recevoir des mises à jour en temps réel. Il peut utiliser cette session dès l’appel à `OnSession`, même si la réponse HTTP est encore en cours de réception.

[zqic](https://pkg.go.dev/code.hybscloud.com/zqic) assure le transport QUIC. Une seule boucle d’événements [urex](https://pkg.go.dev/code.hybscloud.com/urex) gère les entrées et sorties UDP via `io_uring` et exécute les fonctions de rappel de l’application. Limitez la durée de chaque rappel pour que les autres flux puissent avancer.

## Installation

Utilisez Go 1.27 ou une version ultérieure et Linux 6.18 ou une version ultérieure, avec `io_uring` activé. Sur arm64, la compilation par défaut nécessite FEAT_LSE2. Si le mode FIPS 140 de Go est activé, [`Binding.Prepare`](agents/connection.md) renvoie une erreur.

Pour ajouter zh3 à votre propre module Go, exécutez `go get code.hybscloud.com/zh3`. Si vous avez déjà cloné le dépôt, vous pouvez passer directement à l’exemple suivant.

## Exécuter le client et le serveur ensemble

Exécutez l’[exemple en boucle locale](examples/loopback/main_linux.go) depuis la racine du dépôt. Il démarre le client et le serveur sur un même socket UDP et génère un certificat TLS temporaire.

```sh
GOWORK=off go run ./examples/loopback
```

Le client envoie `GET /ready` et ouvre une session WebTransport sur `/session`. Lorsque les deux opérations ont réussi, le programme affiche les deux lignes suivantes et se termine.

```text
GET /ready 200 ready
WebTransport session established
```

Le client vérifie le statut HTTP dans `OnHeaders` et rassemble les données du corps dans `OnData`. Lorsque `OnEnd` signale la fin de la réception sans erreur, le client vérifie que le corps vaut exactement `ready`. La session peut s’ouvrir avant ou après cette vérification.

## Démarrer un serveur WebTransport

Pour vous connecter depuis un processus distinct, lancez le même exemple avec un certificat et sa clé privée. Pour un essai en local, utilisez OpenSSL 3 afin de créer dans un répertoire temporaire un certificat pour `loopback.test` valable un jour. La dernière commande affiche le chemin du certificat à utiliser pour configurer le client.

```sh
demo=$(mktemp -d) &&
openssl req -x509 -newkey ed25519 -noenc -days 1 \
  -subj /CN=loopback.test -addext 'subjectAltName=DNS:loopback.test' \
  -keyout "$demo/key.pem" -out "$demo/cert.pem" &&
printf '%s\n' "$demo/cert.pem"
```

Dans le même terminal, démarrez le serveur depuis la racine du dépôt. Si vous disposez déjà d’un certificat pour `loopback.test`, indiquez vos propres fichiers avec `-cert` et `-key`.

```sh
GOWORK=off go run ./examples/loopback -cert "$demo/cert.pem" -key "$demo/key.pem"
```

Le serveur affiche son adresse UDP et attend une seule connexion. Il s’arrête à la fermeture de la connexion ou au bout d’une minute.

```text
Listening on 127.0.0.1:4433
```

Utilisez un client compatible avec le brouillon 17 de WebTransport et configurez-le pour qu’il fasse confiance au certificat. Connectez-vous à `127.0.0.1:4433` avec `loopback.test` comme nom de serveur TLS et ouvrez une session sur `/session` avec l’en-tête `Origin: https://loopback.test`. Par exemple, envoyez un datagramme contenant `ping`. Le serveur tente une seule fois de renvoyer chaque datagramme.

## Intégrer zh3 à urex

Dans cet exemple, `serve(ctx, cfg)` lie un socket UDP à une adresse locale pour QUIC et démarre la boucle d’événements d’urex.

1. Avant de créer le runtime, appliquez `b.Middleware()` avec `urex.Apply` pour enregistrer à la fois QUIC et HTTP/3.
2. Ouvrez le socket avec `sock.ListenUDP4`. Si `b.BindFD` réussit, le runtime prend en charge le socket et le ferme à l’arrêt.
3. Préparez une négociation avec `b.Prepare(cfg)`. En cas de succès, `b.Accept(opening)` transfère les ressources à `zh3` et rend la main sans attendre la connexion d’un client.
4. Appelez `rt.Run(ctx)` pour démarrer urex et exécuter la boucle d’événements dans la goroutine appelante.

<details>
<summary>Afficher le code complet du serveur en Go</summary>

Enregistrez le programme sous le nom `main.go` dans le répertoire temporaire qui contient le certificat. Le petit anneau et les 256 Kio de tampons enregistrés limitent la quantité de mémoire verrouillée.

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

Une fois le premier serveur arrêté, exécutez votre copie depuis la racine du dépôt dans le même terminal.

```sh
GOWORK=off go run "$demo/main.go" -cert "$demo/cert.pem" -key "$demo/key.pem"
```

</details>

Si la connexion échoue, `OnOpen` annule le contexte. Si elle est établie, `OnClose` annule le contexte à sa fermeture. Évitez toute opération bloquante dans les fonctions de rappel pour que la boucle puisse continuer à traiter les entrées et sorties.

Pour WebTransport, `Allow` vérifie le chemin et l’origine avant que `OnHeaders` ne reçoive la requête CONNECT. Le serveur répond `200` et garde le flux ouvert. Pour `GET /ready`, `sendReady` envoie le corps après les en-têtes, puis `finish` met FIN en file d’attente. Les autres requêtes transmises à ce gestionnaire reçoivent une réponse `404`.

## Envoyer une réponse tant qu’elle reste valide

Supposons que le service cesse d’accepter des requêtes après la mise en file d’attente des en-têtes de la réponse `200`. Vous ne pouvez plus répondre `503`, mais vous pouvez encore interrompre l’envoi des octets restants de `ready`. Utilisez `SendWhen` pour vérifier la disponibilité du service avant chaque tentative d’écriture.

Dans la branche de `handleHeaders` qui traite `GET /ready`, créez `r := &reply{x: x}` puis affectez `status, done = "200", r.sendReady`. Conservez `r` avec le contrôle de disponibilité de cette requête. Si le résultat perd sa validité, appelez `r.invalidate()` dans la boucle d’événements d’urex.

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

`r.sendReady` ne soumet le corps qu’après l’écriture des en-têtes. Dans cet exemple, si `SendWhen` refuse l’envoi, le serveur annule l’échange. Si l’appel renvoie `nil`, zh3 se charge des nouvelles tentatives. Conservez `ready` intact jusqu’au retour de `r.done` ou, en l’absence de rappel, jusqu’à la fermeture de la connexion.

La condition [cove](https://pkg.go.dev/code.hybscloud.com/cove) consulte `r.stale` avant chaque tentative. Tant que l’envoi est en cours, `Recheck` programme une nouvelle vérification même si aucun paquet n’arrive.

Par exemple, QUIC accepte les deux octets de l’en-tête de la trame DATA, puis les deux octets `re` et renvoie `(2, iox.ErrWouldBlock)` à zh3. Il ne reste que `ady` à écrire. La fonction de rappel du serveur reçoit une seule fois le nombre total d’octets du corps acceptés localement.

| Événement suivant | Appel de la fonction de rappel | Action du serveur |
| --- | --- | --- |
| QUIC accepte `ady`. | `r.done(x, 5, nil)` | Enregistrer 5 et mettre FIN en file d’attente. |
| Le résultat est périmé à la tentative suivante. | `r.done(x, 2, zh3.RequestCancelled)` | Enregistrer 2 et arrêter l’envoi. |
| L’échéance fixée par `x.SetDeadline` arrive en premier. | `r.done(x, 2, context.DeadlineExceeded)` | Enregistrer 2 et arrêter l’envoi. |

Le client a besoin du corps complet. Si le flux est réinitialisé après réception de `re` seulement, le statut `200` reçu auparavant ne suffit pas à confirmer la disponibilité du service.

Le [test d’écriture conditionnelle](lifetime_linux_test.go) suspend une écriture simulée après `re`, puis la reprend ou révoque l’autorisation. Le [test de progression](internal/wire/progress_test.go) vérifie le nombre d’octets de la trame et du corps à chaque point de coupure. Vous pouvez exécuter ces deux tests sans ouvrir de socket.

```sh
GOWORK=off go test -count=1 -run '^Test(GuardedReady|Progress)$' . ./internal/wire
```

Ces tests utilisent [tempo](https://pkg.go.dev/code.hybscloud.com/tempo) pour compter les octets et [takt](https://pkg.go.dev/code.hybscloud.com/takt) pour faire avancer une opération suspendue avec [kont](https://pkg.go.dev/code.hybscloud.com/kont). Une opération de réception distincte avec [sess](https://pkg.go.dev/code.hybscloud.com/sess) montre pourquoi le destinataire peut encore être en attente après un envoi réussi. Consultez le [guide des réponses conditionnelles](agents/ready.md).

## Réessayer une opération bloquée

Si l’appel à `SendWhen` lui-même renvoie [`iox.ErrWouldBlock`](https://pkg.go.dev/code.hybscloud.com/iox#ErrWouldBlock), une commande précédente est encore en cours. L’appel refusé ne conserve aucune donnée et ne déclenche aucun rappel. Réessayez d’envoyer le corps entier dès que la commande précédente aboutit. Une notification de disponibilité ne réserve aucune capacité.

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

Les champs et les données reçus ne sont valides que pendant le rappel. Copiez ce que vous souhaitez conserver. Dans `OnData`, renvoyez le nombre d’octets consommés. Si ce nombre est inférieur à la taille des données reçues, la livraison des données sur ce flux est suspendue jusqu’à l’appel de `Resume`.

## Sessions WebTransport

Dans l’exemple en boucle locale, le client envoie GET dans `OnOpen`. Il attend que `OnSettings` confirme `Connect`, `Datagram` et `WebTransport` avant d’envoyer la requête CONNECT étendue.

L’exemple configure un [gestionnaire WebTransport](webtransport/session.go) à chaque extrémité. Le serveur vérifie le chemin `/session` et l’en-tête `Origin` dans `Allow`, puis accepte CONNECT dans `OnHeaders` avec une réponse `200` sans `Content-Type` ni `Content-Length`.

Si `Allow` n’est pas défini ou renvoie `false`, `zh3` répond par `403` sans appeler `OnHeaders` ni `OnEnd` sur le serveur. Si le serveur refuse CONNECT dans `OnHeaders`, `OnEnd` est tout de même appelé. Dans les deux cas, le serveur ignore les données de session reçues à l’avance et le client peut lire le corps de la réponse HTTP dans `OnData`.

Une fois la requête CONNECT acceptée, utilisez la session transmise à `OnSession`. Appelez `Open(false)` pour ouvrir un flux bidirectionnel ou `Open(true)` pour ouvrir un flux réservé à l’envoi. Chaque datagramme fait l’objet d’une seule tentative d’envoi, sans garantie de livraison. Vous pouvez réutiliser le tampon dès le retour de l’appel.

`OnDatagram` peut transmettre directement les octets reçus à `s.Datagram` car, si l’envoi est accepté, les données sont copiées avant le retour de l’appel.

Sur un flux bidirectionnel, `Reset` met fin à l’envoi et `Stop` interrompt la livraison des données reçues. Par exemple, si `Reset(31)` et `Stop(32)` réussissent, la fonction de rappel de l’envoi en cours est appelée une seule fois avec le nombre d’octets acceptés et `webtransport.ResetError(31)`. `OnEnd` reçoit `webtransport.ResetError(32)`. Ces résultats sont préservés même si la connexion se ferme avant l’exécution des rappels.

Une fois `Reset` réussi, tout nouvel envoi ou appel à `Reset` renvoie `zh3.ErrClosed`. Dès que `Session.Close` réussit, vous ne pouvez plus ouvrir de flux dans la session ni envoyer de datagrammes via la session ou l’échange CONNECT associé.

## Protocoles pris en charge

HTTP/3 utilise QPACK statique et limite chaque section de champs décodée à 8 Kio. Les priorités des requêtes sont facultatives.

Un tunnel CONNECT classique transporte uniquement les données du flux. Pour utiliser CONNECT étendu, activez `Config.ExtendedConnect` aux deux extrémités. Activez `Config.Datagrams` pour négocier les trames DATAGRAM de QUIC. La configuration de WebTransport active ces deux options.

Les capsules DATAGRAM empruntent le flux CONNECT même si `Config.Datagrams` est désactivé. `zh3` prend en charge les datagrammes HTTP pour `connect-udp`, `connect-ip` et WebTransport après négociation. Indiquez dans `Config.DatagramProtocols` les autres protocoles CONNECT étendu qui les prennent en charge.

Pour `connect-udp` et `connect-ip`, répondez dans `OnHeaders` côté serveur avant d’attendre les données du tunnel. `OnCapsule` reçoit les fragments de la charge utile. En son absence, `OnData` reçoit les octets encodés. Les mêmes restrictions sur les champs et les codes d’état HTTP s’appliquent dans les deux cas.

WebTransport cible le [brouillon 17](https://www.ietf.org/archive/id/draft-ietf-webtrans-http3-17.html). QPACK dynamique, le push serveur et la prise en charge de plusieurs sessions WebTransport par connexion sont désactivés.

[Guide d’utilisation](AGENTS.md) · [Mesures](benchmarks.md) · [MIT](LICENSE)
