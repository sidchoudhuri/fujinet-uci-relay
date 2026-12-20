// WiC64 for the Ultimate: the relay answers WiC64 requests, as the WiC64's
// own firmware does, for C64 programs that talk to the Ultimate's Command
// Interface in place of a WiC64 on the userport.
//
// The C64 sends each WiC64 request as one HTTP request:
//
//	POST /wic64/<mac>/<header> HTTP/1.0
//	Content-Length: <payload size>
//
//	<payload>
//
// <mac> is the Ultimate's MAC address (12 hex digits), which keeps each
// machine's settings and TCP connection apart. <header> is the WiC64 request
// header in hex: "W" size-lo size-hi command (legacy), "R" command size-lo
// size-hi (standard) or "E" command and a 32-bit size (extended).
//
// The reply's body is exactly what the C64 reads from the userport: one dummy
// byte (the read that tells the WiC64 to start sending), the response header
// and the payload.
//
// Commands follow the WiC64 firmware (github.com/WiC64-Team/wic64-firmware,
// BSD-2-Clause, by Henning Liebenau and the WiC64 team) and VICE's WiC64
// emulation (GPL-2.0-or-later).
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const wic64Prefix = "/wic64/"

// The firmware version reported to programs. 2.2.0 and later promise the
// WiC64 team's user authentication, which this relay doesn't do yet.
var wic64Version = [4]byte{2, 1, 2, 0}

const wic64VersionString = "2.1.2" // as the firmware reports it: programs put it in addresses

const wic64DefaultServer = "http://x.wic64.net/prg/"

// Status codes in standard and extended responses
const (
	w64Success    = 0
	w64Internal   = 1
	w64Client     = 2
	w64Connection = 3
	w64Network    = 4
	w64Server     = 5
)

// Command ids
const (
	w64GetVersionString  = 0x00
	w64HTTPGet           = 0x01
	w64ConnectSSID       = 0x02
	w64GetIP             = 0x06
	w64SetServer         = 0x08
	w64ScanWifi          = 0x0c
	w64ConnectIndex      = 0x0d
	w64HTTPGetEncoded    = 0x0f
	w64GetSSID           = 0x10
	w64GetRSSI           = 0x11
	w64GetServer         = 0x12
	w64GetMAC            = 0x14
	w64GetLocalTime      = 0x15
	w64SetTimezone       = 0x16
	w64GetTimezone       = 0x17
	w64TCPOpen           = 0x21
	w64TCPRead           = 0x22
	w64TCPWrite          = 0x23
	w64GetVersionNumbers = 0x26
	w64UpdateFirmware    = 0x27
	w64HTTPPostURL       = 0x28
	w64Reboot            = 0x29
	w64GetStatusMessage  = 0x2a
	w64HTTPPostData      = 0x2b
	w64IsConnected       = 0x2c
	w64SetTransferTO     = 0x2d
	w64TCPClose          = 0x2e
	w64IsConfigured      = 0x2f
	w64TCPAvailable      = 0x30
	w64IsHardware        = 0x31
	w64SetRemoteTO       = 0x32
	w64ForceTimeout      = 0xfc
	w64ForceError        = 0xfd
	w64Echo              = 0xfe
)

// Commands the firmware answers with a "deprecated" text
var w64Deprecated = map[byte]bool{
	0x03: true, 0x04: true, 0x05: true, 0x07: true, 0x09: true, 0x0a: true,
	0x0b: true, 0x0e: true, 0x13: true, 0x18: true, 0x19: true, 0x1a: true,
	0x1e: true, 0x1f: true, 0x20: true, 0x24: true, 0x25: true, 0x63: true,
}

// GMT offsets in seconds, indexed as SET_TIMEZONE sends them
var w64Timezones = [32]int{
	0, 0, 3600, 7200, 7200, 10800, 12600, 14400,
	18000, 19800, 21600, 25200, 28800, 32400, 34200, 36000,
	39600, 43200, -39600, -36000, -32400, -28800, -25200,
	-25200, -21600, -18000, -18000, -14400, -12600, -10800,
	-10800, -3600,
}

