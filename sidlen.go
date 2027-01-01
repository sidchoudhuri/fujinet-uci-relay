// Song lengths for the C64, served by the relay from HVSC's Songlengths.md5:
//
//	POST /c64/sidlen                  the .sid file as the body
//	GET  /c64/sidlen?md5=<32 hex>     its MD5, if the C64 has it
//
// The reply is the tune's song lengths, one for each song, as "m:ss",
// separated by spaces and ending in "\r\n" (rounded up to the second), or
// 404 with an empty body when HVSC doesn't have the tune. UltiBox uses it
// for tunes its own SONGLENGTHS file doesn't list.
//
// Songlengths.md5 (about 3 MB) is fetched on the first request and again
// a day later, from SONGLENGTHS_URL when it's set, otherwise from the
// mirrors below in turn.
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sidlenPath = "/c64/sidlen"

var sidlenMirrors = []string{
	"https://hafnium.prg.dtu.dk/HVSC/C64Music/DOCUMENTS/Songlengths.md5",
	"https://www.prg.dtu.dk/HVSC/C64Music/DOCUMENTS/Songlengths.md5",
	"https://kohina.duckdns.org/HVSC/C64Music/DOCUMENTS/Songlengths.md5",
}

type sidlenService struct {
	mu      sync.Mutex
	lens    map[string]string // MD5 (lower-case hex) to "m:ss m:ss ..."
	fetched time.Time
	client  *http.Client
	urls    []string
}

func newSidlen() *sidlenService {
	s := &sidlenService{client: &http.Client{Timeout: 60 * time.Second}, urls: sidlenMirrors}
	if u := os.Getenv("SONGLENGTHS_URL"); u != "" {
		s.urls = []string{u}
	}
	return s
}

// The table, fetched when there's none or it's a day old (the old one is
// kept if fetching fails)
func (s *sidlenService) table() (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lens != nil && time.Since(s.fetched) < 24*time.Hour {
		return s.lens, nil
	}
	var last error
	for _, u := range s.urls {
		m, err := s.fetch(u)
		if err == nil {
			s.lens, s.fetched = m, time.Now()
			log.Printf("sidlen: %d tunes from %s", len(m), u)
			return m, nil
		}
		last = err
		log.Printf("sidlen: %s: %v", u, err)
	}
	if s.lens != nil {
		s.fetched = time.Now().Add(-23 * time.Hour) // try again in an hour
		return s.lens, nil
	}
	return nil, last
}

func (s *sidlenService) fetch(u string) (map[string]string, error) {
	resp, err := s.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseSonglengths(resp.Body)
}

// Songlengths.md5: "md5=0:06 1:13.500 ..." lines; "[Database]" and "; path"
// lines in between
func parseSonglengths(r io.Reader) (map[string]string, error) {
	m := make(map[string]string, 60000)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		key, val, ok := strings.Cut(line, "=")
		if !ok || len(key) != 32 {
			continue
		}
		var out []string
		for _, t := range strings.Fields(val) {
			if c := cleanLength(t); c != "" {
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			m[strings.ToLower(key)] = strings.Join(out, " ")
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("no song lengths in it")
	}
	return m, nil
}

// "1:13.500" (and old "1:13(G)" marks) to "1:14": whole seconds, rounded up
func cleanLength(t string) string {
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = t[:i]
	}
	mins, rest, ok := strings.Cut(t, ":")
	if !ok {
		return ""
	}
	secs, frac, _ := strings.Cut(rest, ".")
	mi, err1 := strconv.Atoi(mins)
	se, err2 := strconv.Atoi(secs)
	if err1 != nil || err2 != nil || mi < 0 || se < 0 || se > 59 {
		return ""
	}
	if strings.Trim(frac, "0") != "" {
		se++
	}
	total := mi*60 + se
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func (s *sidlenService) ServeHTTP(w http.ResponseWriter, r *http.Request) (int, string) {
	var sum string
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 70*1024))
		if err != nil || len(body) < 0x76 {
			http.Error(w, "sidlen: send the whole .sid file", http.StatusBadRequest)
			return http.StatusBadRequest, sidlenPath
		}
		h := md5.Sum(body)
		sum = hex.EncodeToString(h[:])
	case http.MethodGet:
		sum = strings.ToLower(r.URL.Query().Get("md5"))
		if len(sum) != 32 {
			http.Error(w, "sidlen: md5= the tune's MD5 (32 hex digits), or POST the file", http.StatusBadRequest)
			return http.StatusBadRequest, sidlenPath
		}
	default:
		http.Error(w, "sidlen: GET or POST", http.StatusMethodNotAllowed)
		return http.StatusMethodNotAllowed, sidlenPath
	}
	m, err := s.table()
	if err != nil {
		http.Error(w, "sidlen: HVSC's song lengths can't be fetched just now", http.StatusServiceUnavailable)
		return http.StatusServiceUnavailable, sidlenPath + " " + sum
	}
	l, ok := m[sum]
	w.Header().Set("Content-Type", "text/plain")
	if !ok {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusNotFound)
		return http.StatusNotFound, sidlenPath + " " + sum
	}
	b := l + "\r\n"
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	io.WriteString(w, b)
	return http.StatusOK, sidlenPath + " " + sum
}
