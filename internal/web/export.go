package web

import (
	"encoding/xml"
	"errors"
	"iter"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/epub"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/ui"
)

// opdsPath is the root of the OPDS catalog, which e-reader apps reach with
// an API token as the password of HTTP Basic auth.
const opdsPath = "/opds"

// epubWriteTimeout bounds sending one book, in place of the server's
// write timeout.
const epubWriteTimeout = 30 * time.Minute

// opdsPageSize is how many books an acquisition feed lists. E-ink readers hold
// a whole feed in memory next to the TLS session: at 50 entries an ESP32
// reader (about 100 KB of heap) ran out mid-transfer and reported a parse error.
const opdsPageSize = 20

// OPDS 1.2 feed types.
const (
	navigationType  = "application/atom+xml;profile=opds-catalog;kind=navigation"
	acquisitionType = "application/atom+xml;profile=opds-catalog;kind=acquisition"
)

func (s *Server) exportRoutes(r *router) {
	r.read("/articles/{id}/epub", s.user(s.articleEPUB))
	r.read("/library/unread.epub", s.user(s.unreadEPUB))
	r.write(http.MethodPost, "/account/tokens", s.user(s.createToken))
	r.write(http.MethodPost, "/account/tokens/{id}/revoke", s.user(s.revokeToken))

	r.read(opdsPath, s.opdsUser(s.opdsRoot))
	r.read(opdsPath+"/unread", s.opdsUser(s.opdsUnread))
	r.read(opdsPath+"/starred", s.opdsUser(s.opdsStarred))
	r.read(opdsPath+"/tags", s.opdsUser(s.opdsTags))
	r.read(opdsPath+"/tags/{tag}", s.opdsUser(s.opdsTag))
	r.read(opdsPath+"/articles/{id}/epub", s.opdsUser(s.articleEPUB))
}

// isOPDS reports whether a path is in the OPDS catalog.
func isOPDS(path string) bool { return path == opdsPath || strings.HasPrefix(path, opdsPath+"/") }

// loadToken signs in OPDS requests that carry an API token as the HTTP
// Basic password, and REST API requests that carry one as a Bearer
// credential, unless a session already did. The Basic username is not
// checked: the token alone names the user. Other paths ignore tokens.
func (s *Server) loadToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, signedIn := auth.FromContext(r.Context()); signedIn {
			next.ServeHTTP(w, r)
			return
		}
		var token string
		var ok bool
		switch {
		case isOPDS(r.URL.Path):
			_, token, ok = r.BasicAuth()
		case isAPI(r.URL.Path):
			token, ok = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		id, err := s.auth.AuthenticateToken(r.Context(), token)
		switch {
		case errors.Is(err, auth.ErrNoToken):
			next.ServeHTTP(w, r)
		case err != nil:
			s.serverError(w, r, err)
		default:
			next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), id)))
		}
	})
}

// opdsUser wraps OPDS handlers: without a user, it asks for HTTP Basic
// credentials instead of sending the client to the sign-in page.
func (s *Server) opdsUser(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.FromContext(r.Context()); !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Lectern", charset="UTF-8"`)
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			return
		}
		h(w, r)
	})
}

