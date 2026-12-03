// The APOD from NASA's web site, for when NASA's API is down.
//
// APOD now lives on science.nasa.gov: today's is at /apod/, each day is an
// "image article" whose address ends in its title, e.g.
// /image-article/apod-2026-december-3-the-dragons-egg/. A day's address is
// found from the links the relay has already seen (the archive page lists
// the latest days; each day links to the day before and after), walking
// back a day at a time when needed.
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	reHero     = regexp.MustCompile(`(?is)class="media-detail-hero__media[^"]*"(.*?)(?:</figure>|</iframe>)`)
	reImg      = regexp.MustCompile(`(?is)<img[^>]+src\s*=\s*"([^"]+)"`)
	reIframe   = regexp.MustCompile(`(?is)<iframe[^>]+src\s*=\s*"([^"]+)"`)
	reYouTube  = regexp.MustCompile(`youtube(?:-nocookie)?\.com/embed/([A-Za-z0-9_-]{6,})`)
	reTitle    = regexp.MustCompile(`(?is)<h([12])[^>]*>(.*?)</h[12]>`) // h2 on /apod/, h1 on a day's page
	reExplain  = regexp.MustCompile(`(?is)<strong>\s*explanation:?\s*</strong>(.*?)(?:<br\s*/?>\s*<br\s*/?>|<strong>\s*tomorrow|</p>)`)
	reMetaDate = regexp.MustCompile(`(?is)<th[^>]*>\s*date:?\s*</th>\s*<td[^>]*>(.*?)</td>`)
	reCredit   = regexp.MustCompile(`(?is)<th[^>]*>[^<]*credit[^<]*</th>\s*<td[^>]*>(.*?)</td>`)
	reArticle  = regexp.MustCompile(`https://science\.nasa\.gov/image-article/apod-([a-z0-9-]+)/`)
	reSlugYMD  = regexp.MustCompile(`^(\d{4})-([a-z]+)-(\d{1,2})-`)
	reSlugDMY  = regexp.MustCompile(`^(\d{1,2})-([a-z]+)-(\d{4})-`)
	reTag      = regexp.MustCompile(`(?s)<[^>]*>`)
	rePunct    = regexp.MustCompile(` ([,.;:?!)])`)
)

var months = map[string]time.Month{
	"january": 1, "february": 2, "march": 3, "april": 4, "may": 5, "june": 6, "july": 7,
	"august": 8, "september": 9, "october": 10, "november": 11, "december": 12,
}

// Day pages seen so far: date -> address
var (
	pagesMu sync.Mutex
	pages   = map[string]string{}
	walked  = map[string]bool{} // days already fetched to walk back from
)

func apodSiteBase() string {
	if b := os.Getenv("APOD_PAGE_URL"); b != "" {
		return strings.TrimSuffix(b, "/") + "/"
	}
	return "https://science.nasa.gov/apod/"
}

