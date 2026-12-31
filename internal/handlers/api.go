package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"coins/internal/db"
)

type apiCreateTransactionRequest struct {
	Amount   json.RawMessage `json:"amount"`
	Currency string          `json:"currency"`
	Merchant string          `json:"merchant"`
	Card     string          `json:"card"`
	Note     string          `json:"note"`
	Category string          `json:"category"`
	Date     string          `json:"date"`
	Type     string          `json:"type"`
	Tags     []string        `json:"tags"`
}

type apiCreateTransactionResponse struct {
	ID               int64  `json:"id"`
	Amount           int64  `json:"amount"`
	FormattedAmount  string `json:"formatted_amount"`
	OriginalAmount   int64  `json:"original_amount,omitempty"`
	OriginalCurrency string `json:"original_currency,omitempty"`
	Type             string `json:"type"`
	Category         string `json:"category"`
	Note             string `json:"note"`
	Date             string `json:"date"`
}

type apiErrorResponse struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if tok := strings.TrimSpace(r.Header.Get("X-API-Token")); tok != "" {
		return tok
	}
	return ""
}

// HandleAPICreateTransaction handles POST /api/v1/transactions for external integrations
// such as iOS Shortcuts Apple Pay automations.
func (h *Handler) HandleAPICreateTransaction(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	now := time.Now()
	if !h.apiLimiter.allow(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, apiErrorResponse{Error: "Too many failed authentication attempts. Try again later."})
		return
	}

	rawToken := extractBearerToken(r)
	if rawToken == "" {
		h.apiLimiter.recordFailure(ip, now)
		writeJSON(w, http.StatusUnauthorized, apiErrorResponse{Error: "Missing Authorization: Bearer <token> header."})
		return
	}

	user, err := h.store.AuthenticateAPIToken(r.Context(), rawToken)
	if err != nil {
		h.apiLimiter.recordFailure(ip, now)
		writeJSON(w, http.StatusUnauthorized, apiErrorResponse{Error: "Invalid API token."})
		return
	}
	h.apiLimiter.reset(ip)

	ctx := db.WithUserID(r.Context(), user.ID)
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)

	var req apiCreateTransactionRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "Invalid JSON body."})
		return
	}

	txType := strings.ToLower(strings.TrimSpace(req.Type))
	if txType == "" {
		txType = db.TypeExpense
	}
	if txType != db.TypeExpense && txType != db.TypeIncome && txType != db.TypeTransfer {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "Invalid type; must be expense, income, or transfer."})
		return
	}

	currencies, err := h.store.ListCurrencies(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiErrorResponse{Error: "Failed to load currencies."})
		return
	}

	rawAmount, err := rawJSONToString(req.Amount)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "Amount is required."})
		return
	}
	inputCents, detectedCurrency, err := parseAPIAmountAndCurrency(rawAmount, req.Currency, currencies)
	if err != nil || inputCents <= 0 {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "Invalid amount; expected a positive number (e.g. 249.50 or \"249,50 Kč\")."})
		return
	}

	dateStr, err := parseAPIDate(req.Date)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "Invalid date; use YYYY-MM-DD or RFC3339."})
		return
	}

	merchant := strings.TrimSpace(req.Merchant)
	note := strings.TrimSpace(req.Note)
	card := strings.TrimSpace(req.Card)
	if note == "" {
		switch {
		case merchant != "":
			note = merchant
		case card != "":
			note = "Apple Pay (" + card + ")"
		default:
			note = "Apple Pay"
		}
	}

	cat, err := h.resolveAPICategory(ctx, req.Category, merchant, note, txType)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: err.Error()})
		return
	}

	// Determine input currency and convert to base currency (CZK) if needed.
	activeCur, _ := h.displayCurrency(ctx)
	inputCurrency := detectedCurrency
	if inputCurrency == "" {
		inputCurrency = activeCur.Code
	}

	tx := db.Transaction{
		Amount:       inputCents,
		Type:         txType,
		CategoryID:   cat.ID,
		Date:         dateStr,
		Note:         note,
		ExchangeRate: 1.0,
	}

	if inputCurrency != "" && inputCurrency != db.BaseCurrencyCode {
		converted, rate, _, convErr := h.fx.Convert(ctx, h.store, inputCents, inputCurrency, db.BaseCurrencyCode, dateStr)
		if convErr == nil && converted > 0 {
			tx.Amount = converted
			tx.OriginalAmount = inputCents
			tx.OriginalCurrency = inputCurrency
			tx.ExchangeRate = rate
		} else {
			// Fallback to currency table rate if live FX lookup fails.
			if c, err := h.store.GetCurrency(ctx, inputCurrency); err == nil && c.RateToBase > 0 {
				tx.Amount = int64(math.Round(float64(inputCents) * c.RateToBase))
				tx.OriginalAmount = inputCents
				tx.OriginalCurrency = inputCurrency
				tx.ExchangeRate = c.RateToBase
			}
		}
	}

	tagIDs := h.resolveAPITags(ctx, req.Tags)

	createdID, err := h.store.CreateTransaction(ctx, tx, tagIDs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiErrorResponse{Error: "Failed to save transaction."})
		return
	}

	cur, rate := h.displayCurrency(ctx)
	writeJSON(w, http.StatusCreated, apiCreateTransactionResponse{
		ID:               createdID,
		Amount:           tx.Amount,
		FormattedAmount:  FormatMoneyWith(scaleCents(tx.Amount, rate), cur),
		OriginalAmount:   tx.OriginalAmount,
		OriginalCurrency: tx.OriginalCurrency,
		Type:             tx.Type,
		Category:         cat.Name,
		Note:             tx.Note,
		Date:             tx.Date,
	})
}