// articleEPUB sends one article as an EPUB book.
func (s *Server) articleEPUB(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	a, err := article.Get(r.Context(), sc, id)
	if errors.Is(err, article.ErrNotFound) || err == nil && a.FetchStatus != article.Done {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	one := func(yield func(article.Article, error) bool) { yield(a, nil) }
	s.sendEPUB(w, r, sc, epub.Book{ID: "urn:uuid:" + a.ID.String(), Title: a.Title, Modified: a.UpdatedAt.Time}, one)
}

// unreadEPUB sends every unread article as one book.
func (s *Server) unreadEPUB(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.now()
	title := i18n.T(ctx, "epub.unread", now.In(time.Local).Format(i18n.T(ctx, "date.layout")))
	// Each digest is a new book, so readers keep yesterday's beside it.
	s.sendEPUB(w, r, sc, epub.Book{ID: "urn:uuid:" + store.NewID().String(), Title: title, Modified: now},
		article.UnreadText(ctx, sc))
}

// sendEPUB streams a book. Once it has started, a failure can only cut the
// download short, so it is logged.
func (s *Server) sendEPUB(w http.ResponseWriter, r *http.Request, sc store.Scoped, b epub.Book, articles iter.Seq2[article.Article, error]) {
	// A digest with many images outlasts the server's write timeout, which
	// would cut it short; ErrNotSupported only means there is none to lift.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(epubWriteTimeout))
	b.Language = i18n.Locale(r.Context()).String()
	h := w.Header()
	h.Set("Content-Type", epub.MediaType)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName(b.Title) + ".epub"}))
	if err := s.articles.WriteEPUB(r.Context(), sc, w, b, articles); err != nil && r.Context().Err() == nil {
		s.log.ErrorContext(r.Context(), "epub", slog.String("route", r.Pattern), slog.Any("err", err))
	}
}

// fileName makes a title safe as a download name: no path separators or
// control characters, at most 80 characters.
func fileName(title string) string {
	r := []rune(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(title)))
	if name := strings.TrimSpace(string(r[:min(len(r), 80)])); name != "" {
		return name
	}
	return "article"
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := formOf(r, "name")
	token, err := auth.CreateToken(ctx, sc, f.Value("name"), s.now())
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, f, "")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Shown once, so it is rendered here rather than after a redirect.
	s.renderAccount(w, r, http.StatusOK, ui.Form{}, token)
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	err := auth.RevokeToken(r.Context(), sc, id)
	if errors.Is(err, auth.ErrNoToken) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/account")
}

// renderAccount shows the account page; newToken is a token just made, to
// show once, or "".
func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, status int, f ui.Form, newToken string) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tokens, err := auth.Tokens(ctx, sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := ui.AccountView{Form: f, NewToken: newToken}
	if u := s.requestBaseURL(r); u != nil {
		v.OPDSURL = u.JoinPath(opdsPath).String()
		v.APIURL = u.JoinPath(apiPrefix, "articles").String()
		v.MCPURL = u.JoinPath(mcpPath).String()
		v.Bookmarklet = bookmarklet(u.Scheme + "://" + u.Host)
	}
	for _, t := range tokens {
		used := i18n.T(ctx, "tokens.unused")
		if t.LastUsedAt != nil {
			used = i18n.T(ctx, "tokens.used", s.dateLabel(ctx, t.LastUsedAt.Time))
		}
		v.Tokens = append(v.Tokens, ui.TokenRow{ID: t.ID.String(), Name: t.Name, Used: used})
	}
	p := s.page(r, i18n.T(ctx, "account.title"), ui.NavAccount)
	s.render(w, r, status, ui.Account(p, v))
}

// atomFeed is an OPDS catalog feed.
type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
	Type string `xml:"type,attr"`
}

