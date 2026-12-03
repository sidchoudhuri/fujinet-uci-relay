# DEVLOG

## 1.0.0 (2026-12-03)
- First version: plain HTTP in, full URL in the request line, fetched over HTTP or HTTPS as the URL says.
- Allowlist of FujiNet servers (a host and the hosts under it), `-allow` to add more, `-allow-any` to turn it off.
- GET, POST and HEAD; 10 s timeout; one log line per request; prints the LAN addresses to type on the C64.
- The upstream request isn't tied to the client's connection, so a client that half-closes after sending doesn't cancel it.
- Tested with 5 Card Stud's C64U build in VICE (with a test UCI) through the relay to a stand-in HTTPS server, and refused requests (host not allowed, no full URL).
- Tested on real hardware: a C64 Ultimate at the public 5 Card Stud tables through the relay on a Mac, 60-170 ms per request.
- Also tested on an Ultimate 64 Elite II (firmware 3.15a) through the relay.