// The date in a day page's address, or ""
func slugDate(slug string) string {
	var y, d int
	var mon string
	if m := reSlugYMD.FindStringSubmatch(slug); m != nil {
		y, _ = strconv.Atoi(m[1])
		mon = m[2]
		d, _ = strconv.Atoi(m[3])
	} else if m := reSlugDMY.FindStringSubmatch(slug); m != nil {
		d, _ = strconv.Atoi(m[1])
		mon = m[2]
		y, _ = strconv.Atoi(m[3])
	} else {
		return ""
	}
	mo, ok := months[mon]
	if !ok || d < 1 || d > 31 {
		return ""
	}
	return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// Remember every day page linked from doc
func learnPages(doc string) {
	pagesMu.Lock()
	defer pagesMu.Unlock()
	for _, m := range reArticle.FindAllStringSubmatch(doc, -1) {
		if d := slugDate(m[1]); d != "" {
			pages[d] = m[0]
		}
	}
}

func knownPage(date string) string {
	pagesMu.Lock()
	defer pagesMu.Unlock()
	return pages[date]
}

// The known day closest after date (to walk back from)
func nearestAfter(date string) string {
	pagesMu.Lock()
	defer pagesMu.Unlock()
	best := ""
	for d := range pages {
		if d > date && !walked[d] && (best == "" || d < best) {
			best = d
		}
	}
	return best
}

func (a *apodService) getPage(u string) (string, error) {
	resp, err := a.client.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", u, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	doc := string(data)
	learnPages(doc)
	return doc, nil
}

func (a *apodService) fromPage(date string) (apodJSON, error) {
	base := apodSiteBase()

	// Today: the APOD page itself
	if date == apodToday().Format("2006-01-02") {
		doc, err := a.getPage(base)
		if err != nil {
			return apodJSON{}, err
		}
		j, err := parseAPODPage(doc, date)
		if err == nil && j.Date == date {
			return j, nil
		}
		// Not posted yet in NASA's time zone, or another day shown: by address
	}

	if knownPage(date) == "" {
		a.getPage(base + "archive/") // lists the latest days
	}
	// Walk back from the nearest later day, a page at a time
	for steps := 0; knownPage(date) == "" && steps < 45; steps++ {
		from := nearestAfter(date)
		if from == "" {
			break
		}
		if _, err := a.getPage(knownPage(from)); err != nil {
			return apodJSON{}, err
		}
		pagesMu.Lock()
		walked[from] = true
		pagesMu.Unlock()
	}
	u := knownPage(date)
	if u == "" {
		return apodJSON{}, fmt.Errorf("no page found for %s", date)
	}
	doc, err := a.getPage(u)
	if err != nil {
		return apodJSON{}, err
	}
	return parseAPODPage(doc, date)
}

func parseAPODPage(doc, date string) (apodJSON, error) {
	j := apodJSON{Date: date}

	if m := reMetaDate.FindStringSubmatch(doc); m != nil {
		if t, err := time.Parse("January 2, 2006", clean(m[1])); err == nil {
			j.Date = t.Format("2006-01-02")
		}
	}

	// The picture or video, in the page's media block
	start := 0
	if h := reHero.FindStringIndex(doc); h != nil {
		hero := doc[h[0]:h[1]]
		start = h[1]
		if m := reIframe.FindStringSubmatch(hero); m != nil {
			if y := reYouTube.FindStringSubmatch(m[1]); y != nil {
				j.MediaType, j.Thumbnail = "video", "https://img.youtube.com/vi/"+y[1]+"/hqdefault.jpg"
			} else {
				j.MediaType = "other" // a video we can't get a picture of
			}
		} else if m := reImg.FindStringSubmatch(hero); m != nil {
			j.MediaType, j.URL = "image", sizedImage(html.UnescapeString(m[1]))
		}
	}

	rest := doc[start:]
	if m := reTitle.FindStringSubmatch(rest); m != nil {
		j.Title = clean(m[2])
	}
	if m := reExplain.FindStringSubmatch(rest); m != nil {
		j.Explanation = clean(m[1])
	}
	if m := reCredit.FindStringSubmatch(rest); m != nil {
		j.Copyright = clean(m[1])
	}
	if j.Title == "" || j.Explanation == "" {
		return j, errors.New("title or explanation not found")
	}
	return j, nil
}

// NASA's image server resizes on request: 1024 is plenty for 320x200
func sizedImage(u string) string {
	if i := strings.Index(u, "?"); i >= 0 && strings.Contains(u, "/dynamicimage/") {
		return u[:i] + "?w=1024&h=1024&fit=clip"
	}
	return u
}

// HTML to plain text: tags dropped, entities decoded, spaces collapsed
func clean(s string) string {
	s = reTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	s = rePunct.ReplaceAllString(s, "$1") // "swirl ?" left by a dropped tag
	return strings.TrimSpace(s)
}
