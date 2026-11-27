package handlers

import (
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"coins/internal/db"
	"coins/internal/fx"
)

// Handler holds dependencies for all HTTP endpoints.
type Handler struct {
	store     *db.Store
	templates map[string]*template.Template
	fx        *fx.Converter

	curMu       sync.RWMutex
	currency    db.Currency
	displayRate float64 // rate from BaseCurrencyCode (CZK) -> active display currency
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
	activeCur, err := store.GetActiveCurrency(context.Background())
	if err != nil {
		return nil, fmt.Errorf("load active currency: %w", err)
	}

	h := &Handler{
		store:       store,
		fx:          fx.NewConverter(),
		currency:    activeCur,
		displayRate: 1.0,
	}
	h.setCachedCurrency(context.Background(), activeCur)

	funcMap := template.FuncMap{
		"formatMoney": func(baseCents int64) string {
			cur, rate := h.displayCurrency()
			return FormatMoneyWith(scaleCents(baseCents, rate), cur)
		},
		"formatSignedMoney": func(baseCents int64) string {
			cur, rate := h.displayCurrency()
			return FormatSignedMoneyWith(scaleCents(baseCents, rate), cur)
		},
		"currencySymbol": func() string {
			cur, _ := h.displayCurrency()
			return cur.Symbol
		},
		"formatInputMoney": func(baseCents int64) string {
			_, rate := h.displayCurrency()
			return FormatInputMoney(scaleCents(baseCents, rate))
		},
		"formatRawInputMoney": FormatInputMoney,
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
		"recurring_edit.html",
		"categories.html",
		"tags.html",
		"settings.html",
		"settings_currencies.html",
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

	h.templates = tmpls
	return h, nil
}

func (h *Handler) activeCurrency() db.Currency {
	h.curMu.RLock()
	defer h.curMu.RUnlock()
	return h.currency
}

func (h *Handler) displayCurrency() (db.Currency, float64) {
	h.curMu.RLock()
	defer h.curMu.RUnlock()
	rate := h.displayRate
	if rate <= 0 {
		rate = 1.0
	}
	return h.currency, rate
}

func (h *Handler) setCachedCurrency(ctx context.Context, c db.Currency) {
	rate := 1.0
	if c.Code != db.BaseCurrencyCode {
		if r, _, err := h.fx.GetRate(ctx, h.store, db.BaseCurrencyCode, c.Code, todayISO()); err == nil && r > 0 {
			rate = r
		} else if c.RateToBase > 0 {
			rate = 1.0 / c.RateToBase
		}
	}
	h.curMu.Lock()
	h.currency = c
	h.displayRate = rate
	h.curMu.Unlock()
}

// SetFXBaseURL overrides the exchange rate API base URL (used in tests).
func (h *Handler) SetFXBaseURL(baseURL string) {
	h.fx.BaseURL = baseURL
}

func scaleCents(cents int64, rate float64) int64 {
	if rate == 1.0 || rate <= 0 {
		return cents
	}
	return int64(math.Round(float64(cents) * rate))
}

func (h *Handler) toBaseCents(ctx context.Context, displayCents int64, dateStr string) int64 {
	cur, rate := h.displayCurrency()
	if cur.Code == db.BaseCurrencyCode {
		return displayCents
	}
	if converted, _, _, err := h.fx.Convert(ctx, h.store, displayCents, cur.Code, db.BaseCurrencyCode, dateStr); err == nil {
		return converted
	}
	if rate > 0 {
		return int64(math.Round(float64(displayCents) / rate))
	}
	return displayCents
}

// RegisterRoutes registers all application routes on mux using Go 1.22+ patterns.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, staticFS fs.FS) {
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon.svg", http.StatusMovedPermanently)
	})

	mux.HandleFunc("GET /{$}", h.HandleOverview)
	mux.HandleFunc("GET /add", h.HandleNewTransaction)

	mux.HandleFunc("GET /transactions", h.HandleTransactions)
	mux.HandleFunc("POST /transactions", h.HandleCreateTransaction)
	mux.HandleFunc("GET /transactions/{id}/edit", h.HandleEditTransaction)
	mux.HandleFunc("POST /transactions/{id}/update", h.HandleUpdateTransaction)
	mux.HandleFunc("POST /transactions/{id}/delete", h.HandleDeleteTransaction)

	mux.HandleFunc("GET /recurring", h.HandleRecurring)
	mux.HandleFunc("POST /recurring", h.HandleCreateRecurring)
	mux.HandleFunc("GET /recurring/{id}/edit", h.HandleEditRecurring)
	mux.HandleFunc("POST /recurring/{id}/update", h.HandleUpdateRecurring)
	mux.HandleFunc("POST /recurring/{id}/delete", h.HandleDeleteRecurring)

	mux.HandleFunc("GET /categories", h.HandleCategories)
	mux.HandleFunc("POST /categories", h.HandleCreateCategory)
	mux.HandleFunc("POST /categories/{id}/update", h.HandleUpdateCategory)
	mux.HandleFunc("POST /categories/{id}/delete", h.HandleDeleteCategory)

	mux.HandleFunc("GET /tags", h.HandleTags)
	mux.HandleFunc("POST /tags", h.HandleCreateTag)
	mux.HandleFunc("POST /tags/{id}/delete", h.HandleDeleteTag)

	mux.HandleFunc("GET /settings", h.HandleSettings)
	mux.HandleFunc("GET /settings/currencies", h.HandleCurrenciesSettings)
	mux.HandleFunc("POST /settings/currency", h.HandleSetActiveCurrency)
	mux.HandleFunc("POST /settings/currencies", h.HandleCreateCurrency)
	mux.HandleFunc("POST /settings/currencies/{code}/delete", h.HandleDeleteCurrency)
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

