package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/ui"
)

func (s *Server) articleRoutes(r *router) {
	r.read("/library", s.user(s.libraryPage))
	r.read("/search", s.user(s.searchPage))
	r.write(http.MethodPost, "/articles", s.user(s.saveArticle))
	r.read("/articles/{id}", s.user(s.readerPage))
	r.write(http.MethodPost, "/articles/{id}/archive", s.user(s.archiveArticle))
	r.write(http.MethodPost, "/articles/{id}/star", s.user(s.starArticle))
	r.write(http.MethodPost, "/articles/{id}/position", s.user(s.setReadingPosition))
	r.write(http.MethodPost, "/articles/{id}/refetch", s.user(s.refetchArticle))
	r.write(http.MethodPost, "/articles/{id}/save", s.user(s.saveEntry))
	r.write(http.MethodPost, "/articles/{id}/delete", s.user(s.deleteArticle))
	r.read(article.ImagePath+"{name}", s.user(s.articleImage))
}

func (s *Server) libraryPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := ui.Form{}
	if n, err := strconv.Atoi(q.Get("imported")); err == nil {
		f.Notice = i18n.T(r.Context(), "library.imported", n)
	}
	s.renderLibrary(w, r, http.StatusOK, article.ParseView(q.Get("view")), q.Get("tag"), q.Get("after"), f)
}

func (s *Server) renderLibrary(w http.ResponseWriter, r *http.Request, status int, view article.View, tag, after string, f ui.Form) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	articles, next, err := article.List(ctx, sc, view, tag, after)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := ui.LibraryView{Form: f, View: string(view), Tag: tag, Articles: s.articleRows(ctx, articles)}
	if next != "" {
		q := url.Values{"after": {next}}
		if view != article.Unread {
			q.Set("view", string(view))
		}
		if tag != "" {
			q.Set("tag", tag)
		}
		v.Next = "/library?" + q.Encode()
	}
	unread, err := article.CountUnread(ctx, sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, i18n.T(ctx, "library.title"), ui.NavLibrary)
	if unread > 0 {
		p.Count = i18n.T(ctx, "library.unread", unread)
	}
	s.render(w, r, status, ui.Library(p, v))
}

func (s *Server) articleRows(ctx context.Context, articles []article.Article) []ui.ArticleRow {
	rows := make([]ui.ArticleRow, 0, len(articles))
	for _, a := range articles {
		rows = append(rows, ui.ArticleRow{
			ID:       a.ID.String(),
			Path:     article.Path(a.ID, a.Title),
			Title:    a.Title,
			Site:     a.Site,
			Minutes:  a.Minutes(),
			Saved:    s.dateLabel(ctx, savedAt(a)),
			Starred:  a.StarredAt != nil,
			Archived: a.ArchivedAt != nil,
			Failed:   a.FetchStatus == article.Failed,
			Pending:  a.FetchStatus == article.Pending,
		})
	}
	return rows
}

// recentArticles is how many opened articles the search page lists before a
// search.
const recentArticles = 10

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	v := ui.SearchView{Query: strings.TrimSpace(q.Get("q"))}
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if v.Query == "" {
		recent, err := article.Recent(ctx, sc, recentArticles)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		v.Recent = s.articleRows(ctx, recent)
	} else {
		articles, next, err := article.Search(ctx, sc, v.Query, q.Get("after"))
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		v.Articles = s.articleRows(ctx, articles)
		if next != "" {
			v.Next = "/search?" + url.Values{"q": {v.Query}, "after": {next}}.Encode()
		}
	}
	p := s.page(r, i18n.T(ctx, "search.title"), ui.NavSearch)
	s.render(w, r, http.StatusOK, ui.Search(p, v))
}

func (s *Server) saveArticle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := formOf(r, "url")
	id, err := s.articles.Save(ctx, sc, f.Value("url"))
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderLibrary(w, r, http.StatusUnprocessableEntity, article.Unread, "", "", f)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+id.String())
}

// readerPage shows an article at its readable address (article.Path), and
// sends any other address that names it there: a full id, or a slug from
// before its title changed.
func (s *Server) readerPage(w http.ResponseWriter, r *http.Request) {
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	id, title, err := article.Find(r.Context(), sc, r.PathValue("id"))
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if path := article.Path(id, title); r.URL.Path != path {
		seeOther(w, r, path)
		return
	}
	if err := article.SetOpened(r.Context(), sc, id, s.now()); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderReader(w, r, http.StatusOK, sc, id, ui.Form{})
}

