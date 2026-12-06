package web

import (
	"net/http"
	"net/url"

	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/ui"
)

// siteFields are the fields of the site form, on the preview (GET) and on
// following (POST).
var siteFields = []string{"url", "list", "title", "link_selector", "title_selector", "date_selector", "tags"}

func (s *Server) siteRoutes(r *router) {
	r.read("/feeds/site", s.user(s.sitePage))
	r.write(http.MethodPost, "/feeds/sites", s.user(s.addSite))
}

// sitePage previews a site without a feed: detection fills in the rule,
// or the user's edited rule is applied ("Update preview").
func (s *Server) sitePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	f := ui.Form{Values: map[string]string{}, Errors: map[string]string{}}
	for _, n := range siteFields {
		f.Values[n] = q.Get(n)
	}
	v := ui.SiteView{Form: f, SaveAll: q.Get("save_all") == "1"}
	if f.Value("url") == "" {
		s.renderSite(w, r, http.StatusOK, v)
		return
	}
	rule := feed.Rule{Link: f.Value("link_selector"), Title: f.Value("title_selector"), Date: f.Value("date_selector")}
	if q.Has("detect") {
		rule = feed.Rule{}
	}
	pv, err := s.feeds.Preview(ctx, f.Value("url"), f.Value("list"), rule)
	if f, ok := withErrors(ctx, f, err); ok {
		v.Form = f
		s.renderSite(w, r, http.StatusUnprocessableEntity, v)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Checked = true
	if pv.Found != feed.StepCustom {
		f.Values["url"] = pv.URL
		f.Values["list"] = pv.List
		f.Values["title"] = pv.Title
		f.Values["link_selector"] = pv.Rule.Link
		f.Values["title_selector"] = pv.Rule.Title
		f.Values["date_selector"] = pv.Rule.Date
		v.Feed = pv.Feed
		v.Steps = siteSteps(r, pv)
	}
	for _, e := range pv.Entries {
		row := ui.EntryRow{Title: e.Title, URL: e.URL}
		if row.Title == "" {
			row.Title = e.URL
		}
		if e.Published != nil {
			row.When = s.dateLabel(ctx, *e.Published)
		}
		v.Entries = append(v.Entries, row)
	}
	s.renderSite(w, r, http.StatusOK, v)
}

// siteSteps says what each detection step found.
func siteSteps(r *http.Request, pv feed.Preview) []ui.SiteStep {
	ctx := r.Context()
	feedStep := ui.SiteStep{Text: i18n.T(ctx, "site.step.feed.none")}
	if pv.Feed != "" {
		feedStep = ui.SiteStep{Text: i18n.T(ctx, "site.step.feed.found"), Found: true}
	}
	sitemap := ui.SiteStep{Text: i18n.T(ctx, "site.step.sitemap.none")}
	list := ui.SiteStep{Text: i18n.T(ctx, "site.step.list.none")}
	switch pv.Found {
	case feed.StepSitemap:
		sitemap = ui.SiteStep{Text: i18n.T(ctx, "site.step.sitemap.found"), Found: true}
		list.Text = i18n.T(ctx, "site.step.list.skipped")
	case feed.StepList:
		list = ui.SiteStep{Text: i18n.T(ctx, "site.step.list.found"), Found: true}
	}
	return []ui.SiteStep{feedStep, sitemap, list}
}

func (s *Server) renderSite(w http.ResponseWriter, r *http.Request, status int, v ui.SiteView) {
	p := s.page(r, i18n.T(r.Context(), "site.title"), ui.NavFeeds)
	p.Back, p.BackLabel = "/feeds", i18n.T(r.Context(), "feeds.all")
	s.render(w, r, status, ui.Site(p, v))
}

func (s *Server) addSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := formOf(r, siteFields...)
	saveAll := r.PostFormValue("save_all") == "1"
	id, err := s.feeds.AddSite(ctx, sc, feed.Site{
		URL:      f.Value("url"),
		List:     f.Value("list"),
		Title:    f.Value("title"),
		Rule:     feed.Rule{Link: f.Value("link_selector"), Title: f.Value("title_selector"), Date: f.Value("date_selector")},
		Settings: feed.Settings{SaveAll: saveAll, Tags: f.Value("tags")},
	})
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderSite(w, r, http.StatusUnprocessableEntity, ui.SiteView{Form: f, SaveAll: saveAll})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/feeds/"+id.String())
}

// sitePath is the preview of the site at u.
func sitePath(u string) string { return "/feeds/site?url=" + url.QueryEscape(u) }