func (h *Handler) resolveAPICategory(ctx context.Context, explicit, merchant, note, txType string) (db.Category, error) {
	cats, err := h.store.ListCategories(ctx, txType)
	if err != nil {
		return db.Category{}, errors.New("failed to load categories")
	}
	if len(cats) == 0 {
		return db.Category{}, errors.New("no categories available for type " + txType)
	}

	byID := make(map[int64]db.Category, len(cats))
	for _, c := range cats {
		byID[c.ID] = c
	}

	// 1. Explicit category by ID or case-insensitive name.
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		if id, err := strconv.ParseInt(explicit, 10, 64); err == nil {
			if c, ok := byID[id]; ok {
				return c, nil
			}
		}
		for _, c := range cats {
			if strings.EqualFold(c.Name, explicit) {
				return c, nil
			}
		}
	}

	// 2. Smart match from the most recent transaction with the same merchant/note.
	lookupKey := merchant
	if lookupKey == "" {
		lookupKey = note
	}
	if lookupKey != "" && !strings.EqualFold(lookupKey, "Apple Pay") {
		if catID, ok, err := h.store.FindLastCategoryForMerchant(ctx, lookupKey, txType); err == nil && ok {
			if c, exists := byID[catID]; exists {
				return c, nil
			}
		}
	}

	// 3. Configured default shortcut category from Settings.
	if cfg, err := h.store.GetShortcutSettings(ctx); err == nil && cfg.DefaultCategoryID > 0 {
		if c, ok := byID[cfg.DefaultCategoryID]; ok {
			return c, nil
		}
	}

	// 4. Fallback to "Other" or first category of the requested type.
	for _, c := range cats {
		if strings.EqualFold(c.Name, "Other") {
			return c, nil
		}
	}
	return cats[0], nil
}

