# fujinet-uci-relay

Lets FujiNet games and apps on the Commodore 64 Ultimate and Ultimate 64 reach HTTPS servers with no FujiNet: a small relay that takes the Ultimate's plain HTTP requests and fetches them over HTTPS.

The Ultimate's network target (the Ultimate Command Interface, UCI) has no TLS, but most FujiNet game servers are HTTPS only. A program built for the Ultimate sends its request to this relay with the full URL in the request line, as to a web proxy:

```
GET https://5card.carr-designs.com/state?table=ai2 HTTP/1.0
```

The relay fetches that URL and sends the reply back. It works out the server from the URL, so one relay serves every FujiNet game.

Hosting that picks the app by the `Host` header (Heroku, for one) can't pass that on, so the relay also takes the URL in the path:

```
GET /r/https/5card.carr-designs.com/state?table=ai2 HTTP/1.0
Host: my-relay.herokuapp.com
```

Programs send this form first, so on the C64 the server is just the relay's name, for example `my-relay.herokuapp.com`.

## Run it

Needs [Go](https://go.dev/dl/) (on a Mac: `brew install go`).

```
git clone https://github.com/sidchoudhuri/fujinet-uci-relay.git
cd fujinet-uci-relay
go run .
```

It prints the address to type on the C64, for example `192.168.2.20:8081`. On a Mac, allow incoming connections if asked.

On the C64 Ultimate, enter that address as the server (for 5 Card Stud: **S** on the startup screen).

### Start it automatically on a Mac

So it runs in the background whenever you're logged in (the Mac has to be awake to play):

```
cd fujinet-uci-relay
mkdir -p ~/.local/bin ~/Library/LaunchAgents
go build -o ~/.local/bin/fujinet-uci-relay .
sed "s#HOME#$HOME#g" mac/com.m0nde.fujinet-uci-relay.plist > ~/Library/LaunchAgents/com.m0nde.fujinet-uci-relay.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.m0nde.fujinet-uci-relay.plist
```

Allow incoming connections if asked. The log, with the address to type on the C64, is in `~/Library/Logs/fujinet-uci-relay.log`.

To stop it and remove it:

```
launchctl bootout gui/$(id -u)/com.m0nde.fujinet-uci-relay
rm ~/Library/LaunchAgents/com.m0nde.fujinet-uci-relay.plist ~/.local/bin/fujinet-uci-relay
```

After a `git pull`, run the `go build` line again, then `launchctl kickstart -k gui/$(id -u)/com.m0nde.fujinet-uci-relay`.

### Docker (a NAS, a Raspberry Pi, a server)

```
git clone https://github.com/sidchoudhuri/fujinet-uci-relay.git
cd fujinet-uci-relay
docker compose up -d
```

The image is small (the relay and CA certificates only, no shell) and runs as a non-root user with a read-only filesystem. On the C64, use the NAS's own LAN address with port 8081 (`docker compose logs` doesn't know it). Without Compose:

```
docker build -t fujinet-uci-relay .
docker run -d --name fujinet-uci-relay --restart unless-stopped -p 8081:8081 fujinet-uci-relay
```

Extra options go after the image name (or in `command:` in `compose.yaml`), for example `-allow myserver.example.com`.

### Heroku

The repo deploys as it is (Go buildpack, `Procfile`):

1. In the Heroku dashboard, create a new app.
2. Deploy: connect it to this GitHub repo (or your fork) and deploy `main`. Heroku sees `go.mod` and builds it.
3. Resources: turn on the `web` dyno. Eco is fine for a relay you use yourself: it sleeps after 30 minutes with no requests and wakes on the next one (the first request after that takes a few seconds; the game retries). Eco hours are shared by all your Eco dynos, so for a relay other people use, a Basic dyno is safer.
4. On the C64, the server is the app's domain from Settings (Domains), for example `my-relay-1a2b3c4d5e6f.herokuapp.com`. Plain `http://` is used: the Ultimate has no TLS.
5. Optional, a shorter name of your own: add it under Settings (Domains), and add a CNAME for it at your DNS host pointing at the DNS target Heroku shows. With Cloudflare, set it to DNS only (grey cloud), or Cloudflare may send the C64 to HTTPS.

The relay listens on Heroku's `PORT`, and logs each C64's address from `X-Forwarded-For`. Options can go in the `Procfile`, for example `web: fujinet-uci-relay -allow myserver.example.com`.

## Options

```
-listen :8081        address and port to listen on (:$PORT when PORT is set)
-allow host,host     more hosts to relay (each also allows the hosts under it)
-allow-any           relay to any host (only on a network you trust)
-timeout 10s         time allowed for each request
-wic64-lan           let WiC64 programs reach private addresses (only on a network you trust)
-wic64-log           log each WiC64 request's address and the start of its reply (also WIC64_LOG=1)
-version             print the version
```

Relayed by default: `carr-designs.com` (5 Card Stud, Fujitzee), `fujinet.online` (lobby), `8bitbattleship.com`, `chess.rogersm.net`, `api.open-notify.org` (ISS tracker), `apod.nasa.gov`. Anything else is refused, so the relay isn't an open proxy on your network.

