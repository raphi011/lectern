package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/ui"
)

const (
	// apiPrefix is where the REST API lives; it takes API tokens as Bearer credentials.
	apiPrefix = "/api/"
	// maxCapture bounds a request carrying a page's HTML.
	maxCapture = fetch.MaxPageBytes + 1<<20
)

// sharedLink finds the link in text shared from an app that puts it there
// instead of in the url field.
var sharedLink = regexp.MustCompile(`https?://\S+`)

func (s *Server) captureRoutes(r *router) {
	r.read("/manifest.webmanifest", http.HandlerFunc(s.manifest))
	r.read("/save", s.user(s.capturePage))
	r.write(http.MethodPost, "/save", s.user(s.captureSubmit))
	r.write(http.MethodPost, apiPrefix+"articles", s.apiUser(s.apiSaveArticle))
}

// isAPI reports whether a path is in the REST API.
func isAPI(path string) bool { return strings.HasPrefix(path, apiPrefix) }

// manifest is the web app manifest; its share target sends links shared
// from other apps to the save page.
func (s *Server) manifest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(ui.Manifest())
}

// capturePage asks to save a link, prefilled from a share (url, else a
// link in text) or the bookmarklet (url). The bookmarklet then sends the
// page itself, and the page's script submits it.
func (s *Server) capturePage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	link := q.Get("url")
	if link == "" {
		link = sharedLink.FindString(q.Get("text"))
	}
	s.renderCapture(w, r, http.StatusOK, ui.Form{Values: map[string]string{"url": link}})
}

func (s *Server) captureSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, maxCapture)
	if err := r.ParseMultipartForm(maxCapture); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		f, _ := withErrors(ctx, ui.Form{Values: map[string]string{}}, form.FieldErrors{"html": "article.error.html"})
		s.renderCapture(w, r, http.StatusRequestEntityTooLarge, f)
		return
	}
	f := formOf(r, "url")
	id, err := s.saveCaptured(r, f.Value("url"), r.PostFormValue("html"))
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderCapture(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+id.String())
}

func (s *Server) renderCapture(w http.ResponseWriter, r *http.Request, status int, f ui.Form) {
	p := s.page(r, i18n.T(r.Context(), "capture.title"), ui.NavNone)
	s.render(w, r, status, ui.Capture(p, ui.CaptureView{Form: f}))
}

// saveCaptured saves a link, from the page's HTML when the browser sent it.
func (s *Server) saveCaptured(r *http.Request, link, html string) (uuid.UUID, error) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	if html != "" {
		return s.articles.SavePage(ctx, sc, link, []byte(html))
	}
	return s.articles.Save(ctx, sc, link)
}

// bookmarklet returns the javascript: link that opens the save page at
// origin and, once it is ready, posts it the page's URL and HTML. Only the
// window it opened, still at origin, gets the page.
func bookmarklet(origin string) string {
	o, _ := json.Marshal(origin)
	return `javascript:(()=>{const o=` + string(o) + `,u=location.href,h=document.documentElement.outerHTML,` +
		`w=open(o+"/save?url="+encodeURIComponent(u),"lectern","popup,width=520,height=640");if(!w)return;` +
		`addEventListener("message",function f(e){if(e.source===w&&e.origin===o&&e.data==="lectern-ready"){` +
		`removeEventListener("message",f);w.postMessage({url:u,html:h},o)}})})()`
}

// apiArticle is an article as the REST API returns it.
type apiArticle struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// apiSaveArticle saves {"url": ..., "html": optional page HTML}.
func (s *Server) apiSaveArticle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, maxCapture)
	var req struct {
		URL  string `json:"url"`
		HTML string `json:"html"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be a JSON object with url and optional html, at most 6 MB"})
		return
	}
	id, err := s.saveCaptured(r, req.URL, req.HTML)
	var fe form.FieldErrors
	if errors.As(err, &fe) {
		msgs := map[string]string{}
		for field, key := range fe {
			msgs[field] = i18n.T(ctx, key)
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": msgs})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	a, err := article.Get(ctx, sc, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, apiArticle{ID: a.ID.String(), URL: a.URL, Title: a.Title, Status: string(a.FetchStatus), Error: string(a.FetchError)})
}

// apiUser wraps REST API handlers: without a user, it answers 401 instead
// of sending the client to the sign-in page.
func (s *Server) apiUser(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.FromContext(r.Context()); !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Lectern"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "send an API token as Authorization: Bearer <token>"})
			return
		}
		h(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
