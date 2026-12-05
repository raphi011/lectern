package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/article"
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
	r.write(http.MethodPost, "/feeds", s.user(s.addFeed))
	r.read("/feeds/export.opml", s.user(s.exportOPML))
	r.write(http.MethodPost, "/feeds/import", s.user(s.importOPML))
	r.read("/feeds/{id}", s.user(s.feedPage))
	r.write(http.MethodPost, "/feeds/{id}", s.user(s.updateFeed))
	r.write(http.MethodPost, "/feeds/{id}/delete", s.user(s.deleteFeed))
	r.write(http.MethodPost, "/import/instapaper", s.user(s.importInstapaper))
	s.siteRoutes(r)
}

func (s *Server) feedsPage(w http.ResponseWriter, r *http.Request) {
	f := ui.Form{}
	if n, err := strconv.Atoi(r.URL.Query().Get("imported")); err == nil {
		f.Notice = i18n.T(r.Context(), "feeds.imported", n)
	}
	s.renderFeeds(w, r, http.StatusOK, f)
}

func (s *Server) renderFeeds(w http.ResponseWriter, r *http.Request, status int, f ui.Form) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows, err := s.feedRows(ctx, sc, uuid.Nil)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, i18n.T(ctx, "feeds.title"), ui.NavFeeds)
	s.render(w, r, status, ui.Feeds(p, ui.FeedsView{Form: f, Feeds: rows}))
}

// feedRows lists the user's feeds, marking the one with id active.
func (s *Server) feedRows(ctx context.Context, sc store.Scoped, active uuid.UUID) ([]ui.FeedRow, error) {
	feeds, err := feed.List(ctx, sc)
	if err != nil {
		return nil, err
	}
	rows := make([]ui.FeedRow, 0, len(feeds))
	for _, f := range feeds {
		row := ui.FeedRow{ID: f.ID.String(), Title: f.Title, Unsaved: f.Unsaved, Active: f.ID == active}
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
		rows = append(rows, row)
	}
	return rows, nil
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
		s.renderFeeds(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds/"+id.String())
}

func (s *Server) feedPage(w http.ResponseWriter, r *http.Request) {
	s.renderFeed(w, r, http.StatusOK, ui.Form{})
}

func (s *Server) renderFeed(w http.ResponseWriter, r *http.Request, status int, form ui.Form) {
	ctx := r.Context()
	sc, id, ok := s.articleRequest(w, r)
	if !ok {
		return
	}
	f, err := feed.Get(ctx, sc, id)
	if errors.Is(err, feed.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows, err := s.feedRows(ctx, sc, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	entries, err := article.FeedEntries(ctx, sc, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if form.Values == nil {
		form.Values = map[string]string{"tags": f.DefaultTags}
	}
	v := ui.FeedView{
		Feeds:   rows,
		Form:    form,
		ID:      f.ID.String(),
		Title:   f.Title,
		URL:     f.URL,
		SiteURL: f.SiteURL,
		Status:  s.feedStatus(ctx, f),
		Problem: f.FetchError != "",
		SaveAll: f.SaveAll,
		Site:    f.Kind == feed.KindSite,
	}
	for _, a := range entries {
		e := ui.EntryRow{ID: a.ID.String(), Title: a.Title, URL: a.URL, Saved: a.SavedAt != nil}
		when := a.CreatedAt.Time
		if a.PublishedAt != nil {
			when = a.PublishedAt.Time
		}
		e.When = s.dateLabel(ctx, when)
		v.Entries = append(v.Entries, e)
	}
	p := s.page(r, f.Title, ui.NavFeeds)
	p.Wide = true
	s.render(w, r, status, ui.Feed(p, v))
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
	sc, id, ok := s.articleRequest(w, r)
	if !ok {
		return
	}
	f := formOf(r, "tags")
	err := feed.Update(ctx, sc, id, feed.Settings{SaveAll: r.PostFormValue("save_all") == "1", Tags: f.Value("tags")}, s.now())
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderFeed(w, r, http.StatusUnprocessableEntity, f)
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
	sc, id, ok := s.articleRequest(w, r)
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
	n, err := withUpload(w, r, "import.error.opml", func(f io.Reader) (int, error) {
		subs, err := feed.ParseOPML(f)
		if err != nil {
			return 0, err
		}
		return feed.Import(ctx, sc, subs, s.now())
	})
	if f, ok := withErrors(ctx, ui.Form{}, err); ok {
		s.renderFeeds(w, r, http.StatusUnprocessableEntity, f)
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
	n, err := withUpload(w, r, "import.error.instapaper", func(f io.Reader) (int, error) {
		links, err := article.ParseInstapaper(f)
		if err != nil {
			return 0, err
		}
		return article.Import(ctx, sc, links, s.now())
	})
	if f, ok := withErrors(ctx, ui.Form{}, err); ok {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/library?imported="+strconv.Itoa(n))
}

// withUpload hands the file uploaded as field "file" to use. A missing or
// oversized file is a form.FieldErrors with message key bad.
func withUpload(w http.ResponseWriter, r *http.Request, bad i18n.Key, use func(io.Reader) (int, error)) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	f, _, err := r.FormFile("file")
	if err != nil {
		return 0, form.FieldErrors{"file": bad}
	}
	defer func() { _ = f.Close() }()
	return use(f)
}
