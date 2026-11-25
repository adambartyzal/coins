package handlers

import (
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"coins/internal/db"
)

// Handler holds dependencies for all HTTP endpoints.
type Handler struct {
	store     *db.Store
	templates map[string]*template.Template
}

// FlashMessage displays feedback after POST actions (Redirect-After-POST).
type FlashMessage struct {
	Kind string // "success" or "error"
	Text string
}

// PageData is the common envelope passed to layout.html.
type PageData struct {
	Title     string
	ActiveNav string // "overview", "transactions", "categories", "tags"
	Flash     *FlashMessage
	Data      any
}

// New creates a Handler and parses embedded templates paired with layout.html.
func New(store *db.Store, templateFS fs.FS) (*Handler, error) {
	funcMap := template.FuncMap{
		"formatMoney":       FormatMoney,
		"formatSignedMoney": FormatSignedMoney,
		"formatInputMoney":  FormatInputMoney,
		"formatPct": func(p float64) string {
			return fmt.Sprintf("%.1f%%", p)
		},
		"css": func(s string) template.CSS {
			return template.CSS(s)
		},
	}

	pages := []string{
		"overview.html",
		"transaction_new.html",
		"transactions.html",
		"transaction_edit.html",
		"recurring.html",
		"categories.html",
		"tags.html",
	}

	tmpls := make(map[string]*template.Template, len(pages))
	for _, page := range pages {
		if _, err := fs.Stat(templateFS, page); err != nil {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcMap).ParseFS(templateFS, "layout.html", page)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", page, err)
		}
		tmpls[page] = t
	}

	return &Handler{
		store:     store,
		templates: tmpls,
	}, nil
}

// RegisterRoutes registers all application routes on mux using Go 1.22+ patterns.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, staticFS fs.FS) {
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))

	mux.HandleFunc("GET /{$}", h.HandleOverview)
	mux.HandleFunc("GET /add", h.HandleNewTransaction)

	mux.HandleFunc("GET /transactions", h.HandleTransactions)
	mux.HandleFunc("POST /transactions", h.HandleCreateTransaction)
	mux.HandleFunc("GET /transactions/{id}/edit", h.HandleEditTransaction)
	mux.HandleFunc("POST /transactions/{id}/update", h.HandleUpdateTransaction)
	mux.HandleFunc("POST /transactions/{id}/delete", h.HandleDeleteTransaction)

	mux.HandleFunc("GET /recurring", h.HandleRecurring)
	mux.HandleFunc("POST /recurring", h.HandleCreateRecurring)
	mux.HandleFunc("POST /recurring/{id}/toggle", h.HandleToggleRecurring)
	mux.HandleFunc("POST /recurring/{id}/delete", h.HandleDeleteRecurring)

	mux.HandleFunc("GET /categories", h.HandleCategories)
	mux.HandleFunc("POST /categories", h.HandleCreateCategory)
	mux.HandleFunc("POST /categories/{id}/update", h.HandleUpdateCategory)
	mux.HandleFunc("POST /categories/{id}/delete", h.HandleDeleteCategory)

	mux.HandleFunc("GET /tags", h.HandleTags)
	mux.HandleFunc("POST /tags", h.HandleCreateTag)
	mux.HandleFunc("POST /tags/{id}/delete", h.HandleDeleteTag)
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, page string, pd PageData) {
	t, ok := h.templates[page]
	if !ok {
		http.Error(w, fmt.Sprintf("Page %q is not implemented yet.", page), http.StatusNotImplemented)
		return
	}

	if pd.Flash == nil {
		pd.Flash = readFlash(r)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout.html", pd); err != nil {
		http.Error(w, "Failed to render page: "+err.Error(), http.StatusInternalServerError)
	}
}

func readFlash(r *http.Request) *FlashMessage {
	if msg := strings.TrimSpace(r.URL.Query().Get("msg")); msg != "" {
		return &FlashMessage{Kind: "success", Text: msg}
	}
	if errMsg := strings.TrimSpace(r.URL.Query().Get("err")); errMsg != "" {
		return &FlashMessage{Kind: "error", Text: errMsg}
	}
	return nil
}

// FormatMoney formats minor units (cents) as "$1,234.56".
func FormatMoney(cents int64) string {
	neg := cents < 0
	abs := cents
	if neg {
		abs = -abs
	}
	dollars := abs / 100
	rem := abs % 100

	whole := addThousandsSeparators(dollars)
	if neg {
		return fmt.Sprintf("-$%s.%02d", whole, rem)
	}
	return fmt.Sprintf("$%s.%02d", whole, rem)
}

// FormatSignedMoney formats minor units with an explicit "+" or "-" sign.
func FormatSignedMoney(cents int64) string {
	if cents > 0 {
		return "+" + FormatMoney(cents)
	}
	if cents < 0 {
		return FormatMoney(cents)
	}
	return "$0.00"
}

// FormatInputMoney formats minor units as "123.45" for HTML number inputs.
func FormatInputMoney(cents int64) string {
	if cents <= 0 {
		return "0.00"
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func addThousandsSeparators(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
		if len(s) > lead {
			b.WriteByte(',')
		}
	}
	for i := lead; i < len(s); i += 3 {
		if i > lead {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// parseMoneyToCents parses a decimal string like "12.50" or "40" into minor units (cents).
func parseMoneyToCents(raw string) (int64, error) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, ",", "."))
	if raw == "" {
		return 0, nil
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, fmt.Errorf("invalid amount %q", raw)
	}
	if val < 0 {
		return 0, fmt.Errorf("amount must be non-negative")
	}
	return int64(math.Round(val * 100)), nil
}

func safeRedirectTarget(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return fallback
	}
	return raw
}

func appendQueryParam(target, key, val string) string {
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	return target + sep + key + "=" + template.URLQueryEscaper(val)
}

func todayISO() string {
	return time.Now().Format("2006-01-02")
}
