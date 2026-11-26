package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"coins/internal/db"
	"coins/internal/handlers"
)

func newTestMux(t *testing.T) (*http.ServeMux, *db.Store) {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	h, err := handlers.New(store, os.DirFS("../../web/templates"))
	if err != nil {
		t.Fatalf("handlers.New() failed: %v", err)
	}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, os.DirFS("../../web/static"))
	return mux, store
}

func TestOverviewPeriodsRenderZeroJSChartsAndBudgets(t *testing.T) {
	mux, _ := newTestMux(t)

	for _, path := range []string{
		"/",
		"/?period=week",
		"/?period=month",
		"/?period=year",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned status %d: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()

		if strings.Contains(body, "ZgotmplZ") {
			t.Fatalf("GET %s contains ZgotmplZ (unsafe CSS/HTML template escaping)", path)
		}
		if strings.Contains(strings.ToLower(body), "<script") {
			t.Fatalf("GET %s must not contain any <script> tags", path)
		}
		if !strings.Contains(body, "conic-gradient(") {
			t.Fatalf("GET %s missing conic-gradient donut chart", path)
		}
		if !strings.Contains(body, `class="bar-chart`) {
			t.Fatalf("GET %s missing flexbox bar chart", path)
		}
		if !strings.Contains(body, "budget-fill-") {
			t.Fatalf("GET %s missing monthly budget progress bars", path)
		}
	}
}

func TestQuickTransactionPostAndRedirect(t *testing.T) {
	mux, store := newTestMux(t)

	cats, err := store.ListCategories(t.Context(), db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}

	form := url.Values{
		"type":        {"expense"},
		"amount":      {"12.50"},
		"category_id": {strings.TrimSpace(strconvFormatInt(cats[0].ID))},
		"date":        {"2026-11-25"},
		"note":        {"Test espresso"},
		"redirect":    {"/?period=month&date=2026-11"},
	}

	req := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions returned status %d, expected 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/?period=month&date=2026-11") || !strings.Contains(loc, "msg=") {
		t.Fatalf("unexpected redirect location: %q", loc)
	}
}

func TestAddTransactionPageRendersZeroJS(t *testing.T) {
	mux, _ := newTestMux(t)

	req := httptest.NewRequest(http.MethodGet, "/add", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /add returned %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("GET /add rendered unsafe template or script")
	}
	if !strings.Contains(body, "Add Transaction") {
		t.Fatalf("GET /add missing Add Transaction form")
	}
}

func TestRecurringPageAndCreateFlow(t *testing.T) {
	mux, store := newTestMux(t)
	ctx := t.Context()

	req := httptest.NewRequest(http.MethodGet, "/recurring", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recurring returned %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("GET /recurring rendered unsafe template or script")
	}

	cats, err := store.ListCategories(ctx, db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}

	form := url.Values{
		"type":        {"expense"},
		"amount":      {"15.99"},
		"category_id": {strconvFormatInt(cats[0].ID)},
		"frequency":   {"monthly"},
		"next_date":   {"2026-12-01"},
		"note":        {"Music subscription"},
	}
	postReq := httptest.NewRequest(http.MethodPost, "/recurring", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /recurring returned %d, expected 303", postRec.Code)
	}

	rules, err := store.ListRecurringRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].Amount != 1599 {
		t.Fatalf("expected 1 recurring rule with amount 1599, got %+v (err=%v)", rules, err)
	}

	// Edit & update the recurring rule
	editPath := "/recurring/" + strconvFormatInt(rules[0].ID) + "/edit"
	eRec := httptest.NewRecorder()
	mux.ServeHTTP(eRec, httptest.NewRequest(http.MethodGet, editPath, nil))
	if eRec.Code != http.StatusOK || strings.Contains(eRec.Body.String(), "ZgotmplZ") {
		t.Fatalf("GET %s failed: status=%d", editPath, eRec.Code)
	}

	updForm := url.Values{
		"type":        {"expense"},
		"amount":      {"24.50"},
		"category_id": {strconvFormatInt(cats[0].ID)},
		"frequency":   {"weekly"},
		"next_date":   {"2026-12-05"},
		"note":        {"Updated sub"},
		"active":      {"1"},
	}
	updPath := "/recurring/" + strconvFormatInt(rules[0].ID) + "/update"
	uReq := httptest.NewRequest(http.MethodPost, updPath, strings.NewReader(updForm.Encode()))
	uReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	uRec := httptest.NewRecorder()
	mux.ServeHTTP(uRec, uReq)
	if uRec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s returned %d, expected 303", updPath, uRec.Code)
	}

	updated, err := store.GetRecurringRule(ctx, rules[0].ID)
	if err != nil || updated.Amount != 2450 || updated.Frequency != db.FreqWeekly || updated.Note != "Updated sub" {
		t.Fatalf("recurring rule not updated as expected: %+v (err=%v)", updated, err)
	}
}

