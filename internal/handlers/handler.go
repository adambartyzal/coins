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
	"time"

	"coins/internal/db"
	"coins/internal/fx"
	"coins/internal/market"
)

// Handler holds dependencies for all HTTP endpoints.
type Handler struct {
	store         *db.Store
	templates     map[string]*template.Template
	fx            *fx.Converter
	market        *market.Client
	allowRegister bool
	loginLimiter  *loginRateLimiter
	apiLimiter    *loginRateLimiter
}

// FlashMessage displays feedback after POST actions (Redirect-After-POST).
type FlashMessage struct {
	Kind string // "success" or "error"
	Text string
}

// PageData is the common envelope passed to layout.html.
type PageData struct {
	Title     string
	ActiveNav string // "overview", "add", "transactions", "settings"
	HideNav   bool
	Flash     *FlashMessage
	Data      any
}

// New creates a Handler and parses embedded templates paired with layout.html.
func New(store *db.Store, templateFS fs.FS) (*Handler, error) {
	h := &Handler{
		store:         store,
		fx:            fx.NewConverter(),
		market:        market.NewClient(),
		allowRegister: true,
		loginLimiter:  newLoginRateLimiter(),
		apiLimiter:    newLoginRateLimiter(),
	}

	// Default FuncMap placeholders; per-request currency functions are bound in render().
	baseFuncMap := template.FuncMap{
		"formatMoney":         func(int64) string { return "" },
		"formatSignedMoney":   func(int64) string { return "" },
		"currencySymbol":      func() string { return "" },
		"formatInputMoney":    FormatInputMoney,
		"formatRawInputMoney": FormatInputMoney,
		"formatPct": func(p float64) string {
			return fmt.Sprintf("%.1f%%", p)
		},
		"css": func(s string) template.CSS {
			return template.CSS(s)
		},
	}

	pages := []string{
		"login.html",
		"register.html",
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
		"settings_shortcuts.html",
		"assets.html",
		"asset_detail.html",
	}

	tmpls := make(map[string]*template.Template, len(pages))
	for _, page := range pages {
		if _, err := fs.Stat(templateFS, page); err != nil {
			continue
		}
		t, err := template.New("layout.html").Funcs(baseFuncMap).ParseFS(templateFS, "layout.html", page)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", page, err)
		}
		tmpls[page] = t
	}

	h.templates = tmpls
	return h, nil
}

func (h *Handler) displayCurrency(ctx context.Context) (db.Currency, float64) {
	cur, err := h.store.GetActiveCurrency(ctx)
	if err != nil {
		cur = db.Currency{Code: db.BaseCurrencyCode, Symbol: "Kč", Position: db.CurrencyPosAfter, RateToBase: 1.0}
	}
	rate := 1.0
	if cur.Code != db.BaseCurrencyCode {
		if r, _, err := h.fx.GetRate(ctx, h.store, db.BaseCurrencyCode, cur.Code, todayISO()); err == nil && r > 0 {
			rate = r
		} else if cur.RateToBase > 0 {
			rate = 1.0 / cur.RateToBase
		}
	}
	return cur, rate
}

// SetFXBaseURL overrides the exchange rate API base URL (used in tests).
func (h *Handler) SetFXBaseURL(baseURL string) {
	h.fx.BaseURL = baseURL
}

// SetMarketBaseURL overrides the Yahoo Finance API base URL (used in tests).
func (h *Handler) SetMarketBaseURL(baseURL string) {
	h.market.BaseURL = baseURL
}

// SetAllowRegister enables or disables new user registration on /register.
func (h *Handler) SetAllowRegister(allow bool) {
	h.allowRegister = allow
}

func scaleCents(cents int64, rate float64) int64 {
	if rate == 1.0 || rate <= 0 {
		return cents
	}
	return int64(math.Round(float64(cents) * rate))
}