// renderReader shows an article; f is the add-tags form.
func (s *Server) renderReader(w http.ResponseWriter, r *http.Request, status int, sc store.Scoped, id uuid.UUID, f ui.Form) {
	ctx := r.Context()
	a, err := article.Get(ctx, sc, id)
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tags, err := article.Tags(ctx, sc, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := ui.ReaderView{
		Form:     f,
		Tags:     tags,
		ID:       a.ID.String(),
		Path:     article.Path(a.ID, a.Title),
		URL:      a.URL,
		Title:    a.Title,
		Site:     a.Site,
		Author:   a.Author,
		Minutes:  a.Minutes(),
		Saved:    s.dateLabel(ctx, savedAt(a)),
		Markdown: a.Markdown,
		Starred:  a.StarredAt != nil,
		Archived: a.ArchivedAt != nil,
		Problem:  fetchProblem(ctx, a),
		Position: a.ReadingPosition,
	}
	if a.PublishedAt != nil {
		v.Published = s.dateLabel(ctx, a.PublishedAt.Time)
	}
	s.render(w, r, status, ui.Reader(ui.Page{Title: a.Title, Theme: s.page(r, "", ui.NavNone).Theme}, v))
}

// fetchProblem explains why an article has no text, or returns "".
func fetchProblem(ctx context.Context, a article.Article) string {
	switch a.FetchStatus {
	case article.Pending:
		return i18n.T(ctx, "article.problem.pending")
	case article.Done:
		return ""
	}
	switch a.FetchError {
	case article.ErrBlocked:
		return i18n.T(ctx, "article.problem.blocked")
	case article.ErrHTTPStatus:
		return i18n.T(ctx, "article.problem.status")
	case article.ErrNotPage:
		return i18n.T(ctx, "article.problem.type")
	case article.ErrTooLarge:
		return i18n.T(ctx, "article.problem.size")
	case article.ErrNoArticle:
		return i18n.T(ctx, "article.problem.content")
	}
	return i18n.T(ctx, "article.problem.unreachable")
}

func (s *Server) archiveArticle(w http.ResponseWriter, r *http.Request) {
	s.setFlag(w, r, article.SetArchived)
}

func (s *Server) starArticle(w http.ResponseWriter, r *http.Request) {
	s.setFlag(w, r, article.SetStarred)
}

// setFlag handles the archive and star forms: on=1 sets the flag, anything
// else clears it, then the browser goes back to next.
func (s *Server) setFlag(w http.ResponseWriter, r *http.Request,
	set func(context.Context, store.Scoped, uuid.UUID, bool, time.Time) error,
) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	err := set(r.Context(), sc, id, r.PostFormValue("on") == "1", s.now())
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, auth.SafeNext(r.PostFormValue("next")))
}

// setReadingPosition records how far the reader has scrolled. The reader's
// script sends it as it scrolls; there is no page to go back to.
func (s *Server) setReadingPosition(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	position, err := strconv.Atoi(r.PostFormValue("position"))
	if err == nil {
		err = article.SetReadingPosition(r.Context(), sc, id, position)
	}
	switch {
	case errors.Is(err, article.ErrNotFound):
		s.notFound(w, r)
	case errors.Is(err, article.ErrBadPosition), errors.Is(err, strconv.ErrSyntax), errors.Is(err, strconv.ErrRange):
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
	case err != nil:
		s.serverError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) refetchArticle(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	err := s.articles.Refetch(r.Context(), sc, id)
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+id.String())
}

func (s *Server) deleteArticle(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	err := s.articles.Delete(r.Context(), sc, id)
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/library")
}

// saveEntry saves a feed entry to the library, then the browser goes back
// to next.
func (s *Server) saveEntry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	a, err := article.Get(ctx, sc, id)
	if errors.Is(err, article.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	saved, err := s.articles.Save(ctx, sc, a.URL)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+saved.String())
}

// idRequest returns the user's scope and the id in the path,
// or answers the request itself and reports false.
func (s *Server) idRequest(w http.ResponseWriter, r *http.Request) (store.Scoped, uuid.UUID, bool) {
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return store.Scoped{}, uuid.Nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		s.notFound(w, r)
		return store.Scoped{}, uuid.Nil, false
	}
	return sc, id, true
}

// articleImage serves one of the user's stored images. Images are named by
// content, so they never change and may be cached for good, privately.
func (s *Server) articleImage(w http.ResponseWriter, r *http.Request) {
	sc, err := s.db.Scope(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f, ctype, err := s.articles.OpenImage(sc, r.PathValue("name"))
	if errors.Is(err, article.ErrNoImage) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	// An SVG opened on its own is a document: let it style itself but
	// never run script or reach anything.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	_, _ = io.Copy(w, f)
}

// savedAt is when the article was saved, or created for an unsaved one.
func savedAt(a article.Article) time.Time {
	if a.SavedAt != nil {
		return a.SavedAt.Time
	}
	return a.CreatedAt.Time
}

// dateLabel formats a date for lists and the reader: today, yesterday, or
// the date, without the year when it is this year. Dates are shown in the
// server's time zone; users have none yet.
func (s *Server) dateLabel(ctx context.Context, t time.Time) string {
	now := s.now().In(time.Local)
	t = t.In(time.Local)
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	switch {
	case !t.Before(today) && t.Before(today.AddDate(0, 0, 1)):
		return i18n.T(ctx, "date.today")
	case !t.Before(today.AddDate(0, 0, -1)) && t.Before(today):
		return i18n.T(ctx, "date.yesterday")
	case t.Year() == now.Year():
		return t.Format(i18n.T(ctx, "date.layoutShort"))
	}
	return t.Format(i18n.T(ctx, "date.layout"))
}