func TestSettingsCurrencySwitchReflectsOnOverview(t *testing.T) {
	mux, _ := newTestMux(t)

	// Default CZK should render "Kč" on Overview
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "Kč") {
		t.Fatalf("expected default currency Kč on Overview")
	}

	// GET /settings should render cleanly
	sReq := httptest.NewRequest(http.MethodGet, "/settings", nil)
	sRec := httptest.NewRecorder()
	mux.ServeHTTP(sRec, sReq)
	if sRec.Code != http.StatusOK || strings.Contains(sRec.Body.String(), "ZgotmplZ") || strings.Contains(strings.ToLower(sRec.Body.String()), "<script") {
		t.Fatalf("GET /settings failed: status=%d", sRec.Code)
	}

	// Switch active currency to EUR
	form := url.Values{"currency": {"EUR"}}
	pReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(form.Encode()))
	pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pRec := httptest.NewRecorder()
	mux.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/currency returned %d, expected 303", pRec.Code)
	}

	// Overview should now display €
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if !strings.Contains(rec2.Body.String(), "€") {
		t.Fatalf("expected € on Overview after switching currency to EUR")
	}
}

func TestForeignCurrencyConversionAndCaching(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	h, err := handlers.New(store, os.DirFS("../../web/templates"))
	if err != nil {
		t.Fatalf("handlers.New failed: %v", err)
	}

	apiHits := 0
	mockFX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rates":{"CZK":25.15}}`))
	}))
	defer mockFX.Close()
	h.SetFXBaseURL(mockFX.URL)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, os.DirFS("../../web/static"))

	cats, err := store.ListCategories(t.Context(), db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}

	// Submit 10.00 EUR transaction -> should store 251.50 CZK (25150) + original 1000 EUR
	form := url.Values{
		"type":        {"expense"},
		"amount":      {"10.00"},
		"currency":    {"EUR"},
		"category_id": {strconvFormatInt(cats[0].ID)},
		"date":        {"2026-11-25"},
		"note":        {"Vienna coffee"},
		"redirect":    {"/add"},
	}
	req := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions returned %d, expected 303", rec.Code)
	}
	if apiHits != 1 {
		t.Fatalf("expected 1 FX API hit, got %d", apiHits)
	}

	txs, err := store.ListTransactions(t.Context(), db.TransactionFilter{StartDate: "2026-11-25", EndDate: "2026-11-25"})
	if err != nil || len(txs) == 0 {
		t.Fatalf("ListTransactions failed: %v", err)
	}
	var found *db.Transaction
	for i := range txs {
		if txs[i].Note == "Vienna coffee" {
			found = &txs[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("converted transaction not found")
	}
	if found.Amount != 25150 || found.OriginalAmount != 1000 || found.OriginalCurrency != "EUR" {
		t.Fatalf("unexpected converted transaction: %+v", *found)
	}

	// Second EUR transaction on same date should hit SQLite cache (apiHits stays 1)
	req2 := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if apiHits != 1 {
		t.Fatalf("expected cached FX rate (apiHits=1), got %d", apiHits)
	}

	// Transactions page should display original amount "10.00 EUR"
	listReq := httptest.NewRequest(http.MethodGet, "/transactions", nil)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)
	if !strings.Contains(listRec.Body.String(), "10.00 EUR") {
		t.Fatalf("expected original currency 10.00 EUR on /transactions")
	}
}

