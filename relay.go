// fujinet-uci-relay: lets FujiNet programs on the Commodore 64 Ultimate and
// other Ultimate machines reach HTTPS servers.
//
// The Ultimate's network target has no TLS, so the C64 sends a plain HTTP
// request to this relay with the full URL in the request line, the way a web
// proxy is used:
//
//	GET https://5card.carr-designs.com/state?table=ai2 HTTP/1.0
//
// The relay fetches that URL (over HTTPS when the URL says so) and sends the
// reply back. Only hosts on the allowlist are relayed.
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const version = "1.1.0"

// FujiNet game and app servers relayed by default; -allow adds more.
// An entry matches the host itself and any host under it.
var defaultAllow = []string{
	"carr-designs.com",    // 5 Card Stud, Fujitzee
	"fujinet.online",      // FujiNet lobby
	"8bitbattleship.com",  // Battleship
	"chess.rogersm.net",   // Chess
	"api.open-notify.org", // ISS tracker
	"apod.nasa.gov",       // Astronomy Picture of the Day
}

// Headers that belong to one connection and are not passed on.
var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

type relay struct {
	allow    []string
	allowAny bool
	client   *http.Client
	timeout  time.Duration
}

func (rl *relay) allowed(host string) bool {
	if rl.allowAny {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range rl.allow {
		if host == a || strings.HasSuffix(host, "."+a) {
			return true
		}
	}
	return false
}

func (rl *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	status := 0
	target := ""
	defer func() {
		log.Printf("%s %s %s %d %s", clientIP(r), r.Method, target, status, time.Since(start).Round(time.Millisecond))
	}()

	fail := func(code int, msg string) {
		status = code
		http.Error(w, msg, code)
	}

	// The full URL must be in the request line
	if r.URL.Host == "" {
		target = r.URL.String()
		fail(http.StatusBadRequest, "fujinet-uci-relay: send the full URL in the request line (GET https://host/path HTTP/1.0)")
		return
	}
	u := *r.URL
	if u.Scheme == "" {
		u.Scheme = "https"
	}
	target = u.String()

	if u.Scheme != "http" && u.Scheme != "https" {
		fail(http.StatusBadRequest, "fujinet-uci-relay: only http and https")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodHead {
		fail(http.StatusMethodNotAllowed, "fujinet-uci-relay: only GET, POST and HEAD")
		return
	}
	if !rl.allowed(u.Hostname()) {
		fail(http.StatusForbidden, "fujinet-uci-relay: host not on the allowlist: "+u.Hostname())
		return
	}

	// Not r.Context(): a client that half-closes after sending its request
	// would cancel it before the reply is fetched
	ctx, cancel := context.WithTimeout(context.Background(), rl.timeout)
	defer cancel()

	var body io.Reader
	if r.Method == http.MethodPost {
		body = r.Body
	}
	out, err := http.NewRequestWithContext(ctx, r.Method, u.String(), body)
	if err != nil {
		fail(http.StatusBadRequest, "fujinet-uci-relay: "+err.Error())
		return
	}
	for k, v := range r.Header {
		out.Header[k] = v
	}
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	if r.Method == http.MethodPost {
		out.ContentLength = r.ContentLength
	}

	resp, err := rl.client.Do(out)
	if err != nil {
		fail(http.StatusBadGateway, "fujinet-uci-relay: "+err.Error())
		return
	}
	defer resp.Body.Close()

	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	status = resp.StatusCode
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func main() {
	listen := flag.String("listen", ":8081", "address and port to listen on")
	allow := flag.String("allow", "", "more hosts to relay, comma separated (each also allows the hosts under it)")
	allowAny := flag.Bool("allow-any", false, "relay to any host (only on a network you trust)")
	timeout := flag.Duration("timeout", 10*time.Second, "time allowed for each request")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "fujinet-uci-relay %s: relays FujiNet HTTP(S) requests for the Commodore 64 Ultimate\n\n", version)
		fmt.Fprintf(os.Stderr, "usage: fujinet-uci-relay [options]\n\noptions:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nrelayed by default: %s\n", strings.Join(defaultAllow, ", "))
	}
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	rl := &relay{
		allow:    append([]string{}, defaultAllow...),
		allowAny: *allowAny,
		timeout:  *timeout,
		client:   &http.Client{},
	}
	for _, a := range strings.Split(*allow, ",") {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			rl.allow = append(rl.allow, a)
		}
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           rl,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("fujinet-uci-relay %s listening on %s", version, *listen)
	if *allowAny {
		log.Printf("relaying to any host")
	} else {
		log.Printf("relaying to: %s", strings.Join(rl.allow, ", "))
	}
	_, port, _ := net.SplitHostPort(*listen)
	if inContainer() {
		// The container's own addresses mean nothing on the LAN
		log.Printf("on the C64, set the server to this machine's LAN address, port %s", port)
	} else if ips := lanAddresses(); len(ips) > 0 {
		log.Printf("on the C64, set the server to one of: %s", joinWithPort(ips, port))
	}
	log.Fatal(srv.ListenAndServe())
}

// Running in Docker (or Podman)?
func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// This machine's IPv4 addresses on the LAN, to show which one to type on the C64
func lanAddresses() []string {
	var ips []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && n.IP.IsPrivate() {
			ips = append(ips, n.IP.String())
		}
	}
	return ips
}

func joinWithPort(ips []string, port string) string {
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip + ":" + port
	}
	return strings.Join(out, ", ")
}
