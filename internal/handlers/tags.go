package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"coins/internal/db"
)

// TagsView holds view data for GET /tags.
type TagsView struct {
	Tags []db.Tag
}

// HandleTags renders GET /tags.
func (h *Handler) HandleTags(w http.ResponseWriter, r *http.Request) {
	tags, err := h.store.ListTags(r.Context())
	if err != nil {
		http.Error(w, "Failed to load tags: "+err.Error(), http.StatusInternalServerError)
		return
	}

	h.render(w, r, "tags.html", PageData{
		Title:     "Tags",
		ActiveNav: "settings",
		Data:      TagsView{Tags: tags},
	})
}

// HandleCreateTag handles POST /tags.
func (h *Handler) HandleCreateTag(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, appendQueryParam("/tags", "err", "Tag name is required."), http.StatusSeeOther)
		return
	}

	_, err := h.store.CreateTag(r.Context(), name)
	if err != nil {
		if errors.Is(err, db.ErrDuplicateTag) {
			http.Redirect(w, r, appendQueryParam("/tags", "err", "A tag with that name already exists."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/tags", "err", "Could not create tag."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/tags", "msg", "Tag created."), http.StatusSeeOther)
}

// HandleDeleteTag handles POST /tags/{id}/delete.
func (h *Handler) HandleDeleteTag(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid tag ID", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteTag(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrTagInUse) {
			http.Redirect(w, r, appendQueryParam("/tags", "err", "Cannot delete tag: it is still assigned to transactions."), http.StatusSeeOther)
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/tags", "err", "Tag not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/tags", "err", "Could not delete tag."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/tags", "msg", "Tag deleted."), http.StatusSeeOther)
}
