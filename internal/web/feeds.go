package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/ui"
)

// maxUpload bounds an uploaded import file.
const maxUpload = 10 << 20

func (s *Server) feedRoutes(r *router) {
	r.read("/feeds", s.user(s.feedsPage))
	r.read("/feeds/new", s.user(s.addFeedPage))
	r.write(http.MethodPost, "/feeds", s.user(s.addFeed))
	r.write(http.MethodPost, "/feeds/archive", s.user(s.archiveEntries))
	r.read("/feeds/export.opml", s.user(s.exportOPML))
	r.write(http.MethodPost, "/feeds/import", s.user(s.importOPML))
	r.read("/feeds/{id}", s.user(s.feedPage))
	r.write(http.MethodPost, "/feeds/{id}", s.user(s.updateFeed))
	r.write(http.MethodPost, "/feeds/{id}/archive", s.user(s.archiveEntries))
	r.write(http.MethodPost, "/feeds/{id}/delete", s.user(s.deleteFeed))
	r.write(http.MethodPost, "/import/instapaper", s.user(s.importInstapaper))
	s.siteRoutes(r)
}

func (s *Server) feedsPage(w http.ResponseWriter, r *http.Request) {
	f := ui.Form{}
	if n, err := strconv.Atoi(r.URL.Query().Get("imported")); err == nil {
		f.Notice = i18n.T(r.Context(), "feeds.imported", n)
	}
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderFeeds(w, r, http.StatusOK, sc, uuid.Nil, f)
}

func (s *Server) feedPage(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	s.renderFeeds(w, r, http.StatusOK, sc, id, ui.Form{})
}

// renderFeeds shows the entries of the feed with id, or of every feed for
// uuid.Nil, beside the feed list.
func (s *Server) renderFeeds(w http.ResponseWriter, r *http.Request, status int, sc store.Scoped, id uuid.UUID, form ui.Form) {
	ctx := r.Context()
	feeds, err := feed.List(ctx, sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := ui.FeedsView{Form: form, All: r.URL.Query().Get("all") == "1", Before: s.now().Format(time.RFC3339Nano)}
	title := i18n.T(ctx, "feeds.title")
	for _, f := range feeds {
		v.Feeds = append(v.Feeds, s.feedRow(ctx, f, id))
		v.Open += f.Open
		if f.ID != id {
			continue
		}
		title = f.Title
		v.Feed = &ui.FeedDetail{
			ID:      f.ID.String(),
			Title:   f.Title,
			URL:     f.URL,
			SiteURL: f.SiteURL,
			Status:  s.feedStatus(ctx, f),
			Problem: f.FetchError != "",
			SaveAll: f.SaveAll,
			Site:    f.Kind == feed.KindSite,
			Open:    f.Open,
		}
		if f.Kind == feed.KindSite {
			v.Feed.RuleURL = ruleURL(f)
		}
		if v.Form.Values == nil {
			v.Form.Values = map[string]string{"tags": f.DefaultTags}
		}
	}
	if id != uuid.Nil && v.Feed == nil {
		s.notFound(w, r)
		return
	}
	after := r.URL.Query().Get("after")
	entries, next, err := article.FeedEntries(ctx, sc, id, v.All, after)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if next != "" {
		v.Next = v.PageURL(v.All, next)
	}
	page := v.PageURL(v.All, after)
	for i, a := range entries {
		e := ui.EntryRow{ID: a.ID.String(), Path: article.Path(a.ID, a.Title), Title: a.Title, URL: a.URL, Excerpt: a.Excerpt, Saved: a.SavedAt != nil, Archived: a.ArchivedAt != nil}
		if id == uuid.Nil {
			e.Feed = a.FeedTitle
		}
		when := a.CreatedAt.Time
		if a.PublishedAt != nil {
			when = a.PublishedAt.Time
		}
		e.When = s.dateLabel(ctx, when)
		// Acting on an open entry takes it off the list, so come back to
		// the one after it; in the full list it stays.
		e.Back = page + "#entry-" + e.ID
		if a.Open() && !v.All {
			e.Back = page
			if i+1 < len(entries) {
				e.Back += "#entry-" + entries[i+1].ID.String()
			}
		}
		v.Entries = append(v.Entries, e)
	}
	p := s.page(r, title, ui.NavFeeds)
	p.Wide = true
	if v.Left() > 0 {
		p.Count = i18n.T(ctx, "feeds.left", v.Left())
	}
	s.render(w, r, status, ui.Feeds(p, v))
}

// feedRow is f in the feed list, marked active when it is the one with id.
func (s *Server) feedRow(ctx context.Context, f feed.Feed, active uuid.UUID) ui.FeedRow {
	row := ui.FeedRow{ID: f.ID.String(), Title: f.Title, Open: f.Open, Active: f.ID == active}
	switch {
	case f.FetchError != "" && f.Kind == feed.KindSite:
		row.Note, row.Problem = i18n.T(ctx, "feeds.note.siteFailing"), true
	case f.FetchError != "":
		row.Note, row.Problem = i18n.T(ctx, "feeds.note.failing"), true
	case f.LastFetched == nil:
		row.Note = i18n.T(ctx, "feeds.note.waiting")
	case f.SaveAll:
		row.Note = i18n.T(ctx, "feeds.note.saveAll")
	}
	return row
}

func (s *Server) addFeedPage(w http.ResponseWriter, r *http.Request) {
	s.renderAddFeed(w, r, http.StatusOK, ui.Form{})
}

func (s *Server) renderAddFeed(w http.ResponseWriter, r *http.Request, status int, f ui.Form) {
	p := s.page(r, i18n.T(r.Context(), "feeds.add.title"), ui.NavFeeds)
	p.Back, p.BackLabel = "/feeds", i18n.T(r.Context(), "feeds.all")
	s.render(w, r, status, ui.AddFeed(p, ui.AddFeedView{Form: f}))
}

func (s *Server) addFeed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := formOf(r, "url")
	id, err := s.feeds.Add(ctx, sc, f.Value("url"))
	if errors.Is(err, feed.ErrNoFeed) {
		seeOther(w, r, sitePath(f.Value("url")))
		return
	}
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderAddFeed(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds/"+id.String())
}

// archiveEntries archives the open entries of one feed, or of every feed,
// that the page showed (before: when it was made), then the browser goes
// back to next.
func (s *Server) archiveEntries(w http.ResponseWriter, r *http.Request) {
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	id := uuid.Nil
	if raw := r.PathValue("id"); raw != "" {
		if id, err = uuid.Parse(raw); err != nil {
			s.notFound(w, r)
			return
		}
	}
	before, err := time.Parse(time.RFC3339Nano, r.PostFormValue("before"))
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if _, err := article.ArchiveEntries(r.Context(), sc, id, before, s.now()); err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, auth.SafeNext(r.PostFormValue("next")))
}