func (h *Handler) toBaseCents(ctx context.Context, displayCents int64, dateStr string) int64 {
	cur, rate := h.displayCurrency(ctx)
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

	// Public authentication routes
	mux.HandleFunc("GET /login", h.HandleLoginPage)
	mux.HandleFunc("POST /login", h.HandleLogin)
	mux.HandleFunc("GET /register", h.HandleRegisterPage)
	mux.HandleFunc("POST /register", h.HandleRegister)
	mux.HandleFunc("POST /logout", h.HandleLogout)

	// Token-authenticated API routes (e.g. iOS Shortcuts / Apple Pay)
	mux.HandleFunc("POST /api/v1/transactions", h.HandleAPICreateTransaction)

	// Protected application routes
	mux.HandleFunc("GET /{$}", h.requireAuth(h.HandleOverview))
	mux.HandleFunc("GET /add", h.requireAuth(h.HandleNewTransaction))

	mux.HandleFunc("GET /transactions", h.requireAuth(h.HandleTransactions))
	mux.HandleFunc("POST /transactions", h.requireAuth(h.HandleCreateTransaction))
	mux.HandleFunc("GET /transactions/{id}/edit", h.requireAuth(h.HandleEditTransaction))
	mux.HandleFunc("POST /transactions/{id}/update", h.requireAuth(h.HandleUpdateTransaction))
	mux.HandleFunc("POST /transactions/{id}/delete", h.requireAuth(h.HandleDeleteTransaction))

	mux.HandleFunc("GET /assets", h.requireAuth(h.HandleAssets))
	mux.HandleFunc("POST /assets", h.requireAuth(h.HandleCreateAsset))
	mux.HandleFunc("POST /assets/refresh", h.requireAuth(h.HandleRefreshAllAssets))
	mux.HandleFunc("GET /assets/{id}", h.requireAuth(h.HandleAssetDetail))
	mux.HandleFunc("POST /assets/{id}/update", h.requireAuth(h.HandleUpdateAsset))
	mux.HandleFunc("POST /assets/{id}/value", h.requireAuth(h.HandleRecordManualAssetValue))
	mux.HandleFunc("POST /assets/{id}/refresh", h.requireAuth(h.HandleRefreshAsset))
	mux.HandleFunc("POST /assets/{id}/autolink", h.requireAuth(h.HandleAutoLinkAssetTransfers))
	mux.HandleFunc("POST /assets/{id}/delete", h.requireAuth(h.HandleDeleteAsset))

	mux.HandleFunc("GET /recurring", h.requireAuth(h.HandleRecurring))
	mux.HandleFunc("POST /recurring", h.requireAuth(h.HandleCreateRecurring))
	mux.HandleFunc("GET /recurring/{id}/edit", h.requireAuth(h.HandleEditRecurring))
	mux.HandleFunc("POST /recurring/{id}/update", h.requireAuth(h.HandleUpdateRecurring))
	mux.HandleFunc("POST /recurring/{id}/delete", h.requireAuth(h.HandleDeleteRecurring))

	mux.HandleFunc("GET /categories", h.requireAuth(h.HandleCategories))
	mux.HandleFunc("POST /categories", h.requireAuth(h.HandleCreateCategory))
	mux.HandleFunc("POST /categories/{id}/update", h.requireAuth(h.HandleUpdateCategory))
	mux.HandleFunc("POST /categories/{id}/delete", h.requireAuth(h.HandleDeleteCategory))

	mux.HandleFunc("GET /tags", h.requireAuth(h.HandleTags))
	mux.HandleFunc("POST /tags", h.requireAuth(h.HandleCreateTag))
	mux.HandleFunc("POST /tags/{id}/delete", h.requireAuth(h.HandleDeleteTag))

	mux.HandleFunc("GET /settings", h.requireAuth(h.HandleSettings))
	mux.HandleFunc("GET /settings/shortcuts", h.requireAuth(h.HandleShortcutsSettings))
	mux.HandleFunc("POST /settings/shortcuts/tokens", h.requireAuth(h.HandleCreateAPIToken))
	mux.HandleFunc("POST /settings/shortcuts/tokens/{id}/delete", h.requireAuth(h.HandleDeleteAPIToken))
	mux.HandleFunc("POST /settings/shortcuts/defaults", h.requireAuth(h.HandleSaveShortcutDefaults))
	mux.HandleFunc("GET /settings/currencies", h.requireAuth(h.HandleCurrenciesSettings))
	mux.HandleFunc("POST /settings/currency", h.requireAuth(h.HandleSetActiveCurrency))
	mux.HandleFunc("POST /settings/currencies", h.requireAuth(h.HandleCreateCurrency))
	mux.HandleFunc("POST /settings/currencies/{code}/delete", h.requireAuth(h.HandleDeleteCurrency))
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

	cur, rate := h.displayCurrency(r.Context())
	cloned, err := t.Clone()
	if err != nil {
		http.Error(w, "Failed to prepare template: "+err.Error(), http.StatusInternalServerError)
		return
	}
	cloned.Funcs(template.FuncMap{
		"formatMoney": func(baseCents int64) string {
			return FormatMoneyWith(scaleCents(baseCents, rate), cur)
		},
		"formatSignedMoney": func(baseCents int64) string {
			return FormatSignedMoneyWith(scaleCents(baseCents, rate), cur)
		},
		"currencySymbol": func() string {
			return cur.Symbol
		},
		"formatInputMoney": func(baseCents int64) string {
			return FormatInputMoney(scaleCents(baseCents, rate))
		},
	})

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := cloned.ExecuteTemplate(w, "layout.html", pd); err != nil {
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
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
	Tags               []db.Tag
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
	transferCats, err := h.store.ListCategories(ctx, db.TypeTransfer)
	if err != nil {
		return formOptions{}, fmt.Errorf("load transfer categories: %w", err)
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		return formOptions{}, fmt.Errorf("load tags: %w", err)
	}
	return formOptions{
		ExpenseCategories:  expenseCats,
		IncomeCategories:   incomeCats,
		TransferCategories: transferCats,
		Tags:               tags,
	}, nil
}

func isValidType(t string) bool {
	return t == db.TypeExpense || t == db.TypeIncome || t == db.TypeTransfer
}

// resolveCategory resolves a category from either category_id (numeric) or category (type-ahead text).
// When resolving by text, categories are searched in usage-frequency order (most frequent first),
// preferring categories matching txType: exact match -> prefix match -> substring match.
func (h *Handler) resolveCategory(ctx context.Context, r *http.Request, txType string) (db.Category, string) {
	if rawID := strings.TrimSpace(r.FormValue("category_id")); rawID != "" {
		catID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || catID <= 0 {
			return db.Category{}, "Please select a category."
		}
		cat, err := h.store.GetCategory(ctx, catID)
		if err != nil {
			return db.Category{}, "Selected category does not exist."
		}
		if isValidType(txType) && txType != cat.Type {
			return db.Category{}, "Selected category belongs to " + cat.Type + "s, not " + txType + "s."
		}
		return cat, ""
	}

	rawName := strings.TrimSpace(r.FormValue("category"))
	if rawName == "" {
		return db.Category{}, "Please select a category."
	}
	needle := strings.ToLower(rawName)

	allCats, err := h.store.ListCategories(ctx, "")
	if err != nil {
		return db.Category{}, "Could not load categories."
	}

	var sameType, otherType []db.Category
	for _, c := range allCats {
		if !isValidType(txType) || c.Type == txType {
			sameType = append(sameType, c)
		} else {
			otherType = append(otherType, c)
		}
	}

	match := func(cats []db.Category) (db.Category, bool) {
		for _, c := range cats {
			name := strings.ToLower(c.Name)
			withIcon := strings.ToLower(strings.TrimSpace(c.Icon + " " + c.Name))
			if name == needle || withIcon == needle {
				return c, true
			}
		}
		for _, c := range cats {
			if strings.HasPrefix(strings.ToLower(c.Name), needle) {
				return c, true
			}
		}
		for _, c := range cats {
			if strings.Contains(strings.ToLower(c.Name), needle) {
				return c, true
			}
		}
		return db.Category{}, false
	}

	if cat, ok := match(sameType); ok {
		return cat, ""
	}
	if cat, ok := match(otherType); ok {
		return db.Category{}, "Selected category belongs to " + cat.Type + "s, not " + txType + "s."
	}
	return db.Category{}, fmt.Sprintf("Category %q not found.", rawName)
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
