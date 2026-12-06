package feed

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"github.com/google/uuid"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/store"
)

// Kinds of source a feeds row follows.
const (
	KindFeed = "feed"
	// KindSite is a site without a feed, read with a Rule from its list
	// page or sitemap.
	KindSite = "site"
)

const (
	// SiteInterval is how often a site is checked.
	SiteInterval = 6 * time.Hour
	// maxSiteEntries are taken from a list page per check, newest first
	// when it has dates, else in page order.
	maxSiteEntries = 100
	maxSelectorLen = 300
	// minListLinks is how many posts a list must show to be detected.
	minListLinks = 3
)

// Rule says where the posts are on a list page or in a sitemap. Title and
// Date are looked for inside the link first, then in the element around
// it that holds no other post link.
type Rule struct {
	// Link selects the post links: an element's href, else its text (a
	// sitemap's <loc>).
	Link string
	// Title selects a post's title; "" means the link text.
	Title string
	// Date selects a post's date, read from datetime, content or text; ""
	// means posts have no dates.
	Date string
}

// rule is a compiled Rule; title and date are nil when not set.
type rule struct{ link, title, date cascadia.Selector }

// compile checks the selectors. Bad ones are a form.FieldErrors keyed
// link_selector, title_selector and date_selector.
func (r Rule) compile() (rule, error) {
	var c rule
	errs := form.FieldErrors{}
	sel := func(field, s string, required bool) cascadia.Selector {
		s = strings.TrimSpace(s)
		if s == "" {
			if required {
				errs[field] = "site.error.required"
			}
			return nil
		}
		m, err := cascadia.Compile(s)
		if err != nil || len(s) > maxSelectorLen {
			errs[field] = "site.error.selector"
			return nil
		}
		return m
	}
	c.link = sel("link_selector", r.Link, true)
	c.title = sel("title_selector", r.Title, false)
	c.date = sel("date_selector", r.Date, false)
	if len(errs) > 0 {
		return rule{}, errs
	}
	return c, nil
}

// page is a parsed list page or sitemap.
type page struct {
	doc  *html.Node
	base *url.URL
	// scope limits a sitemap, which lists the whole site, to the part
	// the user follows; nil for list pages.
	scope func(*url.URL) bool
}

// parsePage parses a fetched page or sitemap. siteURL is the page the
// user follows, for limiting a sitemap to its section.
func parsePage(res fetch.Result, siteURL string) (page, error) {
	r, err := charset.NewReader(bytes.NewReader(res.Body), res.ContentType)
	if err != nil {
		return page{}, err
	}
	doc, err := html.Parse(r)
	if err != nil {
		return page{}, err
	}
	p := page{doc: doc, base: res.URL}
	if cascadia.Query(doc, cascadia.MustCompile("urlset")) != nil {
		p.scope = sectionOf(siteURL)
	}
	return p, nil
}

// sectionOf matches links on the host of siteURL under its first path
// segment: /blog/topic/go keeps /blog/….
// shortcut: guesses the section from the first segment; store a path prefix with the rule if sites need another.
func sectionOf(siteURL string) func(*url.URL) bool {
	site, err := url.Parse(siteURL)
	if err != nil {
		return func(*url.URL) bool { return false }
	}
	prefix := "/"
	if seg, _, _ := strings.Cut(strings.Trim(site.Path, "/"), "/"); seg != "" {
		prefix = "/" + seg + "/"
	}
	return func(u *url.URL) bool {
		return sameHost(u, site) && strings.HasPrefix(u.Path, prefix) && u.Path != prefix
	}
}

func sameHost(a, b *url.URL) bool {
	return strings.TrimPrefix(a.Host, "www.") == strings.TrimPrefix(b.Host, "www.")
}