// feedStatus says how checking a feed goes.
func (s *Server) feedStatus(ctx context.Context, f feed.Feed) string {
	if f.LastFetched == nil {
		return i18n.T(ctx, "feeds.status.waiting")
	}
	checked := s.dateLabel(ctx, f.LastFetched.Time)
	site := f.Kind == feed.KindSite
	switch {
	case f.FetchError == "" && site:
		return i18n.T(ctx, "feeds.status.siteOK", checked)
	case f.FetchError == article.ErrNoArticle && site:
		return i18n.T(ctx, "feeds.status.noPosts", checked)
	}
	switch f.FetchError {
	case "":
		return i18n.T(ctx, "feeds.status.ok", checked)
	case article.ErrBlocked:
		return i18n.T(ctx, "feeds.status.blocked", checked)
	case article.ErrHTTPStatus:
		return i18n.T(ctx, "feeds.status.status", checked)
	case article.ErrNoArticle, article.ErrNotPage:
		return i18n.T(ctx, "feeds.status.notFeed", checked)
	case article.ErrTooLarge:
		return i18n.T(ctx, "feeds.status.size", checked)
	}
	return i18n.T(ctx, "feeds.status.unreachable", checked)
}

func (s *Server) updateFeed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	f := formOf(r, "tags")
	err := feed.Update(ctx, sc, id, feed.Settings{SaveAll: r.PostFormValue("save_all") == "1", Tags: f.Value("tags")}, s.now())
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderFeeds(w, r, http.StatusUnprocessableEntity, sc, id, f)
		return
	}
	if errors.Is(err, feed.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds/"+id.String())
}

func (s *Server) deleteFeed(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	err := feed.Delete(r.Context(), sc, id)
	if errors.Is(err, feed.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds")
}

func (s *Server) exportOPML(w http.ResponseWriter, r *http.Request) {
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-opml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="lectern-feeds.opml"`)
	if err := feed.WriteOPML(r.Context(), sc, w); err != nil {
		s.serverError(w, r, err)
	}
}

func (s *Server) importOPML(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	n, err := withUpload(w, r, "opml-file", "import.error.opml", func(f io.Reader) (int, error) {
		subs, err := feed.ParseOPML(f)
		if err != nil {
			return 0, err
		}
		return feed.Import(ctx, sc, subs, s.now())
	})
	if f, ok := withErrors(ctx, ui.Form{}, err); ok {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, f, "")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds?imported="+strconv.Itoa(n))
}

func (s *Server) importInstapaper(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	n, err := withUpload(w, r, "instapaper-file", "import.error.instapaper", func(f io.Reader) (int, error) {
		links, err := article.ParseInstapaper(f)
		if err != nil {
			return 0, err
		}
		return article.Import(ctx, sc, links, s.now())
	})
	if f, ok := withErrors(ctx, ui.Form{}, err); ok {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, f, "")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/library?imported="+strconv.Itoa(n))
}

// withUpload hands the file uploaded as field "file" to use. A missing or
// oversized file is a form.FieldErrors with message key bad. Errors for
// field "file" are returned for id instead, the upload form's id
// (ui.uploadForm), as one page holds several upload forms.
func withUpload(w http.ResponseWriter, r *http.Request, id string, bad i18n.Key, use func(io.Reader) (int, error)) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	f, _, err := r.FormFile("file")
	if err != nil {
		return 0, form.FieldErrors{id: bad}
	}
	defer func() { _ = f.Close() }()
	n, err := use(f)
	var fe form.FieldErrors
	if errors.As(err, &fe) {
		if msg, ok := fe["file"]; ok {
			return n, form.FieldErrors{id: msg}
		}
	}
	return n, err
}
