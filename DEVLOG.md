# DEVLOG

## 1.0.0 (2026-12-03)
- First version: plain HTTP in, full URL in the request line, fetched over HTTP or HTTPS as the URL says.
- Allowlist of FujiNet servers (a host and the hosts under it), `-allow` to add more, `-allow-any` to turn it off.
- GET, POST and HEAD; 10 s timeout; one log line per request; prints the LAN addresses to type on the C64.
- The upstream request isn't tied to the client's connection, so a client that half-closes after sending doesn't cancel it.
- Tested with 5 Card Stud's C64U build in VICE (with a test UCI) through the relay to a stand-in HTTPS server, and refused requests (host not allowed, no full URL).
- Tested on real hardware: a C64 Ultimate at the public 5 Card Stud tables through the relay on a Mac, 60-170 ms per request.
- Also tested on an Ultimate 64 Elite II (firmware 3.15a) through the relay.

## 1.1.0 (2026-12-03)
- Docker: `Dockerfile` (static build, `scratch` image with CA certificates, non-root user) and `compose.yaml` (restart unless stopped, read-only, no capabilities). Tested the image layout here (the relay in a `scratch` container, non-root, read-only); the Go build stage itself couldn't be pulled in this sandbox.
- In a container the relay no longer prints its container addresses; it says to use the machine's own LAN address.
- Mac: `mac/com.m0nde.fujinet-uci-relay.plist`, a launch agent that starts the relay at login and restarts it if it stops; steps in the README.

## 1.2.0 (2026-12-03)
- URL in the path as well: `GET /r/https/host/path`, for hosting that routes by the `Host` header (Heroku). The full-URL request line still works.
- Listens on `$PORT` when it's set; `Procfile` for Heroku; behind Heroku's router the log shows the C64's address (`X-Forwarded-For`), and Heroku's forwarding headers aren't passed on to the game server.
- Go 1.24 in `go.mod`.
- Tested both request forms and refused ones (unlisted host, unknown scheme, no URL), and 5 Card Stud's C64U build in VICE through the path form, the full-URL form and straight to a local server. Not yet deployed to Heroku.

## 1.2.1 (2026-12-03)
- Heroku's router picks the app from the host in a full-URL request line, so the full-URL form can't reach a relay on Heroku (tested: "No such app"); programs send the path form first. Docs and the startup hint now give the relay's plain name, with no `/r`; README covers a custom domain (CNAME, DNS only on Cloudflare).
- Running on Heroku (Eco) behind a custom domain: tested from a Mac with curl over plain HTTP.
- Tested from a C64 Ultimate / Ultimate 64 through the Heroku relay (custom domain, plain HTTP) with 5 Card Stud's C64U build: table list and play.

## 1.3.0 (2026-12-03)
- Astronomy Picture of the Day for the C64: `/c64/apod` (multicolour bitmap, Koala layout, with date, kind and title) and `/c64/apod/text` (wrapped at 40 columns). NASA's API (`NASA_API_KEY`, else `DEMO_KEY`), video days use the thumbnail, one conversion per date, cached.
- Conversion: fitted to 320x200 in wide pixels, one background colour (best of the three commonest) and three colours per 4x8 cell from the cell's commonest nearest colours, 4x4 ordered dither, Colodore palette.
- Tested with a stand-in for NASA's API (a generated picture and a video day) and from the ISS tracker and APOD program in VICE with the test UCI. Not yet against NASA itself or on hardware.

## 1.3.1 (2026-12-03)
- NASA's API answered 503 for every request (with a key too); when it fails, the APOD now comes from the day's page on apod.nasa.gov (`apYYMMDD.html`): picture, or a YouTube video's thumbnail, title, credit and explanation.
- The NASA API key is replaced by `KEY` in errors, so it never reaches the log or a reply.
- Tested with saved-style APOD pages (a picture day and a YouTube day) while the API was unreachable. Not yet against the live site.

## 1.3.2 (2026-12-03)
- apod.nasa.gov now redirects every page (dated ones too) to science.nasa.gov/apod/, so 1.3.1's fallback found nothing to read. The fallback now reads the new site: today from `/apod/`, other days from their image-article pages, found through the archive page (the latest 15 days) and each page's links to the days around it, walking back a day at a time (up to 45). Picture from the page's media block, asked for at 1024 pixels; title, explanation, date and credit from the page.
- Tested against science.nasa.gov's real APOD and archive pages for 3 December 2026 (title, date, credit, explanation, picture address, links to 15 days), and a YouTube day in the same layout. Not yet live.

## 1.3.3 (2026-12-03)
- Live test from the C64: today's APOD, its text and the ISS position worked through Heroku, but stepping back a day gave a 502: a day's own page puts the title in <h1> (not <h2> as on /apod/) and labels the date "Date:". Both forms are read now.
- The reason for a failed APOD request is written to the log.
- Tested against science.nasa.gov's real pages for 3 December (/apod/) and 2 December (its own page, which also links to the days before and after).

## 1.3.4 (2026-12-03)
- The APOD picture is fitted into the middle 23 character rows (320x184), leaving the top and bottom rows black, so the C64 can put the title above it and the date and keys below it in sharp hi-res text.
- Tested with a stand-in for NASA (a generated picture and a video day) from the ISS tracker and APOD program in VICE: title row, picture, key row, and back from the text page and the map.

## 1.4.0 (2026-12-18)
- WiC64 for the Ultimate: `POST /wic64/<mac>/<header>` answers WiC64 requests as the WiC64 firmware does (legacy `W`, standard `R`, extended `E`): HTTP GET, GET_ENCODED, POST (multipart, as the firmware sends it), TCP open/available/read/write/close, version, MAC, IP (the Ultimate's address as the relay sees it), server, time and timezone, status message, timeouts, echo and test commands; Wi-Fi commands answer as connected; deprecated commands get the firmware's text. `%mac` is the Ultimate's MAC plus the server's security token; the legacy `.prg` size and 201 replies from wic64.net are kept. Settings and the TCP connection are per MAC, forgotten after an hour.
- Userport code in programs fetched with HTTP GET (writes to both `$DD01` and `$DD03`) is swapped for calls into the UCI WiC64 KERNAL's jump table at `$F72C`, three bytes for three bytes; `$DD0D` reads only where they wait for the handshake.
- WiC64 programs can't reach private addresses unless `-wic64-lan` is given. Reports firmware 2.1.2 until wic64.net's authentication is done.
- Tested in VICE (UCI test rig, the KERNAL, a stand-in for x.wic64.net): the WiC64 team's test suite (echo, Wi-Fi info, version, POST, 128 KB extended POST, high command frequency), same results as VICE's own WiC64 emulation; the WiC64 launcher and portal load and start (8 and 35 userport accesses swapped). The real portal pages weren't reachable from the test machine.

## 1.5.0 (2026-12-31)
- Song lengths: `POST /c64/sidlen` (the .sid file as the body) or `GET /c64/sidlen?md5=` answers with the tune's lengths from HVSC's `Songlengths.md5` (`m:ss m:ss ...`, rounded up), or a 404. The file is fetched from an HVSC mirror (`SONGLENGTHS_URL` to choose another) on first use and once a day.
- Assembly64 (`hackerswithstyle.se`) is on the default allowlist, for UltiBox's search and downloads; its `client-id` header is passed on like any other.
- Tested here with a local Songlengths.md5 (a tune in it, one not) and, from UltiBox on the Ultimate's firmware in an emulator, against a stand-in for the relay. The HVSC mirrors and Assembly64 couldn't be reached from the test machine.