func (h *Handler) resolveAPITags(ctx context.Context, requested []string) []int64 {
	seen := make(map[int64]bool)
	var ids []int64
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	if cfg, err := h.store.GetShortcutSettings(ctx); err == nil && cfg.DefaultTagID > 0 {
		add(cfg.DefaultTagID)
	}

	if len(requested) > 0 {
		if allTags, err := h.store.ListTags(ctx); err == nil {
			for _, name := range requested {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				for _, t := range allTags {
					if strings.EqualFold(t.Name, name) {
						add(t.ID)
						break
					}
				}
			}
		}
	}

	return ids
}

func rawJSONToString(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", errors.New("empty amount")
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		return strings.TrimSpace(s), nil
	}
	return trimmed, nil
}

func parseAPIDate(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return todayISO(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t.Format("2006-01-02"), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", errors.New("invalid date")
}

// parseAPIAmountAndCurrency parses localized Apple Pay amount strings such as
// "249,50 Kč", "1 250,00 Kč", "€12.90", "$5.99", "CZK 199", or plain "249.5".
func parseAPIAmountAndCurrency(raw, explicitCurrency string, currencies []db.Currency) (int64, string, error) {
	cur := strings.ToUpper(strings.TrimSpace(explicitCurrency))
	if cur == "" {
		cur = detectCurrencyCode(raw, currencies)
	}

	// Keep only digits, dots, and commas.
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsDigit(r) || r == '.' || r == ',' {
			b.WriteRune(r)
		}
	}
	numStr := b.String()
	if numStr == "" {
		return 0, cur, errors.New("no digits in amount")
	}

	hasDot := strings.Contains(numStr, ".")
	hasComma := strings.Contains(numStr, ",")

	switch {
	case hasDot && hasComma:
		// Whichever separator appears last is the decimal separator.
		if strings.LastIndex(numStr, ",") > strings.LastIndex(numStr, ".") {
			numStr = strings.ReplaceAll(numStr, ".", "")
			numStr = strings.ReplaceAll(numStr, ",", ".")
		} else {
			numStr = strings.ReplaceAll(numStr, ",", "")
		}
	case hasComma:
		if strings.Count(numStr, ",") > 1 {
			numStr = strings.ReplaceAll(numStr, ",", "")
		} else {
			before, after, _ := strings.Cut(numStr, ",")
			if len(after) == 3 && len(before) >= 1 && before != "0" {
				numStr = before + after
			} else {
				numStr = before + "." + after
			}
		}
	case hasDot:
		if strings.Count(numStr, ".") > 1 {
			numStr = strings.ReplaceAll(numStr, ".", "")
		}
	}

	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, cur, errors.New("invalid numeric amount")
	}
	cents := int64(math.Round(math.Abs(val) * 100))
	if cents <= 0 {
		return 0, cur, errors.New("amount must be positive")
	}
	return cents, cur, nil
}

func detectCurrencyCode(raw string, currencies []db.Currency) string {
	upper := strings.ToUpper(raw)

	// 1. Match configured currency codes (longest first isn't needed for 3-letter codes,
	//    check whole-token or substring match for ISO codes).
	for _, c := range currencies {
		if c.Code != "" && strings.Contains(upper, strings.ToUpper(c.Code)) {
			return strings.ToUpper(c.Code)
		}
	}

	// 2. Match common ISO codes even if not yet in currencies table.
	for _, code := range []string{"CZK", "EUR", "USD", "GBP", "PLN", "CHF", "HUF"} {
		if strings.Contains(upper, code) {
			return code
		}
	}

	// 3. Match configured symbols.
	for _, c := range currencies {
		if c.Symbol != "" && strings.Contains(raw, c.Symbol) {
			return strings.ToUpper(c.Code)
		}
	}

	// 4. Match common currency symbols.
	symbolMap := []struct {
		sym  string
		code string
	}{
		{"Kč", "CZK"},
		{"kč", "CZK"},
		{"€", "EUR"},
		{"£", "GBP"},
		{"$", "USD"},
		{"zł", "PLN"},
	}
	for _, s := range symbolMap {
		if strings.Contains(raw, s.sym) {
			return s.code
		}
	}
	return ""
}