GET, POST and HEAD are relayed. One log line per request: the C64's address, method, URL, status and time.

## Astronomy Picture of the Day for the C64

The relay also serves NASA's Astronomy Picture of the Day converted for the C64, since a C64 can't decode a JPEG:

```
GET /c64/apod[?date=YYYY-MM-DD][&offset=-1]    the picture
GET /c64/apod/text[?date=...][&offset=...]     title, date, credit, explanation
```

The picture reply: the date (10 bytes), `i` picture / `v` video thumbnail / `-` nothing (1 byte), the title (40 bytes, ASCII, space padded), then a multicolour bitmap in Koala layout (bitmap 8000, screen 1000, colour 1000, background 1). The picture fills the middle 23 character rows; the top and bottom rows are black, for the program's title and key rows. The text is ASCII wrapped at 40 columns. With no date, it's today in US Eastern time; `offset` moves from the date by days, kept between 1995-06-16 and today. Each date is converted once and kept (today's for an hour).

It uses NASA's API: set `NASA_API_KEY` to a free key from [api.nasa.gov](https://api.nasa.gov) (Heroku: Settings, Config Vars). Without it, `DEMO_KEY` is used, which NASA limits to a few requests an hour. NASA's API is down now and then, sometimes for days; then the relay reads APOD's pages on science.nasa.gov instead: today's from `/apod/`, other days found through the archive page and each day's links to the day before (YouTube videos give their thumbnail; other videos give the text only). The key is kept out of the log and of error replies.

## WiC64 for the C64 Ultimate

The relay can also stand in for a WiC64, so WiC64 programs and the WiC64 portal run on a C64 Ultimate, Ultimate 64 or Ultimate-II+ with no WiC64 and no firmware changes. It works with the UCI WiC64 KERNAL (the `uci` branch of [sidchoudhuri/wic64-library](https://github.com/sidchoudhuri/wic64-library/tree/uci)), which sends each WiC64 request through the Command Interface:

```
POST /wic64/<mac>/<header> HTTP/1.0     header: the WiC64 request header in hex
Content-Length: <payload size>

<payload>
```

The reply's body is what the C64 would read from a WiC64 on the userport: a dummy byte, the response header and the payload. Commands follow the WiC64 firmware ([WiC64-Team/wic64-firmware](https://github.com/WiC64-Team/wic64-firmware)), in the legacy (`W`), standard (`R`) and extended (`E`) protocols: HTTP GET and POST (HTTPS too), TCP, version, time and timezone, server, status messages. Wi-Fi commands answer as if connected. Settings and the TCP connection are kept per Ultimate, by its MAC address, for an hour.

Programs fetched with HTTP GET that talk to the userport have that code swapped for calls into the KERNAL as they pass through, so the WiC64 portal and the programs it loads run as they are. Crunched (packed) programs are handled too: their userport code only exists once they've unpacked themselves, so the relay runs the unpacker in a small 6502 emulator (C64 memory layout, no ROMs or chips), finds the userport code in what it unpacks, and changes the program so that its unpacker's last jump goes through a short patcher that makes the swaps before the program starts. The changed program is unpacked again in the emulator and only sent if it arrives at the same place with the swaps made; otherwise the program passes through as it is. Results are kept by the file's contents. A second program carried inside one as data (often crunched, started later) is left alone, so it isn't corrupted. If that second program uses the WiC64 library, its wic64_execute is replaced by a stand-in that switches the KERNAL on for each request, so it works even with the KERNAL switched off (Larry's game, for its speech); interrupts are paused while a request runs.

It reports WiC64 firmware 2.1.2: from 2.2.0, wic64.net expects its user authentication, which isn't done yet.

WiC64 programs can fetch any public address, but not private ones (the relay's own network) unless the relay runs with `-wic64-lan`.

To see what a WiC64 program asks for, turn on `-wic64-log` (on Heroku: `heroku config:set WIC64_LOG=1`, and `heroku config:unset WIC64_LOG` after). Each request then also logs its address (or the start of its payload), the start of the reply, and why a program wasn't patched. Login parameters are blanked. Addresses can hold the WiC64 session token, so leave it off otherwise.

## Programs that use it

- **ISS tracker and APOD** for the C64 Ultimate: the `c64u-iss-apod` branch of [sidchoudhuri/fujinet-apps](https://github.com/sidchoudhuri/fujinet-apps/tree/c64u-iss-apod/iss-apod).
- **5 Card Stud** for the C64 Ultimate: the `c64u` branch of [sidchoudhuri/fujinet-apps](https://github.com/sidchoudhuri/fujinet-apps/tree/c64u/5cardstud) (`make TARGETS=c64 C64U=1`).

A program that uses it sends `/r/scheme/host/path` with the relay's name in `Host` (works everywhere, Heroku included), or the full URL in the request line with the server's name in `Host`. 5 Card Stud sends the path form first and falls back to the full URL on a 404, so it also works straight with a game server that takes plain HTTP. The same request also works sent straight to a game server that takes plain HTTP, such as a local copy of the 5 Card Stud server, which uses only the path.

## License

GPL-3.0-or-later, like FujiNet. Credit: Sid Choudhuri (m0nde).
