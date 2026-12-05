package feed

import (
	"bytes"
	"encoding/xml"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itlightning/dateparse"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"

	"github.com/raphi011/lectern/internal/article"
)

// errNotFeed means a document is neither RSS nor Atom.
var errNotFeed = errors.New("feed: not an RSS or Atom document")

// Limits on text taken from a feed, in characters.
const (
	maxTitleLen   = 300
	maxExcerptLen = 300
)

// document is a parsed feed.
type document struct {
	Title   string
	SiteURL string
	Entries []article.Entry
}

// link is an RSS <link>text</link> or an Atom <link href rel>. Without a
// namespace in the tag, encoding/xml matches both, and atom:link in RSS.
type link struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Text string `xml:",chardata"`
}

type rssItem struct {
	Title string `xml:"title"`
	Links []link `xml:"link"`
	GUID  struct {
		Value       string `xml:",chardata"`
		IsPermaLink string `xml:"isPermaLink,attr"`
	} `xml:"guid"`
	Description string `xml:"description"`
	Encoded     string `xml:"encoded"` // content:encoded
	PubDate     string `xml:"pubDate"`
	Date        string `xml:"date"` // dc:date, RSS 1.0
}

type atomEntry struct {
	Title     string `xml:"title"`
	Links     []link `xml:"link"`
	Summary   string `xml:"summary"`
	Content   string `xml:"content"`
	Published string `xml:"published"`
	Updated   string `xml:"updated"`
}

// xmlFeed decodes RSS 2.0 (<rss><channel>), RSS 1.0 (<rdf:RDF>, items
// beside the channel) and Atom (<feed>).
type xmlFeed struct {
	XMLName xml.Name
	Channel struct {
		Title string    `xml:"title"`
		Links []link    `xml:"link"`
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
	Items   []rssItem   `xml:"item"`
	Title   string      `xml:"title"`
	Links   []link      `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

// parse reads an RSS or Atom document fetched from base.
func parse(body []byte, base *url.URL) (document, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.CharsetReader = charset.NewReaderLabel
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var f xmlFeed
	if err := dec.Decode(&f); err != nil {
		return document{}, errors.Join(errNotFeed, err)
	}
	var d document
	switch strings.ToLower(f.XMLName.Local) {
	case "rss", "rdf":
		d.Title = plainText(f.Channel.Title, maxTitleLen)
		d.SiteURL = resolve(base, rssLink(f.Channel.Links))
		for _, it := range append(f.Channel.Items, f.Items...) {
			href := rssLink(it.Links)
			if href == "" && it.GUID.IsPermaLink != "false" {
				href = strings.TrimSpace(it.GUID.Value)
			}
			d.Entries = append(d.Entries, article.Entry{
				URL:       resolve(base, href),
				Title:     plainText(it.Title, maxTitleLen),
				Excerpt:   plainText(firstNonEmpty(it.Description, it.Encoded), maxExcerptLen),
				Published: parseDate(firstNonEmpty(it.PubDate, it.Date)),
			})
		}
	case "feed":
		d.Title = plainText(f.Title, maxTitleLen)
		d.SiteURL = resolve(base, atomLink(f.Links))
		for _, e := range f.Entries {
			d.Entries = append(d.Entries, article.Entry{
				URL:       resolve(base, atomLink(e.Links)),
				Title:     plainText(e.Title, maxTitleLen),
				Excerpt:   plainText(firstNonEmpty(e.Summary, e.Content), maxExcerptLen),
				Published: parseDate(firstNonEmpty(e.Published, e.Updated)),
			})
		}
	default:
		return document{}, errNotFeed
	}
	return d, nil
}

// rssLink is the first <link> with text; atom:link elements have none.
func rssLink(links []link) string {
	for _, l := range links {
		if s := strings.TrimSpace(l.Text); s != "" {
			return s
		}
	}
	return ""
}

// atomLink is the alternate link: rel="alternate" or no rel.
func atomLink(links []link) string {
	for _, l := range links {
		if l.Rel == "" || l.Rel == "alternate" {
			return strings.TrimSpace(l.Href)
		}
	}
	return ""
}

func resolve(base *url.URL, href string) string {
	if href == "" {
		return ""
	}
	u, err := base.Parse(href)
	if err != nil {
		return ""
	}
	return u.String()
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func parseDate(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	t, err := dateparse.ParseAny(s)
	if err != nil {
		return nil
	}
	return &t
}

// plainText strips markup from s (feeds put HTML in titles and summaries),
// collapses white space and cuts it to max characters.
func plainText(s string, maxLen int) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(s))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.TextToken {
			b.Write(z.Text())
			b.WriteByte(' ')
		}
	}
	return collapse(b.String(), maxLen)
}

// collapse collapses white space in s and cuts it to max characters.
func collapse(s string, maxLen int) string {
	out := strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(out) > maxLen {
		r := []rune(out)
		out = strings.TrimSpace(string(r[:maxLen-1])) + "…"
	}
	return out
}

// discover returns the first RSS or Atom feed a page advertises with
// <link rel="alternate">, resolved against base, or "".
func discover(page []byte, contentType string, base *url.URL) string {
	r, err := charset.NewReader(bytes.NewReader(page), contentType)
	if err != nil {
		return ""
	}
	z := html.NewTokenizer(r)
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			if atom.Lookup(name) == atom.Body {
				return ""
			}
			if atom.Lookup(name) != atom.Link || !hasAttr {
				continue
			}
			var rel, typ, href string
			for {
				k, v, more := z.TagAttr()
				switch string(k) {
				case "rel":
					rel = strings.ToLower(string(v))
				case "type":
					typ = strings.ToLower(string(v))
				case "href":
					href = string(v)
				}
				if !more {
					break
				}
			}
			if strings.Contains(" "+rel+" ", " alternate ") &&
				(typ == "application/rss+xml" || typ == "application/atom+xml") && href != "" {
				return resolve(base, href)
			}
		}
	}
}
