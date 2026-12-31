package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"coins/internal/db"
)

// ShortcutsSettingsView holds view data for GET /settings/shortcuts.
type ShortcutsSettingsView struct {
	Tokens            []db.APIToken
	NewToken          string
	NewTokenName      string
	ExpenseCategories []db.Category
	Tags              []db.Tag
	Defaults          db.ShortcutSettings
	EndpointURL       string
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}

func (h *Handler) renderShortcutsSettings(w http.ResponseWriter, r *http.Request, newToken, newTokenName string, flash *FlashMessage) {
	ctx := r.Context()

	tokens, err := h.store.ListAPITokens(ctx)
	if err != nil {
		http.Error(w, "Failed to load API tokens: "+err.Error(), http.StatusInternalServerError)
		return
	}
	expenseCats, err := h.store.ListCategories(ctx, db.TypeExpense)
	if err != nil {
		http.Error(w, "Failed to load categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		http.Error(w, "Failed to load tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defaults, err := h.store.GetShortcutSettings(ctx)
	if err != nil {
		http.Error(w, "Failed to load shortcut settings: "+err.Error(), http.StatusInternalServerError)
		return
	}

	h.render(w, r, "settings_shortcuts.html", PageData{
		Title:     "Apple Pay & iOS Shortcuts",
		ActiveNav: "settings",
		Flash:     flash,
		Data: ShortcutsSettingsView{
			Tokens:            tokens,
			NewToken:          newToken,
			NewTokenName:      newTokenName,
			ExpenseCategories: expenseCats,
			Tags:              tags,
			Defaults:          defaults,
			EndpointURL:       requestBaseURL(r) + "/api/v1/transactions",
		},
	})
}

// HandleShortcutsSettings renders GET /settings/shortcuts.
func (h *Handler) HandleShortcutsSettings(w http.ResponseWriter, r *http.Request) {
	h.renderShortcutsSettings(w, r, "", "", nil)
}

// HandleCreateAPIToken handles POST /settings/shortcuts/tokens.
// It renders the page directly so the newly generated token is shown once without leaking into URLs.
func (h *Handler) HandleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if len(name) > 64 {
		name = name[:64]
	}

	rawToken, tok, err := h.store.CreateAPIToken(r.Context(), name)
	if err != nil {
		redirectErr(w, r, "/settings/shortcuts", "Could not generate API token.")
		return
	}

	h.renderShortcutsSettings(w, r, rawToken, tok.Name, &FlashMessage{
		Kind: "success",
		Text: "API token generated. Copy it now — it will not be shown again.",
	})
}

// HandleDeleteAPIToken handles POST /settings/shortcuts/tokens/{id}/delete.
func (h *Handler) HandleDeleteAPIToken(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid token ID", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteAPIToken(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, "/settings/shortcuts", "API token not found.")
			return
		}
		redirectErr(w, r, "/settings/shortcuts", "Could not revoke API token.")
		return
	}

	redirectMsg(w, r, "/settings/shortcuts", "API token revoked.")
}

// HandleSaveShortcutDefaults handles POST /settings/shortcuts/defaults.
func (h *Handler) HandleSaveShortcutDefaults(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	var cfg db.ShortcutSettings
	if raw := strings.TrimSpace(r.FormValue("default_category_id")); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			cfg.DefaultCategoryID = id
		}
	}
	if raw := strings.TrimSpace(r.FormValue("default_tag_id")); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			cfg.DefaultTagID = id
		}
	}

	if err := h.store.SaveShortcutSettings(r.Context(), cfg); err != nil {
		redirectErr(w, r, "/settings/shortcuts", "Could not save shortcut defaults.")
		return
	}

	redirectMsg(w, r, "/settings/shortcuts", "Apple Pay defaults saved.")
}