// One Ultimate's WiC64 state
type w64Session struct {
	mu            sync.Mutex
	server        string
	token         string // WiC64-Security-Token, added after the MAC in %mac
	tokenKey      string
	timezone      int // seconds
	remoteTimeout time.Duration
	postURL       string
	status        string // last status message
	tcp           *w64TCP
	used          time.Time
}

type w64TCP struct {
	conn net.Conn
	mu   sync.Mutex
	buf  []byte
	err  error // set when the connection has closed
	sent int   // bytes of buf sent in the last read, removed when the next request comes
}

type wic64Service struct {
	mu       sync.Mutex
	sessions map[string]*w64Session
}

func newWiC64() *wic64Service {
	s := &wic64Service{sessions: map[string]*w64Session{}}
	go s.expire()
	return s
}

func (s *wic64Service) session(mac string) *w64Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[mac]
	if ss == nil {
		ss = &w64Session{server: wic64DefaultServer, remoteTimeout: 5 * time.Second}
		s.sessions[mac] = ss
	}
	ss.used = time.Now()
	return ss
}

// Forget machines that have been quiet for an hour
func (s *wic64Service) expire() {
	for range time.Tick(10 * time.Minute) {
		s.mu.Lock()
		for mac, ss := range s.sessions {
			ss.mu.Lock()
			if time.Since(ss.used) > time.Hour {
				if ss.tcp != nil {
					ss.tcp.conn.Close()
				}
				delete(s.sessions, mac)
			}
			ss.mu.Unlock()
		}
		s.mu.Unlock()
	}
}

// One request being answered
type w64Request struct {
	proto    byte // 'W', 'R' or 'E'
	cmd      byte
	payload  []byte
	mac      string // 12 hex digits
	url      string // for the debug log
	clientIP string // the Ultimate's address, as the relay sees it

	code     byte
	message  string
	legacy   *string // text sent in place of the payload to a legacy request
	response []byte
	reported int // size to report, if not len(response) (legacy .prg)
}

func (q *w64Request) isLegacy() bool { return q.proto == 'W' }

func (q *w64Request) success(msg string) { q.code, q.message = w64Success, msg }

func (q *w64Request) successLegacy(msg, legacy string) {
	q.code, q.message = w64Success, msg
	q.legacy = &legacy
}

func (q *w64Request) fail(code byte, msg string) { q.failLegacy(code, msg, msg) }

func (q *w64Request) failLegacy(code byte, msg, legacy string) {
	q.code, q.message = code, msg
	q.legacy = &legacy
	q.response = nil
}

func cString(s string) []byte { return append([]byte(s), 0) }

func (s *wic64Service) ServeHTTP(w http.ResponseWriter, r *http.Request) (int, string) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, wic64Prefix), "/")
	if r.Method != http.MethodPost || len(parts) != 2 || len(parts[0]) != 12 {
		http.Error(w, "fujinet-uci-relay: send WiC64 requests as POST /wic64/<mac>/<header>", http.StatusBadRequest)
		return http.StatusBadRequest, r.URL.Path
	}
	mac := strings.ToLower(parts[0])
	if _, err := hex.DecodeString(mac); err != nil {
		http.Error(w, "fujinet-uci-relay: bad MAC address", http.StatusBadRequest)
		return http.StatusBadRequest, r.URL.Path
	}
	header, err := hex.DecodeString(parts[1])
	if err != nil || len(header) < 1 {
		http.Error(w, "fujinet-uci-relay: bad WiC64 header", http.StatusBadRequest)
		return http.StatusBadRequest, r.URL.Path
	}
	q := &w64Request{proto: header[0], mac: mac}
	switch {
	case q.proto == 'W' && len(header) == 4:
		q.cmd = header[3]
	case q.proto == 'R' && len(header) == 4, q.proto == 'E' && len(header) == 6:
		q.cmd = header[1]
	default:
		http.Error(w, "fujinet-uci-relay: unknown WiC64 protocol", http.StatusBadRequest)
		return http.StatusBadRequest, r.URL.Path
	}
	q.payload, err = io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, "fujinet-uci-relay: "+err.Error(), http.StatusBadRequest)
		return http.StatusBadRequest, r.URL.Path
	}

	q.clientIP = clientIP(r)
	ss := s.session(mac)
	ss.mu.Lock()
	s.execute(ss, q)
	if !q.isLegacy() {
		ss.status = q.message
	}
	ss.mu.Unlock()

	body := q.encode()
	if wic64Log {
		q.logDetail(body)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	w.Write(body)
	return http.StatusOK, fmt.Sprintf("wic64 %c $%02x (%d bytes) -> %d, %d bytes", q.proto, q.cmd, len(q.payload), q.code, len(body))
}