func TestDisplayCurrencySwitchPreservesValue(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	h, err := handlers.New(store, os.DirFS("../../web/templates"))
	if err != nil {
		t.Fatalf("handlers.New failed: %v", err)
	}

	// Mock 1 EUR = 25 CZK, 1 CZK = 0.04 EUR
	mockFX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("base") == "EUR" {
			_, _ = w.Write([]byte(`{"rates":{"CZK":25.0}}`))
			return
		}
		_, _ = w.Write([]byte(`{"rates":{"EUR":0.04}}`))
	}))
	defer mockFX.Close()
	h.SetFXBaseURL(mockFX.URL)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, os.DirFS("../../web/static"))

	// 1. Switch display currency to EUR
	sForm := url.Values{"currency": {"EUR"}}
	sReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(sForm.Encode()))
	sReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(httptest.NewRecorder(), sReq)

	// 2. Add a 5.00 EUR transaction while viewing in EUR
	cats, err := store.ListCategories(t.Context(), db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}
	txForm := url.Values{
		"type":        {"expense"},
		"amount":      {"5.00"},
		"currency":    {"EUR"},
		"category_id": {strconvFormatInt(cats[0].ID)},
		"date":        {"2026-11-26"},
		"note":        {"Neco za 5 eur"},
		"redirect":    {"/add"},
	}
	txReq := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(txForm.Encode()))
	txReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(httptest.NewRecorder(), txReq)

	// In EUR display mode, should show -5.00 €
	eurRec := httptest.NewRecorder()
	mux.ServeHTTP(eurRec, httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(eurRec.Body.String(), "-5.00 €") {
		t.Fatalf("expected -5.00 € when displaying in EUR")
	}

	// 3. Switch display currency back to CZK
	cForm := url.Values{"currency": {"CZK"}}
	cReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(cForm.Encode()))
	cReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(httptest.NewRecorder(), cReq)

	// In CZK display mode, 5 EUR must display as -125.00 Kč (NOT -5.00 Kč!)
	czkRec := httptest.NewRecorder()
	mux.ServeHTTP(czkRec, httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(czkRec.Body.String(), "-125.00 Kč") {
		t.Fatalf("expected -125.00 Kč after switching back to CZK")
	}
}

func TestEditAndUpdateTransactionFlow(t *testing.T) {
	mux, store := newTestMux(t)
	ctx := t.Context()

	txs, err := store.ListTransactions(ctx, db.TransactionFilter{Type: db.TypeExpense})
	if err != nil || len(txs) == 0 {
		t.Fatalf("ListTransactions failed: %v", err)
	}
	target := txs[0]

	editPath := "/transactions/" + strconvFormatInt(target.ID) + "/edit"
	req := httptest.NewRequest(http.MethodGet, editPath, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s returned %d: %s", editPath, rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("GET %s rendered unsafe template or script", editPath)
	}
	if !strings.Contains(body, "Save Changes") {
		t.Fatalf("GET %s missing Save Changes button", editPath)
	}

	form := url.Values{
		"type":        {target.Type},
		"amount":      {"42.99"},
		"category_id": {strconvFormatInt(target.CategoryID)},
		"date":        {"2026-11-24"},
		"note":        {"Edited from test"},
		"redirect":    {"/transactions"},
	}
	updatePath := "/transactions/" + strconvFormatInt(target.ID) + "/update"
	postReq := httptest.NewRequest(http.MethodPost, updatePath, strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s returned %d, expected 303", updatePath, postRec.Code)
	}

	updated, err := store.GetTransaction(ctx, target.ID)
	if err != nil {
		t.Fatalf("GetTransaction after update failed: %v", err)
	}
	if updated.Amount != 4299 || updated.Note != "Edited from test" || updated.Date != "2026-11-24" {
		t.Fatalf("transaction not updated as expected: %+v", updated)
	}
}

func strconvFormatInt(v int64) string {
	return url.QueryEscape(func() string {
		if v == 0 {
			return "0"
		}
		var b [20]byte
		i := len(b)
		for v > 0 {
			i--
			b[i] = byte('0' + v%10)
			v /= 10
		}
		return string(b[i:])
	}())
}
