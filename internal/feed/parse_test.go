package feed

import (
	"net/url"
	"testing"
)

func TestParse(t *testing.T) {
	base, _ := url.Parse("https://blog.example.com/feed.xml")
	cases := map[string]struct {
		doc       string
		title     string
		site      string
		urls      []string
		titles    []string
		published []bool
	}{
		"rss2": {
			doc: `<?xml version="1.0" encoding="ISO-8859-1"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:content="http://purl.org/rss/1.0/modules/content/">
<channel><title>Caf` + "\xe9" + ` notes</title><atom:link href="https://blog.example.com/feed.xml" rel="self"/><link>https://blog.example.com/</link>
<item><title>First &amp; best</title><link>/posts/1</link><pubDate>Sat, 05 Dec 2026 09:00:00 +0000</pubDate>
<description>&lt;p&gt;Hello &lt;b&gt;world&lt;/b&gt;&lt;/p&gt;</description></item>
<item><title><![CDATA[Second <em>one</em>]]></title><guid>https://blog.example.com/posts/2</guid><pubDate>not a date</pubDate></item>
<item><title>No link</title><guid isPermaLink="false">abc</guid></item>
</channel></rss>`,
			title: "Café notes", site: "https://blog.example.com/",
			urls:      []string{"https://blog.example.com/posts/1", "https://blog.example.com/posts/2", ""},
			titles:    []string{"First & best", "Second one", "No link"},
			published: []bool{true, false, false},
		},
		"atom": {
			doc: `<feed xmlns="http://www.w3.org/2005/Atom"><title type="html">Atom &lt;i&gt;log&lt;/i&gt;</title>
<link rel="self" href="/atom.xml"/><link href="https://atom.example.com/"/>
<entry><title>A</title><link rel="replies" href="/a/comments"/><link rel="alternate" href="https://atom.example.com/a"/>
<updated>2026-12-01T10:00:00Z</updated><summary>Short</summary></entry></feed>`,
			title: "Atom log", site: "https://atom.example.com/",
			urls: []string{"https://atom.example.com/a"}, titles: []string{"A"}, published: []bool{true},
		},
		"rss1": {
			doc: `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns="http://purl.org/rss/1.0/" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel><title>RDF</title><link>https://rdf.example.com/</link></channel>
<item><title>One</title><link>https://rdf.example.com/1</link><dc:date>2026-11-30T08:00:00+01:00</dc:date></item></rdf:RDF>`,
			title: "RDF", site: "https://rdf.example.com/",
			urls: []string{"https://rdf.example.com/1"}, titles: []string{"One"}, published: []bool{true},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, err := parse([]byte(c.doc), base)
			if err != nil {
				t.Fatal(err)
			}
			if d.Title != c.title || d.SiteURL != c.site {
				t.Errorf("title, site = %q, %q", d.Title, d.SiteURL)
			}
			if len(d.Entries) != len(c.urls) {
				t.Fatalf("entries = %+v", d.Entries)
			}
			for i, e := range d.Entries {
				if e.URL != c.urls[i] || e.Title != c.titles[i] || (e.Published != nil) != c.published[i] {
					t.Errorf("entry %d = %+v", i, e)
				}
			}
		})
	}
	if d, _ := parse([]byte(cases["rss2"].doc), base); d.Entries[0].Excerpt != "Hello world" {
		t.Errorf("excerpt = %q", d.Entries[0].Excerpt)
	}
	for _, bad := range []string{"<html><body>hi</body></html>", "not xml at all", ""} {
		if _, err := parse([]byte(bad), base); err == nil {
			t.Errorf("parse(%q) succeeded", bad)
		}
	}
}

func TestDiscover(t *testing.T) {
	base, _ := url.Parse("https://site.example.com/blog/")
	page := `<html><head><link rel="stylesheet" href="/a.css"><link rel="alternate" type="application/json" href="/feed.json">
<link rel="Alternate" type="application/atom+xml" href="atom.xml"></head><body><link rel="alternate" type="application/rss+xml" href="/late.xml"></body></html>`
	if got := discover([]byte(page), "text/html", base); got != "https://site.example.com/blog/atom.xml" {
		t.Errorf("discover = %q", got)
	}
	if got := discover([]byte(`<html><body><link rel="alternate" type="application/rss+xml" href="/x"></body></html>`), "text/html", base); got != "" {
		t.Errorf("link in body = %q, want none", got)
	}
}

func TestBackoff(t *testing.T) {
	for n, want := range map[int]string{1: "2h0m0s", 2: "4h0m0s", 4: "16h0m0s", 5: "24h0m0s", 50: "24h0m0s"} {
		if got := backoff(Interval, n).String(); got != want {
			t.Errorf("backoff(%d) = %s, want %s", n, got, want)
		}
	}
}