// FormatMoneyWith formats minor units (cents) using the given currency's symbol and position.
func FormatMoneyWith(cents int64, cur db.Currency) string {
	neg := cents < 0
	abs := cents
	if neg {
		abs = -abs
	}
	whole := addThousandsSeparators(abs / 100)
	num := fmt.Sprintf("%s.%02d", whole, abs%100)

	sign := ""
	if neg {
		sign = "-"
	}
	if cur.Position == db.CurrencyPosBefore {
		return fmt.Sprintf("%s%s%s", sign, cur.Symbol, num)
	}
	return fmt.Sprintf("%s%s %s", sign, num, cur.Symbol)
}

// FormatSignedMoneyWith formats minor units with an explicit "+" or "-" sign using the given currency.
func FormatSignedMoneyWith(cents int64, cur db.Currency) string {
	if cents > 0 {
		return "+" + FormatMoneyWith(cents, cur)
	}
	return FormatMoneyWith(cents, cur)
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

// formOptions holds category and tag lists shared by transaction and recurring forms.
type formOptions struct {
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
}

func (h *Handler) loadFormOptions(ctx context.Context) (formOptions, error) {
	expenseCats, err := h.store.ListCategories(ctx, db.TypeExpense)
	if err != nil {
		return formOptions{}, fmt.Errorf("load expense categories: %w", err)
	}
	incomeCats, err := h.store.ListCategories(ctx, db.TypeIncome)
	if err != nil {
		return formOptions{}, fmt.Errorf("load income categories: %w", err)
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		return formOptions{}, fmt.Errorf("load tags: %w", err)
	}
	return formOptions{
		ExpenseCategories: expenseCats,
		IncomeCategories:  incomeCats,
		Tags:              tags,
	}, nil
}

func parseTagIDs(values []string) []int64 {
	var ids []int64
	for _, raw := range values {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

func parsePathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func redirectErr(w http.ResponseWriter, r *http.Request, target, msg string) {
	http.Redirect(w, r, appendQueryParam(target, "err", msg), http.StatusSeeOther)
}

func redirectMsg(w http.ResponseWriter, r *http.Request, target, msg string) {
	http.Redirect(w, r, appendQueryParam(target, "msg", msg), http.StatusSeeOther)
}
