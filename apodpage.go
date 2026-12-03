// The APOD from its web page, for when NASA's API is down. The page has
// looked the same since 1995: the date, the picture (or a video in an
// iframe), then the title in <b>, the credit, and "Explanation:".
//
// Sid Choudhuri (m0nde). GPL-3.0-or-later.
package main

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	reImg     = regexp.MustCompile(`(?is)<img[^>]+src\s*=\s*"([^"]+)"`)
	reIframe  = regexp.MustCompile(`(?is)<iframe[^>]+src\s*=\s*"([^"]+)"`)
	reTitle   = regexp.MustCompile(`(?is)<b>(.*?)</b>`)
	reCredit  = regexp.MustCompile(`(?is)<b>\s*[^<]*credit[^<]*</b>(.*?)</center>`)
	reExplain = regexp.MustCompile(`(?is)<b>\s*explanation:?\s*</b>(.*?)(?:<p>\s*<center>|tomorrow's picture|<hr)`)
	reTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	rePunct   = regexp.MustCompile(` ([,.;:?!)])`)
	reYouTube = regexp.MustCompile(`youtube(?:-nocookie)?\.com/embed/([A-Za-z0-9_-]{6,})`)
)

func apodPageBase() string {
	if b := os.Getenv("APOD_PAGE_URL"); b != "" {
		return b
	}
	return "https://apod.nasa.gov/apod/"
}

func (a *apodService) fromPage(date string) (apodJSON, error) {
	var j apodJSON
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return j, err
	}
	base := apodPageBase()
	page := base + "ap" + t.Format("060102") + ".html"

	resp, err := a.client.Get(page)
	if err != nil {
		return j, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return j, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return j, err
	}
	return parseAPODPage(string(data), date, page)
}

func parseAPODPage(doc, date, page string) (apodJSON, error) {
	j := apodJSON{Date: date}
	pageURL, _ := url.Parse(page)

	// The picture or video comes first; the title is the first <b> after it
	start := 0
	if m := reIframe.FindStringSubmatchIndex(doc); m != nil && reYouTube.MatchString(doc[m[2]:m[3]]) {
		id := reYouTube.FindStringSubmatch(doc[m[2]:m[3]])[1]
		j.MediaType, j.Thumbnail = "video", "https://img.youtube.com/vi/"+id+"/hqdefault.jpg"
		start = m[1]
	} else if m := reImg.FindStringSubmatchIndex(doc); m != nil {
		if u, err := pageURL.Parse(strings.TrimSpace(doc[m[2]:m[3]])); err == nil {
			j.MediaType, j.URL = "image", u.String()
		}
		start = m[1]
	} else if m := reIframe.FindStringSubmatchIndex(doc); m != nil {
		j.MediaType = "other" // a video we can't get a picture of
		start = m[1]
	}

	rest := doc[start:]
	if m := reTitle.FindStringSubmatch(rest); m != nil {
		j.Title = clean(m[1])
	}
	if m := reCredit.FindStringSubmatch(rest); m != nil {
		j.Copyright = clean(m[1])
	}
	if m := reExplain.FindStringSubmatch(rest); m != nil {
		j.Explanation = clean(m[1])
	}
	if j.Title == "" || j.Explanation == "" {
		return j, fmt.Errorf("page %s: title or explanation not found", page)
	}
	return j, nil
}

// HTML to plain text: tags dropped, entities decoded, spaces collapsed
func clean(s string) string {
	s = reTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	s = rePunct.ReplaceAllString(s, "$1") // "swirl ?" left by a dropped tag
	return strings.TrimSpace(s)
}