// entries applies the rule: one entry per distinct link, newest first
// when posts have dates, at most maxSiteEntries.
func (p page) entries(r rule) []article.Entry {
	links := cascadia.QueryAll(p.doc, r.link)
	items := itemsOf(links)
	var out []article.Entry
	seen := map[string]int{}
	for i, n := range links {
		href := attr(n, "href")
		if href == "" {
			href = strings.TrimSpace(textOf(n))
		}
		u, err := p.base.Parse(href)
		if err != nil || href == "" || (u.Scheme != "http" && u.Scheme != "https") || (p.scope != nil && !p.scope(u)) {
			continue
		}
		u.Fragment = ""
		item := items[i]
		e := article.Entry{URL: u.String()}
		if r.title == nil {
			e.Title = collapse(textOf(n), maxTitleLen)
		} else if t := find(n, item, r.title); t != nil {
			e.Title = collapse(textOf(t), maxTitleLen)
		}
		if r.date != nil {
			if d := find(n, item, r.date); d != nil {
				e.Published = parseDate(firstNonEmpty(attr(d, "datetime"), attr(d, "content"), textOf(d)))
			}
		}
		// A card often links one post twice, by its picture and its title.
		if i, ok := seen[e.URL]; ok {
			out[i].Title = cmp.Or(out[i].Title, e.Title)
			if out[i].Published == nil {
				out[i].Published = e.Published
			}
			continue
		}
		seen[e.URL] = len(out)
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b article.Entry) int {
		switch {
		case a.Published == nil && b.Published == nil:
			return 0
		case a.Published == nil:
			return 1
		case b.Published == nil:
			return -1
		}
		return b.Published.Compare(*a.Published)
	})
	return out[:min(len(out), maxSiteEntries)]
}

// itemsOf returns, for each link, the outermost element around it that
// holds no other of the links: its post.
func itemsOf(links []*html.Node) []*html.Node {
	under := map[*html.Node]int{}
	for _, n := range links {
		for a := n.Parent; a != nil; a = a.Parent {
			under[a]++
		}
	}
	items := make([]*html.Node, len(links))
	for i, n := range links {
		items[i] = n
		for a := n.Parent; a != nil && under[a] == 1 && a.DataAtom != atom.Body; a = a.Parent {
			items[i] = a
		}
	}
	return items
}

