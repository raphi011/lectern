package web

import (
	"errors"
	"net/http"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/ui"
)

func (s *Server) tagRoutes(r *router) {
	r.read("/tags", s.user(s.tagsPage))
	r.write(http.MethodPost, "/tags/rename", s.user(s.renameTag))
	r.write(http.MethodPost, "/tags/delete", s.user(s.deleteTag))
	r.write(http.MethodPost, "/articles/{id}/tags", s.user(s.addTags))
	r.write(http.MethodPost, "/articles/{id}/tags/remove", s.user(s.removeTag))
}

func (s *Server) tagsPage(w http.ResponseWriter, r *http.Request) {
	s.renderTags(w, r, http.StatusOK, "", ui.Form{})
}

// renderTags lists the user's tags; f is the rename form of the tag named
// editing, if any.
func (s *Server) renderTags(w http.ResponseWriter, r *http.Request, status int, editing string, f ui.Form) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tags, err := article.TagCounts(ctx, sc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows := make([]ui.TagRow, 0, len(tags))
	for _, t := range tags {
		row := ui.TagRow{Name: t.Name, Count: t.Count, Form: ui.Form{Values: map[string]string{"to": t.Name}}}
		if t.Name == editing {
			row.Form = f
		}
		rows = append(rows, row)
	}
	s.render(w, r, status, ui.Tags(s.page(r, i18n.T(ctx, "tags.title"), ui.NavTags), rows))
}

func (s *Server) renameTag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	name := r.PostFormValue("name")
	f := formOf(r, "to")
	err = article.RenameTag(ctx, sc, name, f.Value("to"), s.now())
	if f, ok := withErrors(ctx, f, err); ok {
		s.renderTags(w, r, http.StatusUnprocessableEntity, name, f)
		return
	}
	s.tagDone(w, r, err)
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, err := s.db.Scope(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.tagDone(w, r, article.DeleteTag(ctx, sc, r.PostFormValue("name"), s.now()))
}

// tagDone answers a rename or delete: back to the list unless it failed.
func (s *Server) tagDone(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, article.ErrNotFound):
		s.notFound(w, r)
	case err != nil:
		s.serverError(w, r, err)
	default:
		seeOther(w, r, "/tags")
	}
}

func (s *Server) addTags(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	f := formOf(r, "tags")
	names, valid := article.ParseTags(f.Value("tags"))
	if !valid {
		f.Errors["tags"] = i18n.T(ctx, "article.error.tags")
		s.renderReader(w, r, http.StatusUnprocessableEntity, sc, id, f)
		return
	}
	if err := article.Tag(ctx, sc, id, names, s.now()); err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+id.String())
}

func (s *Server) removeTag(w http.ResponseWriter, r *http.Request) {
	sc, id, ok := s.idRequest(w, r)
	if !ok {
		return
	}
	if err := article.Untag(r.Context(), sc, id, r.PostFormValue("tag")); err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/articles/"+id.String())
}
