# fujinet-uci-relay

Lets FujiNet games and apps on the Commodore 64 Ultimate and Ultimate 64 reach HTTPS servers with no FujiNet: a small relay that takes the Ultimate's plain HTTP requests and fetches them over HTTPS.

The Ultimate's network target (the Ultimate Command Interface, UCI) has no TLS, but most FujiNet game servers are HTTPS only. A program built for the Ultimate sends its request to this relay with the full URL in the request line, as to a web proxy:

```
GET https://5card.carr-designs.com/state?table=ai2 HTTP/1.0
```

The relay fetches that URL and sends the reply back. It works out the server from the URL, so one relay serves every FujiNet game.

## Run it

Needs [Go](https://go.dev/dl/) (on a Mac: `brew install go`).

```
git clone https://github.com/sidchoudhuri/fujinet-uci-relay.git
cd fujinet-uci-relay
go run .
```

It prints the address to type on the C64, for example `192.168.2.20:8081`. On a Mac, allow incoming connections if asked.

On the C64 Ultimate, enter that address as the server (for 5 Card Stud: **S** on the startup screen).

## Options

```
-listen :8081        address and port to listen on
-allow host,host     more hosts to relay (each also allows the hosts under it)
-allow-any           relay to any host (only on a network you trust)
-timeout 10s         time allowed for each request
-version             print the version
```

Relayed by default: `carr-designs.com` (5 Card Stud, Fujitzee), `fujinet.online` (lobby), `8bitbattleship.com`, `chess.rogersm.net`, `api.open-notify.org` (ISS tracker), `apod.nasa.gov`. Anything else is refused, so the relay isn't an open proxy on your network.

GET, POST and HEAD are relayed. One log line per request: the C64's address, method, URL, status and time.

## Programs that use it

- **5 Card Stud** for the C64 Ultimate: the `c64u` branch of [sidchoudhuri/fujinet-apps](https://github.com/sidchoudhuri/fujinet-apps/tree/c64u/5cardstud) (`make TARGETS=c64 C64U=1`).

A program that uses it only has to send the full URL in the request line and the server's name in the `Host` header. The same request also works sent straight to a game server that takes plain HTTP, such as a local copy of the 5 Card Stud server, which uses only the path.

## License

GPL-3.0-or-later, like FujiNet. Credit: Sid Choudhuri (m0nde).