// Set by -wic64-log or WIC64_LOG=1: log each request's address and the start
// of its reply. Addresses can hold the WiC64 session token: for debugging only.
var wic64Log bool

func (q *w64Request) logDetail(body []byte) {
	what := redactLogin(q.url)
	if what == "" && len(q.payload) > 0 {
		n := len(q.payload)
		if n > 32 {
			n = 32
		}
		what = fmt.Sprintf("payload %x", q.payload[:n])
	}
	n := len(body)
	if n > 48 {
		n = 48
	}
	log.Printf("wic64 log: %c $%02x %s -> %q", q.proto, q.cmd, what, body[:n])
}

// Programs already unpacked, by their contents: unpacking takes a moment
var crunchedCache = struct {
	sync.Mutex
	m map[[32]byte]crunchedResult
}{m: map[[32]byte]crunchedResult{}}

type crunchedResult struct {
	prg []byte
	n   int
	err error
}

func crunchedPatch(prg []byte) ([]byte, int, error) {
	if _, ok := basicSys(prg); !ok {
		return nil, 0, nil // not a program started with SYS: nothing to try
	}
	key := sha256.Sum256(prg)
	crunchedCache.Lock()
	r, ok := crunchedCache.m[key]
	crunchedCache.Unlock()
	if !ok {
		r.prg, r.n, r.err = patchCrunched(prg)
		crunchedCache.Lock()
		if len(crunchedCache.m) > 200 {
			crunchedCache.m = map[[32]byte]crunchedResult{}
		}
		crunchedCache.m[key] = r
		crunchedCache.Unlock()
	}
	return r.prg, r.n, r.err
}

// Login and account requests carry the password in the address (wic64.net's
// um.php puts it, hex-encoded, in parameter 3): keep only the parameter names
func redactLogin(u string) string {
	base, query, ok := strings.Cut(u, "?")
	if !ok {
		return u
	}
	lower := strings.ToLower(base)
	account := strings.HasSuffix(lower, "um.php")
	parts := strings.Split(query, "&")
	for i, p := range parts {
		name, _, _ := strings.Cut(p, "=")
		n := strings.ToLower(name)
		if account || strings.Contains(n, "pass") || strings.Contains(n, "pw") || strings.Contains(n, "auth") || strings.Contains(n, "token") {
			parts[i] = name + "=…"
		}
	}
	return base + "?" + strings.Join(parts, "&")
}

// What the C64 reads: a dummy byte, the response header and the payload
func (q *w64Request) encode() []byte {
	data := q.response
	if q.isLegacy() && q.legacy != nil {
		data = []byte(*q.legacy)
	}
	size := len(data)
	if q.reported > 0 {
		size = q.reported
	}
	out := []byte{0}
	switch q.proto {
	case 'W':
		out = append(out, byte(size>>8), byte(size)) // big-endian
	case 'R':
		out = append(out, q.code, byte(size), byte(size>>8))
	case 'E':
		out = append(out, q.code, byte(size), byte(size>>8), byte(size>>16), byte(size>>24))
	}
	return append(out, data...)
}

