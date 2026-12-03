// NASA's Astronomy Picture of the Day for the C64, served by the relay:
//
//	GET /c64/apod[?date=YYYY-MM-DD][&offset=-1]    the picture (binary, below)
//	GET /c64/apod/text[?date=...][&offset=...]     title and explanation (text)
//
// The picture is converted to multicolour (160x200, Koala layout), fitted
// into the middle 23 character rows: the top and bottom rows are left black
// for a title and the keys. The reply:
//
//	0..9     the date, "YYYY-MM-DD"
//	10       'i' picture, 'v' video (its thumbnail), '-' nothing to show
//	11..50   the title, 40 characters (ASCII, space padded)
//	51..     bitmap (8000), screen (1000), colour (1000), background (1)
//
// The text is ASCII, wrapped at 40 columns, lines ending in "\n".
//
// Each date is converted once and kept. The NASA API key comes from the
// NASA_API_KEY variable (DEMO_KEY when it isn't set).
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	apodFirst = "1995-06-16" // the first APOD
	koalaSize = 10001
	apodHead  = 51
)

type apodEntry struct {
	date  string
	kind  byte
	title string
	text  string
	pic   []byte // apodHead + koalaSize, or nil when there's no picture
}

type apodService struct {
	apiURL string
	apiKey string
	client *http.Client
	mu     sync.Mutex
	cache  map[string]*apodEntry
	// One conversion at a time; others for the same date wait for it
	busy sync.Mutex
}

func newAPOD() *apodService {
	api := os.Getenv("NASA_API_URL")
	if api == "" {
		api = "https://api.nasa.gov/planetary/apod"
	}
	key := os.Getenv("NASA_API_KEY")
	if key == "" {
		key = "DEMO_KEY"
	}
	return &apodService{
		apiURL: api,
		apiKey: key,
		client: &http.Client{Timeout: 25 * time.Second},
		cache:  map[string]*apodEntry{},
	}
}

// Today in NASA's time zone (APOD changes at midnight US Eastern)
func apodToday() time.Time {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	n := time.Now().In(loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// The date asked for: date (default today) plus offset days, kept between
// the first APOD and today
func apodDate(q url.Values) string {
	today := apodToday()
	d := today
	if s := q.Get("date"); s != "" {
		if t, err := time.Parse("2006-01-02", s); err == nil {
			d = t
		}
	}
	if s := q.Get("offset"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > -40000 && n < 40000 {
			d = d.AddDate(0, 0, n)
		}
	}
	first, _ := time.Parse("2006-01-02", apodFirst)
	if d.Before(first) {
		d = first
	}
	if d.After(today) {
		d = today
	}
	return d.Format("2006-01-02")
}

func (a *apodService) ServeHTTP(w http.ResponseWriter, r *http.Request) (int, string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "only GET", http.StatusMethodNotAllowed)
		return http.StatusMethodNotAllowed, r.URL.Path
	}
	date := apodDate(r.URL.Query())
	e, err := a.get(date)
	if err != nil {
		log.Printf("apod %s: %v", date, err)
		http.Error(w, "apod: "+err.Error(), http.StatusBadGateway)
		return http.StatusBadGateway, r.URL.Path + " " + date
	}
	if strings.HasSuffix(r.URL.Path, "/text") {
		w.Header().Set("Content-Type", "text/plain; charset=us-ascii")
		w.Header().Set("Content-Length", strconv.Itoa(len(e.text)))
		io.WriteString(w, e.text)
		return http.StatusOK, r.URL.Path + " " + date
	}
	out := make([]byte, apodHead+koalaSize)
	copy(out, e.date)
	out[10] = e.kind
	copy(out[11:51], fmt.Sprintf("%-40.40s", e.title))
	if e.pic != nil {
		copy(out[apodHead:], e.pic)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.Write(out)
	return http.StatusOK, r.URL.Path + " " + date
}

func (a *apodService) get(date string) (*apodEntry, error) {
	a.mu.Lock()
	e := a.cache[date]
	a.mu.Unlock()
	if e != nil {
		return e, nil
	}
	a.busy.Lock()
	defer a.busy.Unlock()
	a.mu.Lock()
	e = a.cache[date]
	a.mu.Unlock()
	if e != nil {
		return e, nil
	}
	e, err := a.fetch(date)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if len(a.cache) > 200 {
		a.cache = map[string]*apodEntry{}
	}
	// Today's entry can still change on NASA's side; keep it for an hour only
	if date != apodToday().Format("2006-01-02") {
		a.cache[date] = e
	} else {
		a.cache[date] = e
		go func() {
			time.Sleep(time.Hour)
			a.mu.Lock()
			delete(a.cache, date)
			a.mu.Unlock()
		}()
	}
	a.mu.Unlock()
	return e, nil
}

type apodJSON struct {
	Date        string `json:"date"`
	Title       string `json:"title"`
	Explanation string `json:"explanation"`
	Copyright   string `json:"copyright"`
	MediaType   string `json:"media_type"`
	URL         string `json:"url"`
	HDURL       string `json:"hdurl"`
	Thumbnail   string `json:"thumbnail_url"`
}

func (a *apodService) fetch(date string) (*apodEntry, error) {
	j, err := a.fromAPI(date)
	if err != nil {
		err = a.hideKey(err)
		// NASA's API is down now and then, sometimes for days: read the
		// day's page on apod.nasa.gov instead
		var perr error
		j, perr = a.fromPage(date)
		if perr != nil {
			return nil, fmt.Errorf("%v; page: %v", err, a.hideKey(perr))
		}
		log.Printf("apod %s: from the page (%v)", date, err)
	}
	if j.Date == "" {
		j.Date = date
	}

	e := &apodEntry{date: j.Date, kind: '-', title: ascii(j.Title)}
	e.text = apodText(j)

	src := ""
	switch j.MediaType {
	case "image":
		src, e.kind = j.URL, 'i'
	case "video":
		src, e.kind = j.Thumbnail, 'v'
	}
	if src != "" {
		img, err := a.image(src)
		if err == nil {
			e.pic = toKoala(img)
		} else {
			e.kind = '-'
		}
	}
	return e, nil
}

// Errors can carry the request URL: keep the API key out of logs and replies
func (a *apodService) hideKey(err error) error {
	if err == nil || a.apiKey == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), a.apiKey, "KEY"))
}