type atomEntry struct {
	ID      string       `xml:"id"`
	Title   string       `xml:"title"`
	Updated string       `xml:"updated"`
	Author  *atomAuthor  `xml:"author,omitempty"`
	Content *atomContent `xml:"content,omitempty"`
	Links   []atomLink   `xml:"link"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomContent struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

// feed starts a catalog feed at path, with self and start links.
func (s *Server) feed(path, kind, title string) atomFeed {
	return atomFeed{
		ID:      "urn:lectern" + strings.ReplaceAll(path, "/", ":"),
		Title:   title,
		Updated: s.now().UTC().Format(time.RFC3339),
		Links: []atomLink{
			{Rel: "self", Href: path, Type: kind},
			{Rel: "start", Href: opdsPath, Type: navigationType},
		},
	}
}

// navEntry is an entry of a navigation feed leading to another feed.
func (s *Server) navEntry(path, kind, title, content string) atomEntry {
	return atomEntry{
		ID: "urn:lectern" + strings.ReplaceAll(path, "/", ":"), Title: title, Updated: s.now().UTC().Format(time.RFC3339),
		Content: &atomContent{Type: "text", Text: content},
		Links:   []atomLink{{Rel: "subsection", Href: path, Type: kind}},
	}
}

func (s *Server) writeFeed(w http.ResponseWriter, r *http.Request, kind string, f atomFeed) {
	out, err := xml.MarshalIndent(f, "", " ")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out = append([]byte(xml.Header), out...)
	w.Header().Set("Content-Type", kind+";charset=utf-8")
	// The feed is built in full, so it is sent with its length rather than
	// chunked, which Go does for bodies past its write buffer.
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	_, _ = w.Write(out)
}

func (s *Server) opdsRoot(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := s.feed(opdsPath, navigationType, "Lectern")
	f.Entries = []atomEntry{
		s.navEntry(opdsPath+"/unread", acquisitionType, i18n.T(ctx, "library.view.unread"), i18n.T(ctx, "opds.unread")),
		s.navEntry(opdsPath+"/starred", acquisitionType, i18n.T(ctx, "library.view.starred"), i18n.T(ctx, "opds.starred")),
		s.navEntry(opdsPath+"/tags", navigationType, i18n.T(ctx, "opds.tags"), i18n.T(ctx, "opds.tagsLead")),
	}
	s.writeFeed(w, r, navigationType, f)
}

func (s *Server) opdsTags(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tags, err := article.AllTags(ctx, sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := s.feed(opdsPath+"/tags", navigationType, i18n.T(ctx, "opds.tags"))
	for _, t := range tags {
		f.Entries = append(f.Entries, s.navEntry(opdsPath+"/tags/"+url.PathEscape(t), acquisitionType, t, i18n.T(ctx, "library.tagged", t)))
	}
	s.writeFeed(w, r, navigationType, f)
}

func (s *Server) opdsUnread(w http.ResponseWriter, r *http.Request) {
	s.opdsList(w, r, opdsPath+"/unread", i18n.T(r.Context(), "library.view.unread"), article.Unread, "")
}

func (s *Server) opdsStarred(w http.ResponseWriter, r *http.Request) {
	s.opdsList(w, r, opdsPath+"/starred", i18n.T(r.Context(), "library.view.starred"), article.Starred, "")
}

// opdsTag lists the unread articles with a tag.
func (s *Server) opdsTag(w http.ResponseWriter, r *http.Request) {
	tag := r.PathValue("tag")
	s.opdsList(w, r, opdsPath+"/tags/"+url.PathEscape(tag), tag, article.Unread, tag)
}

// opdsList writes an acquisition feed of a library view, a page at a time.
// Articles without text are left out, as they have no book.
func (s *Server) opdsList(w http.ResponseWriter, r *http.Request, path, title string, view article.View, tag string) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	articles, next, err := article.ListN(ctx, sc, view, tag, r.URL.Query().Get("after"), opdsPageSize)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := s.feed(path, acquisitionType, title)
	f.Links = append(f.Links, atomLink{Rel: "up", Href: opdsPath, Type: navigationType})
	if next != "" {
		f.Links = append(f.Links, atomLink{Rel: "next", Href: path + "?" + url.Values{"after": {next}}.Encode(), Type: acquisitionType})
	}
	for _, a := range articles {
		if a.FetchStatus != article.Done {
			continue
		}
		e := atomEntry{
			ID:      "urn:uuid:" + a.ID.String(),
			Title:   a.Title,
			Updated: a.UpdatedAt.Time.UTC().Format(time.RFC3339),
			Content: &atomContent{Type: "text", Text: strings.Join(nonEmpty(a.Site, i18n.T(ctx, "article.minutes", a.Minutes()), a.Excerpt), " · ")},
			Links: []atomLink{{
				Rel: "http://opds-spec.org/acquisition", Href: opdsPath + "/articles/" + a.ID.String() + "/epub", Type: epub.MediaType,
			}},
		}
		if a.Author != "" {
			e.Author = &atomAuthor{Name: a.Author}
		}
		f.Entries = append(f.Entries, e)
	}
	s.writeFeed(w, r, acquisitionType, f)
}

func nonEmpty(parts ...string) []string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return kept
}