func (s *wic64Service) execute(ss *w64Session, q *w64Request) {
	q.success("Success")
	if q.proto == 'E' && q.cmd != w64HTTPGet && q.cmd != w64HTTPGetEncoded && q.cmd != w64HTTPPostData {
		q.fail(w64Client, "Protocol not supported by command")
		return
	}
	if q.proto == 'R' && len(q.payload) >= 0x10000 {
		q.fail(w64Client, "Payload too large")
		return
	}
	switch q.cmd {
	case w64GetVersionString:
		q.response = cString(wic64VersionString)
	case w64GetVersionNumbers:
		q.response = wic64Version[:]
	case w64HTTPGet, w64HTTPGetEncoded:
		s.httpGet(ss, q)
	case w64HTTPPostURL:
		u, msg := ss.expand(q, string(q.payload), false)
		q.url = u
		if msg != "" {
			q.url = string(bytes.TrimRight(q.payload, "\x00")) + " (" + msg + ")"
		}
		if msg != "" {
			q.failLegacy(w64Client, msg, "!0")
			return
		}
		ss.postURL = u
	case w64HTTPPostData:
		s.httpPost(ss, q)
	case w64ScanWifi:
		sep := byte(0)
		if q.isLegacy() {
			sep = 1
		}
		q.response = append([]byte("0"), sep)
		q.response = append(q.response, "Ultimate"...)
		q.response = append(q.response, sep)
		q.response = append(q.response, "-50"...)
		q.response = append(q.response, sep)
		if !q.isLegacy() {
			q.response = append(q.response, 0xff)
		}
	case w64ConnectSSID, w64ConnectIndex:
		q.successLegacy("wifi config changed", "wifi config changed")
	case w64IsConfigured:
		q.response = []byte{8}
	case w64IsConnected, w64IsHardware, w64SetTimezone, w64UpdateFirmware, w64Reboot:
		if q.cmd == w64SetTimezone && len(q.payload) >= 2 {
			if i := int(q.payload[1])*10 + int(q.payload[0]); i < len(w64Timezones) {
				ss.timezone = w64Timezones[i]
			}
		}
	case w64GetIP:
		q.response = cString(q.clientIP)
	case w64GetMAC:
		var b strings.Builder
		for i := 0; i < 12; i += 2 {
			if i > 0 {
				b.WriteByte(':')
			}
			b.WriteString(q.mac[i : i+2])
		}
		q.response = cString(b.String())
	case w64GetSSID:
		q.response = cString("Ultimate")
	case w64GetRSSI:
		q.response = cString("-50")
	case w64GetServer:
		q.response = cString(ss.server)
	case w64SetServer:
		ss.server = string(bytes.TrimRight(q.payload, "\x00"))
	case w64GetLocalTime:
		t := time.Now().UTC().Add(time.Duration(ss.timezone) * time.Second)
		q.response = cString(t.Format("15:04:05 02-01-2006"))
	case w64GetTimezone:
		q.response = cString(strconv.Itoa(ss.timezone))
	case w64TCPOpen, w64TCPAvailable, w64TCPRead, w64TCPWrite, w64TCPClose:
		s.tcp(ss, q)
	case w64GetStatusMessage:
		msg := ss.status
		if len(q.payload) > 0 && q.payload[0] != 0 {
			msg = strings.ToLower(msg)
		}
		q.response = cString(string(asciiToPETSCII([]byte(msg))))
	case w64SetTransferTO, w64SetRemoteTO:
		if len(q.payload) < 1 {
			q.fail(w64Client, "Timeout value not specified")
		} else if q.payload[0] == 0 {
			q.fail(w64Client, "Timeout must be >= 1 second")
		} else if q.cmd == w64SetRemoteTO {
			ss.remoteTimeout = time.Duration(q.payload[0]) * time.Second
		}
	case w64Echo:
		q.response = append([]byte{}, q.payload...)
	case w64ForceError:
		q.fail(w64Internal, "Test error")
	case w64ForceTimeout:
		n := 1
		if len(q.payload) > 0 {
			n = int(q.payload[0])
		}
		time.Sleep(time.Duration(n) * time.Second)
	default:
		if w64Deprecated[q.cmd] {
			q.response = cString(fmt.Sprintf("Command id 0x%02x is deprecated", q.cmd))
			return
		}
		q.fail(w64Client, fmt.Sprintf("Undefined command id 0x%02x", q.cmd))
	}
}