// find returns the first match in the link, else in its item.
func find(link, item *html.Node, m cascadia.Selector) *html.Node {
	for _, n := range []*html.Node{link, item} {
		if m.Match(n) {
			return n
		}
		if found := cascadia.Query(n, m); found != nil {
			return found
		}
	}
	return nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// textOf is the text inside n.
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// Step is the detection step that found a rule.
type Step int

// Steps, in the order detection tries them.
const (
	StepNone Step = iota
	StepSitemap
	StepList
	// StepCustom is a rule the user wrote or edited.
	StepCustom
)

// Preview is what a site's rule finds, before the user follows it.
type Preview struct {
	// URL is the page the user follows, after redirects.
	URL string
	// Title is the page's title.
	Title string
	// Feed is a feed the page advertises, or URL when it is a feed; the
	// user may rather follow that.
	Feed string
	// Found says which step gave the rule.
	Found Step
	// List is where the rule reads posts: the page or a sitemap.
	List    string
	Rule    Rule
	Entries []article.Entry
}

// Preview finds a rule for the page at rawURL and the posts it reads. With
// r.Link set it applies r to the page at list instead, the user's rule.
// Bad input and pages that can't be fetched are a form.FieldErrors.
func (s *Service) Preview(ctx context.Context, rawURL, list string, r Rule) (Preview, error) {
	u, err := fetch.ParseURL(rawURL)
	if err != nil || len(u.String()) > maxURLLen {
		return Preview{}, form.FieldErrors{"url": "feed.error.url"}
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	if r.Link != "" {
		entries, err := s.readList(fctx, u.String(), list, r)
		if err != nil {
			return Preview{}, err
		}
		return Preview{URL: u.String(), Found: StepCustom, List: list, Rule: r, Entries: entries}, nil
	}
	res, err := s.fetcher.Get(fctx, u.String(), fetch.Feed)
	if err != nil {
		return Preview{}, form.FieldErrors{"url": "feed.error.unreachable"}
	}
	pv := Preview{URL: res.URL.String(), Title: title("", res.URL)}
	if isFeed(res.ContentType) {
		pv.Feed = pv.URL
		return pv, nil
	}
	pv.Feed = discover(res.Body, res.ContentType, res.URL)
	p, err := parsePage(res, pv.URL)
	if err != nil {
		return pv, nil //nolint:nilerr // an unreadable page just has no rule
	}
	if t := cascadia.Query(p.doc, cascadia.MustCompile("head > title")); t != nil {
		pv.Title = cmp.Or(collapse(textOf(t), maxTitleLen), pv.Title)
	}
	if list, r, entries := s.findSitemap(fctx, res.URL); r.Link != "" {
		pv.Found, pv.List, pv.Rule, pv.Entries = StepSitemap, list, r, entries
		return pv, nil
	}
	if r, entries := findList(p); r.Link != "" {
		pv.Found, pv.List, pv.Rule, pv.Entries = StepList, pv.URL, r, entries
	}
	return pv, nil
}

// readList applies r to the page at list, for the site at siteURL.
func (s *Service) readList(ctx context.Context, siteURL, list string, r Rule) ([]article.Entry, error) {
	c, err := r.compile()
	if err != nil {
		return nil, err
	}
	lu, err := fetch.ParseURL(list)
	if err != nil || len(lu.String()) > maxURLLen {
		return nil, form.FieldErrors{"list": "feed.error.url"}
	}
	res, err := s.fetcher.Get(ctx, lu.String(), fetch.Feed)
	if err != nil {
		return nil, form.FieldErrors{"list": "feed.error.unreachable"}
	}
	p, err := parsePage(res, siteURL)
	if err != nil {
		return nil, form.FieldErrors{"list": "site.error.nothing"}
	}
	return p.entries(c), nil
}

// sitemapRule reads a sitemap's dated pages.
var sitemapRule = Rule{Link: "url > loc", Date: "lastmod"}

// findSitemap looks for a sitemap at the site's root, following one
// level of sitemap index, that lists enough dated pages in the section
// of site. It returns a zero Rule when there is none.
// shortcut: only /sitemap.xml, not robots.txt Sitemap lines; read robots.txt when sites need it.
func (s *Service) findSitemap(ctx context.Context, site *url.URL) (string, Rule, []article.Entry) {
	root := &url.URL{Scheme: site.Scheme, Host: site.Host, Path: "/sitemap.xml"}
	c, _ := sitemapRule.compile()
	try := func(loc string) (*page, []article.Entry) {
		res, err := s.fetcher.Get(ctx, loc, fetch.Feed)
		if err != nil || !isFeed(res.ContentType) {
			return nil, nil
		}
		p, err := parsePage(res, site.String())
		if err != nil {
			return nil, nil
		}
		return &p, p.entries(c)
	}
	p, entries := try(root.String())
	if p == nil {
		return "", Rule{}, nil
	}
	if enough(entries) {
		return root.String(), sitemapRule, entries
	}
	// An index lists sitemaps; posts usually sit in one named for them.
	var children []string
	for _, n := range cascadia.QueryAll(p.doc, cascadia.MustCompile("sitemapindex > sitemap > loc")) {
		if u, err := p.base.Parse(strings.TrimSpace(textOf(n))); err == nil && sameHost(u, site) {
			children = append(children, u.String())
		}
	}
	slices.SortStableFunc(children, func(a, b string) int {
		return cmp.Compare(b2i(!strings.Contains(a, "post")), b2i(!strings.Contains(b, "post")))
	})
	for _, loc := range children[:min(len(children), 3)] {
		if _, entries := try(loc); enough(entries) {
			return loc, sitemapRule, entries
		}
	}
	return "", Rule{}, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// enough reports whether a sitemap lists enough pages, most of them dated
// so the newest can be told apart.
func enough(entries []article.Entry) bool {
	dated := 0
	for _, e := range entries {
		if e.Published != nil {
			dated++
		}
	}
	return len(entries) >= minListLinks && dated*2 >= len(entries)
}

// noise holds links that are not posts, whatever repeats there.
var noise = map[atom.Atom]bool{atom.Nav: true, atom.Header: true, atom.Footer: true, atom.Aside: true, atom.Form: true}

// findList looks for the repeating list of post links on a page: links
// to other pages of the site that share their place in the document,
// scored by how much text they carry, so menus and pagers lose to titles.
// It returns a zero Rule when there is none.
func findList(p page) (Rule, []article.Entry) {
	type group struct {
		path  []string
		texts map[string]int // url → longest link text
		heads map[string]int // heading tag → links holding one
		links int
	}
	groups := map[string]*group{}
	for _, a := range cascadia.QueryAll(p.doc, cascadia.MustCompile("a[href]")) {
		u, err := p.base.Parse(attr(a, "href"))
		if err != nil || !sameHost(u, p.base) || strings.Trim(u.Path, "/") == "" ||
			strings.TrimSuffix(u.Path, "/") == strings.TrimSuffix(p.base.Path, "/") {
			continue
		}
		u.Fragment = ""
		path, ok := pathOf(a)
		if !ok {
			continue
		}
		key := strings.Join(path, " > ")
		g := groups[key]
		if g == nil {
			g = &group{path: path, texts: map[string]int{}, heads: map[string]int{}}
			groups[key] = g
		}
		g.links++
		g.texts[u.String()] = max(g.texts[u.String()], len([]rune(collapse(textOf(a), 1000))))
		if h := cascadia.Query(a, cascadia.MustCompile("h1, h2, h3, h4, h5, h6")); h != nil {
			g.heads[h.Data]++
		}
	}
	var best *group
	score := func(g *group) int {
		n := 0
		for _, l := range g.texts {
			n += min(l, 80)
		}
		return n
	}
	for _, g := range groups {
		if len(g.texts) >= minListLinks && (best == nil || score(g) > score(best) ||
			(score(g) == score(best) && strings.Join(g.path, " ") < strings.Join(best.path, " "))) {
			best = g
		}
	}
	if best == nil {
		return Rule{}, nil
	}
	var r Rule
	// The shortest selector that still picks exactly the group's links.
	for k := 1; k <= len(best.path) && r.Link == ""; k++ {
		sel := strings.Join(best.path[len(best.path)-k:], " ")
		c, err := Rule{Link: sel}.compile()
		if err == nil && sameURLs(p.entries(c), best.texts) {
			r.Link = sel
		}
	}
	if r.Link == "" {
		r.Link = "body > " + strings.Join(best.path, " > ")
	}
	for tag, n := range best.heads {
		if n*2 >= best.links {
			r.Title = tag
		}
	}
	c, _ := r.compile()
	entries := p.entries(c)
	for _, date := range append([]string{"time"}, dateCandidates(p, c)...) {
		dated := Rule{Link: r.Link, Title: r.Title, Date: date}
		if c, err := dated.compile(); err == nil {
			if e := p.entries(c); enough(e) {
				return dated, e
			}
		}
	}
	return r, entries
}

// dateCandidates are selectors for elements whose text reads as a date,
// such as <span class="date">21 September 2026</span>, in the posts c
// finds; those in the most posts first, only those in at least half.
func dateCandidates(p page, c rule) []string {
	links := cascadia.QueryAll(p.doc, c.link)
	count := map[string]int{}
	for _, item := range itemsOf(links) {
		seen := map[string]bool{}
		walkElements(item, func(n *html.Node) {
			sel := segment(n)
			if seen[sel] || !isDate(n) {
				return
			}
			seen[sel] = true
			count[sel]++
		})
	}
	var out []string
	for sel, n := range count {
		if n*2 >= len(links) {
			out = append(out, sel)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(count[b], count[a]), cmp.Compare(a, b)) })
	return out
}

// isDate reports whether n holds only text, and that text is a date. A
// date has a digit and is longer than a year or a time of day.
func isDate(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.TextNode {
			return false
		}
	}
	t := collapse(textOf(n), 100)
	if l := len([]rune(t)); l < 6 || l > 40 || !strings.ContainsAny(t, "0123456789") {
		return false
	}
	// A time of day alone parses as year 0.
	d := parseDate(t)
	return d != nil && d.Year() >= 1990
}

// walkElements calls fn for n and every element in it.
func walkElements(n *html.Node, fn func(*html.Node)) {
	if n.Type == html.ElementNode {
		fn(n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkElements(c, fn)
	}
}

// pathOf is the selector path from below <body> to n, one tag (with its
// first class) per element; ok is false inside navigation and the like.
func pathOf(n *html.Node) (path []string, ok bool) {
	for ; n != nil && n.DataAtom != atom.Body; n = n.Parent {
		if n.Type != html.ElementNode {
			continue
		}
		if noise[n.DataAtom] {
			return nil, false
		}
		path = append(path, segment(n))
	}
	if n == nil {
		return nil, false
	}
	slices.Reverse(path)
	return path, true
}

// segment is n's tag with its first class: one step of a selector path.
func segment(n *html.Node) string {
	if cls, _, _ := strings.Cut(strings.TrimSpace(attr(n, "class")), " "); ident(cls) {
		return n.Data + "." + cls
	}
	return n.Data
}

// ident reports whether s can be used as a class in a selector unescaped.
func ident(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' || s[0] == '-' {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return r != '-' && r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
}

func sameURLs(entries []article.Entry, want map[string]int) bool {
	if len(entries) != len(want) {
		return false
	}
	for _, e := range entries {
		if _, ok := want[e.URL]; !ok {
			return false
		}
	}
	return true
}

// Site is a site to follow with a rule, as the user confirmed it.
type Site struct {
	// URL is the page the user follows; List where the rule reads posts.
	URL, List string
	// Title is the page's title; "" means its host.
	Title string
	Rule  Rule
	Settings
}

// AddSite follows a site with a rule, fetches its posts and returns its
// id. A site the user already follows by the same list is not added
// twice. Bad input, and a rule that finds nothing, are a form.FieldErrors.
func (s *Service) AddSite(ctx context.Context, sc store.Scoped, site Site) (uuid.UUID, error) {
	su, err := fetch.ParseURL(site.URL)
	if err != nil || len(su.String()) > maxURLLen {
		return uuid.Nil, form.FieldErrors{"url": "feed.error.url"}
	}
	names, ok := article.ParseTags(site.Tags)
	if !ok {
		return uuid.Nil, form.FieldErrors{"tags": "feed.error.tags"}
	}
	c, err := site.Rule.compile()
	if err != nil {
		return uuid.Nil, err
	}
	lu, err := fetch.ParseURL(site.List)
	if err != nil || len(lu.String()) > maxURLLen {
		return uuid.Nil, form.FieldErrors{"list": "feed.error.url"}
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	res, err := s.fetcher.Get(fctx, lu.String(), fetch.Feed)
	if err != nil {
		return uuid.Nil, form.FieldErrors{"list": "feed.error.unreachable"}
	}
	p, err := parsePage(res, su.String())
	if err != nil {
		return uuid.Nil, form.FieldErrors{"link_selector": "site.error.nothing"}
	}
	entries := p.entries(c)
	if len(entries) == 0 {
		return uuid.Nil, form.FieldErrors{"link_selector": "site.error.nothing"}
	}
	now := s.now()
	var added map[uuid.UUID]string
	var f Feed
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		if _, err := q.Exec(ctx, `INSERT INTO feeds (id, user_id, kind, url, url_key, title, site_url, save_all, default_tags,
				link_selector, title_selector, date_selector, etag, last_modified, fetch_error, error_count,
				last_fetched_at, next_fetch_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, ?, ?, ?, ?)
			ON CONFLICT (user_id, url_key) DO NOTHING`,
			store.NewID(), sc.UserID(), KindSite, res.URL.String(), article.Key(res.URL),
			title(collapse(site.Title, maxTitleLen), su), su.String(), site.SaveAll, strings.Join(names, ", "),
			strings.TrimSpace(site.Rule.Link), strings.TrimSpace(site.Rule.Title), strings.TrimSpace(site.Rule.Date),
			res.Validators.ETag, res.Validators.LastModified, store.T(now), store.T(now.Add(SiteInterval)),
			store.T(now), store.T(now)); err != nil {
			return err
		}
		if err := q.Get(ctx, &f, `SELECT `+columns+` FROM feeds WHERE user_id = ? AND url_key = ?`,
			sc.UserID(), article.Key(res.URL)); err != nil {
			return err
		}
		added, err = article.AddEntries(ctx, q, sc.UserID(), f.ID, entries, now)
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("feed: add site: %w", err)
	}
	return f.ID, s.saveAll(ctx, sc, f, added)
}

// UpdateRule changes where and how a followed site's posts are read, then
// reads them: new posts are added and posts stored without a date get the
// one the rule now finds. Bad input, and a rule that finds nothing, are a
// form.FieldErrors.
func (s *Service) UpdateRule(ctx context.Context, sc store.Scoped, id uuid.UUID, list string, r Rule) error {
	f, err := Get(ctx, sc, id)
	if err != nil {
		return err
	}
	if f.Kind != KindSite {
		return ErrNotFound
	}
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	entries, err := s.readList(fctx, f.SiteURL, list, r)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return form.FieldErrors{"link_selector": "site.error.nothing"}
	}
	lu, _ := fetch.ParseURL(list) // readList checked it
	now := s.now()
	var added map[uuid.UUID]string
	err = sc.Tx(ctx, func(ctx context.Context, q store.Querier) error {
		// The validators belong to the old list page.
		if _, err := q.Exec(ctx, `UPDATE feeds SET url = ?, url_key = ?, link_selector = ?, title_selector = ?, date_selector = ?,
				etag = '', last_modified = '', fetch_error = '', error_count = 0, updated_at = ?
			WHERE user_id = ? AND id = ?`,
			lu.String(), article.Key(lu), strings.TrimSpace(r.Link), strings.TrimSpace(r.Title), strings.TrimSpace(r.Date),
			store.T(now), sc.UserID(), id); err != nil {
			return err
		}
		added, err = article.AddEntries(ctx, q, sc.UserID(), id, entries, now)
		return err
	})
	if store.IsUniqueViolation(err) {
		return form.FieldErrors{"list": "site.error.taken"}
	}
	if err != nil {
		return fmt.Errorf("feed: update rule: %w", err)
	}
	return s.saveAll(ctx, sc, f, added)
}
