package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"coins/internal/db"
)

func TestAPICreateTransaction_AuthAndBasicFlow(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// 1. Missing token -> 401
	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions", strings.NewReader(`{"amount": "150 Kč", "merchant": "Albert"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Invalid token -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/v1/transactions", strings.NewReader(`{"amount": "150 Kč"}`))
	req.Header.Set("Authorization", "Bearer coins_invalid")
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with invalid token, got %d", rec.Code)
	}

	// 3. Create valid token + configure default category and tag
	rawToken, tokMeta, err := env.store.CreateAPIToken(ctx, "iPhone 16")
	if err != nil {
		t.Fatalf("CreateAPIToken failed: %v", err)
	}
	cats, err := env.store.ListCategories(ctx, db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}
	defaultCat := cats[0]
	tagID, err := env.store.CreateTag(ctx, "Apple Pay")
	if err != nil {
		t.Fatalf("CreateTag failed: %v", err)
	}
	if err := env.store.SaveShortcutSettings(ctx, db.ShortcutSettings{
		DefaultCategoryID: defaultCat.ID,
		DefaultTagID:      tagID,
	}); err != nil {
		t.Fatalf("SaveShortcutSettings failed: %v", err)
	}

	// 4. Send Czech Apple Pay formatted amount with non-breaking spaces and comma decimal
	body := `{"amount": "1\u00a0249,50\u00a0Kč", "merchant": "Albert", "card": "Visa"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/transactions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+rawToken)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		ID       int64  `json:"id"`
		Amount   int64  `json:"amount"`
		Category string `json:"category"`
		Note     string `json:"note"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Amount != 124950 {
		t.Errorf("expected amount 124950, got %d", resp.Amount)
	}
	if resp.Note != "Albert" {
		t.Errorf("expected note Albert, got %q", resp.Note)
	}
	if resp.Category != defaultCat.Name {
		t.Errorf("expected category %q, got %q", defaultCat.Name, resp.Category)
	}

	saved, err := env.store.GetTransaction(ctx, resp.ID)
	if err != nil {
		t.Fatalf("GetTransaction failed: %v", err)
	}
	if len(saved.Tags) != 1 || saved.Tags[0].Name != "Apple Pay" {
		t.Errorf("expected default tag 'Apple Pay', got %+v", saved.Tags)
	}

	// 5. Revoke token -> subsequent call returns 401
	if err := env.store.DeleteAPIToken(ctx, tokMeta.ID); err != nil {
		t.Fatalf("DeleteAPIToken failed: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/transactions", strings.NewReader(`{"amount": 99}`))
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoking token, got %d", rec.Code)
	}
}

func TestAPICreateTransaction_ForeignCurrencyAndMerchantAutoMatch(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// Mock FX server returning 1 EUR = 25.0 CZK
	fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"EUR","date":"2026-12-16","rates":{"CZK":25.0}}`))
	}))
	defer fxSrv.Close()
	env.handler.SetFXBaseURL(fxSrv.URL)

	rawToken, _, err := env.store.CreateAPIToken(ctx, "Shortcut")
	if err != nil {
		t.Fatalf("CreateAPIToken failed: %v", err)
	}

	// Create a distinct category and seed a prior transaction for "Starbucks"
	coffeeCatID, err := env.store.CreateCategory(ctx, db.Category{
		Name:  "Coffee",
		Type:  db.TypeExpense,
		Color: "#6f4e37",
		Icon:  "☕",
	})
	if err != nil {
		t.Fatalf("CreateCategory failed: %v", err)
	}
	if _, err := env.store.CreateTransaction(ctx, db.Transaction{
		Amount:     12000,
		Type:       db.TypeExpense,
		CategoryID: coffeeCatID,
		Date:       "2026-12-10",
		Note:       "Starbucks",
	}, nil); err != nil {
		t.Fatalf("seed prior transaction failed: %v", err)
	}

	// Send EUR payment for "starbucks" (different case) -> should auto-match Coffee + convert EUR to CZK
	body := `{"amount": "€10.50", "merchant": "starbucks", "date": "2026-12-16"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		ID               int64  `json:"id"`
		Amount           int64  `json:"amount"`
		OriginalAmount   int64  `json:"original_amount"`
		OriginalCurrency string `json:"original_currency"`
		Category         string `json:"category"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Category != "Coffee" {
		t.Errorf("expected auto-matched category 'Coffee', got %q", resp.Category)
	}
	if resp.OriginalAmount != 1050 || resp.OriginalCurrency != "EUR" {
		t.Errorf("expected original 1050 EUR, got %d %q", resp.OriginalAmount, resp.OriginalCurrency)
	}
	if resp.Amount != 26250 {
		t.Errorf("expected converted amount 26250 CZK cents, got %d", resp.Amount)
	}
}

func TestShortcutsSettingsPage_TokenLifecycle(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// GET /settings/shortcuts
	rec := env.do(httptest.NewRequest(http.MethodGet, "/settings/shortcuts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings/shortcuts expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "/api/v1/transactions") {
		t.Errorf("expected endpoint URL in shortcuts settings page")
	}

	// POST /settings/shortcuts/tokens
	form := url.Values{"name": {"My iPhone"}}
	req := httptest.NewRequest(http.MethodPost, "/settings/shortcuts/tokens", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /settings/shortcuts/tokens expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Bearer coins_") {
		t.Errorf("expected generated Bearer token to be shown once in HTML")
	}

	tokens, err := env.store.ListAPITokens(ctx)
	if err != nil || len(tokens) != 1 {
		t.Fatalf("expected 1 stored token, got %d (err=%v)", len(tokens), err)
	}

	// POST /settings/shortcuts/tokens/{id}/delete
	delURL := "/settings/shortcuts/tokens/" + strconv.FormatInt(tokens[0].ID, 10) + "/delete"
	rec = env.do(httptest.NewRequest(http.MethodPost, delURL, nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST delete token expected 303, got %d", rec.Code)
	}
	tokens, err = env.store.ListAPITokens(ctx)
	if err != nil || len(tokens) != 0 {
		t.Fatalf("expected 0 tokens after delete, got %d (err=%v)", len(tokens), err)
	}
}