// URL expansion as in the firmware: "<$" hex encoding (GET_ENCODED),
// spaces removed, %ser, a leading "!" and %mac
func (ss *w64Session) expand(q *w64Request, raw string, encoded bool) (string, string) {
	if i := strings.IndexByte(raw, 0); i >= 0 && !encoded {
		raw = raw[:i]
	}
	if encoded && strings.Contains(raw, "<$") {
		var b strings.Builder
		src := []byte(raw)
		for i := 0; i < len(src); i++ {
			if src[i] == '<' && i+3 < len(src) && src[i+1] == '$' {
				n := int(src[i+2]) | int(src[i+3])<<8
				i += 4
				for k := 0; k < n && i < len(src); k, i = k+1, i+1 {
					fmt.Fprintf(&b, "%02x", src[i])
				}
				i--
			} else {
				b.WriteByte(src[i])
			}
		}
		raw = b.String()
	}
	if i := strings.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	u := strings.ReplaceAll(raw, " ", "")
	u = strings.ReplaceAll(u, "%ser", ss.server)
	if strings.HasPrefix(u, "!") {
		u = ss.server + u[1:]
	}
	u = strings.ReplaceAll(u, "%mac", q.mac+ss.token)
	if strings.Contains(u, "%auth") {
		return "", "No auth key, please log in at wic64.net"
	}
	if u == "" {
		return "", "URL not specified"
	}
	if len(u) > 2000 {
		return "", "URL too long (max 2000 bytes)"
	}
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return "", "Malformed URL"
	}
	return u, ""
}

func (s *wic64Service) userAgent(q *w64Request) string {
	if q.isLegacy() {
		return "ESP32HTTPClient"
	}
	return "WiC64/wic64.net/" + wic64VersionString
}

func (s *wic64Service) httpGet(ss *w64Session, q *w64Request) {
	u, msg := ss.expand(q, string(q.payload), q.cmd == w64HTTPGetEncoded)
	q.url = u
	if msg != "" {
		q.url = string(bytes.TrimRight(q.payload, "\x00")) + " (" + msg + ")"
		q.failLegacy(w64Client, msg, "!0")
		return
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		q.failLegacy(w64Client, "Malformed URL", "!0")
		return
	}
	body, code, ok := s.fetch(ss, q, req)
	if !ok {
		return
	}
	q.response = body
	if q.isLegacy() {
		if strings.HasSuffix(u, ".prg") && len(body) > 2 {
			q.reported = len(body) - 2 // the legacy firmware's size for program files
		}
		if code == 201 && (strings.HasPrefix(u, "http://x.wic64.net") || strings.HasPrefix(u, "http://t.wic64.net")) {
			fields := bytes.Split(body, []byte{1})
			if len(fields) > 3 {
				q.response = fields[3]
			}
		}
	}
	if patched, n := patchUserportFile(q.response); n > 0 {
		log.Printf("wic64: %s: swapped %d userport accesses for the Command Interface", u, n)
		q.response = patched
	} else if patched, n, err := crunchedPatch(q.response); n > 0 {
		log.Printf("wic64: %s: crunched; swapped %d userport accesses after unpacking", u, n)
		q.response = patched
		if q.isLegacy() && q.reported > 0 {
			q.reported = len(patched) - 2
		}
	} else if err != nil && wic64Log {
		log.Printf("wic64 log: %s: not patched: %v", redactLogin(u), err)
	}
}

func (s *wic64Service) httpPost(ss *w64Session, q *w64Request) {
	if ss.postURL == "" {
		q.failLegacy(w64Client, "URL not specified", "!0")
		return
	}
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mw.SetBoundary("WiC64-Binary-Data")
	part, _ := mw.CreateFormField("data")
	part.Write(q.payload)
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, ss.postURL, &b)
	if err != nil {
		q.failLegacy(w64Client, "Malformed URL", "!0")
		return
	}
	req.Header.Set("Content-Type", `multipart/form-data;boundary="WiC64-Binary-Data"`)
	body, _, ok := s.fetch(ss, q, req)
	if ok {
		q.response = body
	}
}

var w64Client64 = &http.Client{
	Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // as the WiC64 and VICE's emulation do: old servers, old certificates
		DialContext:     publicOnlyDial,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

func (s *wic64Service) fetch(ss *w64Session, q *w64Request, req *http.Request) ([]byte, int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), ss.remoteTimeout+5*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	req.Header.Set("User-Agent", s.userAgent(q))
	resp, err := w64Client64.Do(req)
	if err != nil {
		q.failLegacy(w64Network, "Failed to open connection", "!0")
		return nil, 0, false
	}
	defer resp.Body.Close()
	if k := resp.Header.Get("WiC64-Security-Token-Key"); k != "" {
		ss.tokenKey = k
	}
	if t := resp.Header.Get("WiC64-Security-Token"); t != "" {
		ss.token = t
	}
	if resp.StatusCode >= 400 {
		q.failLegacy(w64Server, fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode)), "!0")
		return nil, resp.StatusCode, false
	}
	limit := int64(0xffff)
	if q.proto == 'E' {
		limit = 16 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		q.failLegacy(w64Network, "Failed to read HTTP response", "!0")
		return nil, resp.StatusCode, false
	}
	return body, resp.StatusCode, true
}

