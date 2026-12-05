package feed

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

type outline struct {
	Text     string    `xml:"text,attr"`
	Title    string    `xml:"title,attr,omitempty"`
	Type     string    `xml:"type,attr,omitempty"`
	XMLURL   string    `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string    `xml:"htmlUrl,attr,omitempty"`
	Outlines []outline `xml:"outline"`
}

type opml struct {
	XMLName xml.Name `xml:"opml"`
	Version string   `xml:"version,attr"`
	Head    struct {
		Title string `xml:"title"`
	} `xml:"head"`
	Body struct {
		Outlines []outline `xml:"outline"`
	} `xml:"body"`
}

// Subscription is a feed listed in an OPML file.
type Subscription struct {
	URL   string
	Title string
}

// ParseOPML returns the feeds an OPML file lists, folders flattened. An
// unreadable file is a form.FieldErrors for field "file".
// shortcut: OPML folders are dropped, not turned into default tags; map them if people ask.
func ParseOPML(r io.Reader) ([]Subscription, error) {
	var doc opml
	dec := xml.NewDecoder(r)
	dec.Strict = false
	if err := dec.Decode(&doc); err != nil {
		return nil, form.FieldErrors{"file": "import.error.opml"}
	}
	var out []Subscription
	var walk func([]outline)
	walk = func(os []outline) {
		for _, o := range os {
			if o.XMLURL != "" {
				out = append(out, Subscription{URL: o.XMLURL, Title: firstNonEmpty(o.Title, o.Text)})
			}
			walk(o.Outlines)
		}
	}
	walk(doc.Body.Outlines)
	return out, nil
}

// Import follows the feeds of an OPML file the user does not follow yet
// and returns how many were new. They are fetched at the next poll.
func Import(ctx context.Context, sc store.Scoped, subs []Subscription, now time.Time) (added int, err error) {
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		for _, sub := range subs {
			u, err := fetch.ParseURL(sub.URL)
			if err != nil || len(u.String()) > maxURLLen {
				continue
			}
			res, err := q.Exec(ctx, `INSERT INTO feeds (id, user_id, url, url_key, title, site_url, save_all, default_tags,
					etag, last_modified, fetch_error, error_count, next_fetch_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, '', ?, '', '', '', '', 0, ?, ?, ?)
				ON CONFLICT (user_id, url_key) DO NOTHING`,
				store.NewID(), sc.UserID(), u.String(), article.Key(u), title(plainText(sub.Title, maxTitleLen), u), false,
				store.T(now), store.T(now), store.T(now))
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			added += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("feed: import: %w", err)
	}
	return added, nil
}

// WriteOPML writes the user's feeds as an OPML 2.0 file.
func WriteOPML(ctx context.Context, sc store.Scoped, w io.Writer) error {
	feeds, err := List(ctx, sc)
	if err != nil {
		return err
	}
	doc := opml{Version: "2.0"}
	doc.Head.Title = "Lectern"
	for _, f := range feeds {
		if f.Kind == KindSite {
			continue // OPML has no place for a rule
		}
		doc.Body.Outlines = append(doc.Body.Outlines, outline{
			Text: f.Title, Title: f.Title, Type: "rss", XMLURL: f.URL, HTMLURL: f.SiteURL,
		})
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("feed: write opml: %w", err)
	}
	return enc.Close()
}