func (a *apodService) fromAPI(date string) (apodJSON, error) {
	var j apodJSON
	q := url.Values{"api_key": {a.apiKey}, "date": {date}, "thumbs": {"true"}}
	resp, err := a.client.Get(a.apiURL + "?" + q.Encode())
	if err != nil {
		return j, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return j, fmt.Errorf("NASA API: %s", resp.Status)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&j)
	return j, err
}

func (a *apodService) image(src string) (image.Image, error) {
	resp, err := a.client.Get(src)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// Title, date, credit and explanation, wrapped at 40 columns
func apodText(j apodJSON) string {
	var b strings.Builder
	for _, l := range wrap(ascii(j.Title), 40) {
		b.WriteString(l + "\n")
	}
	b.WriteString(j.Date + "\n")
	if c := ascii(strings.Join(strings.Fields(j.Copyright), " ")); c != "" {
		for _, l := range wrap("Credit: "+c, 40) {
			b.WriteString(l + "\n")
		}
	}
	b.WriteString("\n")
	for _, l := range wrap(ascii(j.Explanation), 40) {
		b.WriteString(l + "\n")
	}
	s := b.String()
	if len(s) > 4000 {
		s = s[:4000]
	}
	return s
}

// Plain printable ASCII: common typography mapped, the rest dropped
func ascii(s string) string {
	repl := strings.NewReplacer("‘", "'", "’", "'", "“", "\"", "”", "\"",
		"–", "-", "—", "-", "…", "...", " ", " ", "°", " deg")
	s = repl.Replace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r >= 32 && r < 127:
			b.WriteRune(r)
		case r >= 0xC0 && r <= 0x17F:
			b.WriteRune(fold(r))
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Accented Latin letters to their plain letter
func fold(r rune) rune {
	const from = "ÀÁÂÃÄÅàáâãäåÈÉÊËèéêëÌÍÎÏìíîïÒÓÔÕÖØòóôõöøÙÚÛÜùúûüÇçÑñÝýÿ"
	const to = "AAAAAAaaaaaaEEEEeeeeIIIIiiiiOOOOOOooooooUUUUuuuuCcNnYyy"
	f := []rune(from)
	t := []rune(to)
	for i, c := range f {
		if c == r {
			return t[i]
		}
	}
	return '?'
}

func wrap(s string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		for len(w) > width {
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			lines = append(lines, w[:width])
			w = w[width:]
		}
		switch {
		case line == "":
			line = w
		case len(line)+1+len(w) <= width:
			line += " " + w
		default:
			lines = append(lines, line)
			line = w
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