func (s *wic64Service) tcp(ss *w64Session, q *w64Request) {
	c := ss.tcp
	// The last read reached the C64: forget what it was sent
	if c != nil && c.sent > 0 {
		c.mu.Lock()
		c.buf = c.buf[c.sent:]
		c.sent = 0
		c.mu.Unlock()
	}
	connected := func() bool {
		if c == nil {
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.buf) > 0 || c.err == nil
	}
	switch q.cmd {
	case w64TCPOpen:
		if len(q.payload) == 0 {
			q.failLegacy(w64Client, "No URL specified", "!0")
			return
		}
		if c != nil {
			c.conn.Close()
			ss.tcp = nil
		}
		target := string(bytes.TrimRight(q.payload, "\x00"))
		host, port, _ := strings.Cut(target, ":")
		conn, err := publicOnlyDial(context.Background(), "tcp", net.JoinHostPort(host, strconv.Itoa(atoiPort(port))))
		if err != nil {
			q.failLegacy(w64Network, "Could not open connection", "!E")
			return
		}
		ss.tcp = &w64TCP{conn: conn}
		go ss.tcp.readLoop()
		q.successLegacy("Success", "0")
	case w64TCPClose:
		if c != nil {
			c.conn.Close()
			ss.tcp = nil
		}
		q.successLegacy("Success", "0")
	case w64TCPAvailable:
		if !connected() {
			q.failLegacy(w64Network, "TCP connection closed", "!E")
			return
		}
		c.mu.Lock()
		n := len(c.buf)
		c.mu.Unlock()
		if n > 0xffff {
			n = 0xffff
		}
		q.response = []byte{byte(n), byte(n >> 8)}
	case w64TCPRead:
		if !connected() {
			q.failLegacy(w64Network, "TCP connection closed", "!E")
			return
		}
		max := 8192
		if len(q.payload) == 2 {
			if m := int(q.payload[0]) | int(q.payload[1])<<8; m > 0 && m < max {
				max = m
			}
		}
		c.mu.Lock()
		n := len(c.buf)
		if n > max {
			n = max
		}
		q.response = append([]byte{}, c.buf[:n]...)
		c.sent = n
		c.mu.Unlock()
	case w64TCPWrite:
		if c == nil {
			q.failLegacy(w64Network, "TCP connection closed", "!E")
			return
		}
		c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if n, err := c.conn.Write(q.payload); err != nil || n != len(q.payload) {
			q.failLegacy(w64Network, "Failed to write TCP data", "!E")
			return
		}
		q.successLegacy("Success", "0")
	}
}

func (c *w64TCP) readLoop() {
	b := make([]byte, 4096)
	for {
		n, err := c.conn.Read(b)
		c.mu.Lock()
		if len(c.buf)+n <= 1<<20 {
			c.buf = append(c.buf, b[:n]...)
		}
		if err != nil {
			c.err = err
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
	}
}

func atoiPort(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 || n > 65535 {
		return 80
	}
	return n
}

// Connections only to public addresses, so the relay can't be used to reach
// the network it runs on
func publicOnlyDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		if !wic64AllowPrivate && (ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsUnspecified()) {
			continue
		}
		return d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
	}
	return nil, fmt.Errorf("%s: no public address", host)
}

// Set by -wic64-lan: allow WiC64 programs to reach the relay's own network
var wic64AllowPrivate bool

// The firmware's ascii2petscii
func asciiToPETSCII(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		switch {
		case c >= 0x5b && c <= 0x7e:
			c ^= 0x20
		case c >= 'A' && c <= 'Z':
			c |= 0x80
		}
		out[i] = c
	}
	return out
}
