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

## 1.4.1 (2026-12-18)
- `-wic64-log` (or `WIC64_LOG=1`, for Heroku): logs each WiC64 request's address (or the first 32 bytes of its payload) and the first 48 bytes of its reply, to find out why a program from the WiC64 portal stops (the maps program: a 16-byte file at one try, a waiting page at another). Off by default: addresses can hold the WiC64 session token.

## 1.4.2 (2026-12-19)
- Crunched WiC64 programs (the WiC64 portal's maps loader, the Leisure Suit Larry demo) said "No WiC64 found" or stopped: the relay found no userport code in them, as it only appears once they unpack. Now a program with no userport code in it but a SYS line is run in a 6502 emulator (wic64cpu.go: C64 memory layout and $00/$01 banking, no ROM contents or chips, the common illegal opcodes; each byte remembers where in the file it came from) until its unpacker jumps into code it has unpacked: written late in the run, never run before, after at least 1 KB of writes. The userport code in the unpacked memory is found as before; a patcher (PHP, the swaps as LDA #/STA, PLP, JMP to where the unpacker was going) is put after the program where the unpacker never writes, and the unpacker's last JMP, found in the file through the bytes' origins, goes to it. The changed program is unpacked again and only used if it arrives at the same place with the same memory and registers, the swaps made. Results are cached by contents; at most 20 million steps (under a second).
- The maps loader (c6mapsloader.prg, 1409 bytes): unpacks 55 KB to $C000 with the WiC64 library, 35 accesses swapped, 1948 bytes sent. In VICE with the UCI WiC64 KERNAL it starts and asks for its main part (C6MapsPayload.prg from download.remote2home.com) through the relay.
- -wic64-log blanks login parameters (wic64.net's um.php sends the password, hex-encoded, in the address), logs the address of failed requests, and why a program wasn't patched.
- GET_VERSION_STRING answers "2.1.2", as the firmware does: programs put it in addresses.

## 1.4.3 (2026-12-19)
- The Leisure Suit Larry demo (lsl1 demo.prg, 39545 bytes) wasn't patched ("no jump into unpacked code"): its unpacker started at $080D and the demo starts at $1000, written early in the run. The end of unpacking is now a jump to code rewritten since it last ran (the program may start where the unpacker did) and written after the unpacker's first 512 writes (its copy of itself), not in the last three quarters of the run.
- The patcher may go anywhere up to $CFFF that the unpacker never writes and the CPU sees as RAM when it jumps (Larry ends past $A000, with the ROMs back in: the patcher goes at $C000, padded up to it).
- Larry: unpacks to $1000, 15 accesses swapped, 47342 bytes sent. In VICE with the UCI WiC64 KERNAL it starts and asks for its speech playlist (mex.wic64.net/r/larry.retrobytes.online/Larry%20Demo/Audio/playlist.json) through the relay. The maps loader is unchanged (35 accesses).

## 1.4.4 (2026-12-19)
- The Leisure Suit Larry demo went black after pairing with WiC64meX: it carries its game as a second crunched program (copied from $2540 to $0801 and started after the first play command), and two of the 15 "userport accesses" the relay swapped were bytes of that packed game, which a cruncher had kept as they were. The swap corrupted it, and its WiC64 driver came out with a 0 at $F826 (found in VICE: the CPU jammed in zero page). Now an access is left alone when it comes after the BASIC SYS line of a second program carried as data (wic64reach.go) and isn't reached from the program's start through jumps, calls and branches. Everything else is swapped as before.
- Larry: 13 accesses swapped. In VICE with the UCI WiC64 KERNAL it pairs, gets its playlist, sends the first play command and goes on into the game, without speech: the game's own WiC64 driver sits under the KERNAL at $F50E-$F7DF and runs with the ROM switched off, so it can't call the KERNAL's routines. Unchanged: the maps loader (35), the portal (35), the launcher (8), the WiC64 test suite (25).
- The maps program's main part (C6MapsPayload.prg, 4032 bytes, loaded by the maps loader from download.remote2home.com) wasn't patched: "$F12D differs after unpacking". Its unpacker first moves the whole file up to $F000-$FFFF, so a copy of its last JMP stays there, and that copy holds the patcher's address instead of $8000. The check now passes over leftover copies of the jump's own address bytes. The patcher also no longer goes anywhere the unpacker reads (some copy past the end of the file).
- The maps payload: 37 accesses swapped, 4599 bytes sent. In VICE the maps loader loads it, it starts, shows its screen and asks maps.crackersixx.com for the current position and a map (that server can't be reached from the test machine, so no map there).

## 1.4.5 (2026-12-19)
- Speech in the Leisure Suit Larry demo's game. The game (a second crunched program inside the demo) runs its WiC64 library under the KERNAL at $F50E-$F84A with the ROM switched off, so its userport accesses can't be swapped for calls into the KERNAL. Now, when a crunched program carries a second program that uses the WiC64 library, the relay replaces the library's wic64_execute with a stand-in (wic64nested.go): it saves $0293-$02B4, puts an 18-byte switch at $02A1 that turns the KERNAL on, calls its routines and turns it off again, sends the request and reads the reply through the KERNAL as patched programs do, and puts everything back. Interrupts are off while a request runs (about one round trip to the relay).
- Getting it there: the first program's patcher also sends its jump into the second program through a hand-off step kept after the patcher; that step copies an installer to $0500 (left alone by the second program's unpacker) and points the unpacker's last jump at it; the installer copies the stand-in over the library's send and receive routines and puts a JMP to it at wic64_execute. Checked by unpacking the second program again with the installer in place: it starts the same way, changed only by the stand-in and the JMP. The library is found by wic64_execute's calls and send_header's header sizes, and left alone if anything outside it calls the replaced routines.
- In VICE, Larry pairs, plays the first line and goes into the game, which sends its own play command (p/<session>/01d0/ff) through the stand-in and keeps running.
- Fixed: the patcher for crunched programs kept A in the byte after its own end instead of its last byte (it read the same byte back, so it worked, but that byte could belong to the unpacked program).
