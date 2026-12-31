package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"coins/internal/db"
)

func TestAssets_ETFMarketFetchAndSVGChart(t *testing.T) {
	env := newTestEnv(t)

	// Mock Yahoo Finance returning PRAE.DE in EUR with 3 daily points
	yahooSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"chart": {
				"result": [{
					"meta": {"currency": "EUR", "regularMarketPrice": 110.0},
					"timestamp": [1764547200, 1765756800, 1767139200],
					"indicators": {"quote": [{"close": [100.0, 105.0, 110.0]}]}
				}]
			}
		}`))
	}))
	defer yahooSrv.Close()
	env.handler.SetMarketBaseURL(yahooSrv.URL)

	// Mock FX server returning 1 EUR = 25.0 CZK
	fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"EUR","date":"2026-12-31","rates":{"CZK":25.0}}`))
	}))
	defer fxSrv.Close()
	env.handler.SetFXBaseURL(fxSrv.URL)

	// Create ETF asset: 10 units of PRAE.DE, 25,000 CZK invested
	form := url.Values{
		"name":             {"PRAE.DE"},
		"kind":             {"etf"},
		"ticker":           {"PRAE.DE"},
		"currency":         {"EUR"},
		"initial_units":    {"10"},
		"initial_invested": {"25000"},
		"match_keywords":   {"PRAE.DE, PRAE"},
	}
	req := httptest.NewRequest(http.MethodPost, "/assets", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := env.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assets expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	// GET /assets should render total value 10 * 110 EUR * 25 CZK = 27,500.00 Kč (+10.0%) and inline SVG chart
	rec = env.do(httptest.NewRequest(http.MethodGet, "/assets?range=all", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "27,500.00") {
		t.Errorf("expected portfolio value 27,500.00 in /assets HTML")
	}
	if !strings.Contains(body, "+10.0%") {
		t.Errorf("expected +10.0%% gain in /assets HTML")
	}
	if !strings.Contains(body, "<svg viewBox=\"0 0 720 220\"") {
		t.Errorf("expected Zero-JS inline SVG chart in /assets HTML")
	}
	if strings.Contains(body, "<script") {
		t.Errorf("unexpected <script> tag found; Coins must stay Zero-JS")
	}
}

func TestAssets_ManualAssetAutoLinkAndBalanceSnapshot(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// Create Transfer Out and Transfer In categories
	outCatID, err := env.store.CreateCategory(ctx, db.Category{Name: "Transfer Out", Type: db.TypeTransfer, Color: "#64748b", Icon: "↗️"})
	if err != nil {
		t.Fatalf("CreateCategory Transfer Out: %v", err)
	}
	inCatID, err := env.store.CreateCategory(ctx, db.Category{Name: "Transfer In", Type: db.TypeTransfer, Color: "#64748b", Icon: "↙️"})
	if err != nil {
		t.Fatalf("CreateCategory Transfer In: %v", err)
	}

	// Seed historical transfers: two matching Penzijní, one unrelated ("Nájem Veru")
	if _, err := env.store.CreateTransaction(ctx, db.Transaction{Amount: 170000, Type: db.TypeTransfer, CategoryID: outCatID, Date: "2026-10-01", Note: "ČSOB penzijní"}, nil); err != nil {
		t.Fatalf("seed tx 1: %v", err)
	}
	if _, err := env.store.CreateTransaction(ctx, db.Transaction{Amount: 170000, Type: db.TypeTransfer, CategoryID: outCatID, Date: "2026-11-01", Note: "Příspěvek na Penzijko"}, nil); err != nil {
		t.Fatalf("seed tx 2: %v", err)
	}
	if _, err := env.store.CreateTransaction(ctx, db.Transaction{Amount: 500000, Type: db.TypeTransfer, CategoryID: inCatID, Date: "2026-11-15", Note: "Nájem Veru"}, nil); err != nil {
		t.Fatalf("seed unrelated tx: %v", err)
	}

	// Create Manual Penzijní asset with keywords
	assetID, err := env.store.CreateAsset(ctx, db.Asset{
		Name:          "Penzijní",
		Kind:          db.AssetKindManual,
		Currency:      "CZK",
		MatchKeywords: "penzijní, penzijko",
	})
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}

	// Auto-link matching transfers via POST /assets/{id}/autolink
	autoURL := "/assets/" + strconv.FormatInt(assetID, 10) + "/autolink"
	rec := env.do(httptest.NewRequest(http.MethodPost, autoURL, nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST autolink expected 303, got %d", rec.Code)
	}

	linked, err := env.store.ListAssetTransactions(ctx, assetID)
	if err != nil {
		t.Fatalf("ListAssetTransactions: %v", err)
	}
	if len(linked) != 2 {
		t.Fatalf("expected 2 linked transfers, got %d", len(linked))
	}

	// Record manual balance snapshot of 4,000 Kč
	valForm := url.Values{"value": {"4000"}, "date": {"2026-12-31"}}
	valReq := httptest.NewRequest(http.MethodPost, "/assets/"+strconv.FormatInt(assetID, 10)+"/value", strings.NewReader(valForm.Encode()))
	valReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = env.do(valReq)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST value expected 303, got %d", rec.Code)
	}

	// GET /assets/{id} should show value 4,000.00, invested 3,400.00, gain +600.00
	rec = env.do(httptest.NewRequest(http.MethodGet, "/assets/"+strconv.FormatInt(assetID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/{id} expected 200, got %d", rec.Code)
	}
	html := rec.Body.String()
	if !strings.Contains(html, "4,000.00") || !strings.Contains(html, "3,400.00") || !strings.Contains(html, "600.00") || !strings.Contains(html, "+17.6%") {
		t.Errorf("expected value 4,000.00, invested 3,400.00, gain 600.00 (+17.6%%) in detail page")
	}

	// Adding a new Transfer Out with note "ČSOB penzijní" without selecting asset_id should auto-match!
	txForm := url.Values{
		"type":     {"transfer"},
		"category": {"Transfer Out"},
		"amount":   {"1700"},
		"currency": {"CZK"},
		"date":     {"2026-12-01"},
		"note":     {"ČSOB penzijní"},
	}
	txReq := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(txForm.Encode()))
	txReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = env.do(txReq)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions expected 303, got %d", rec.Code)
	}
	linked, _ = env.store.ListAssetTransactions(ctx, assetID)
	if len(linked) != 3 {
		t.Fatalf("expected 3 linked transfers after note auto-match, got %d", len(linked))
	}

	// Deleting asset must preserve transactions (just unlink asset_id = 0)
	delReq := httptest.NewRequest(http.MethodPost, "/assets/"+strconv.FormatInt(assetID, 10)+"/delete", nil)
	rec = env.do(delReq)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST delete asset expected 303, got %d", rec.Code)
	}
	allTxs, err := env.store.ListTransactions(ctx, db.TransactionFilter{Type: db.TypeTransfer})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if len(allTxs) != 4 {
		t.Errorf("expected all 4 transfer transactions to remain after deleting asset, got %d", len(allTxs))
	}
}

func TestAssets_CashAutoTrackedFromTransactions(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// Create cash asset with baseline 600,000 Kč as of 2026-12-31
	cashID, err := env.store.CreateAsset(ctx, db.Asset{
		Name:        "Provozní peníze",
		Kind:        db.AssetKindCash,
		Currency:    "CZK",
		ManualValue: 60000000,
		InitialDate: "2026-12-31",
	})
	if err != nil {
		t.Fatalf("CreateAsset cash: %v", err)
	}

	expCats, _ := env.store.ListCategories(ctx, db.TypeExpense)
	incCats, _ := env.store.ListCategories(ctx, db.TypeIncome)
	outCatID, _ := env.store.CreateCategory(ctx, db.Category{Name: "Transfer Out", Type: db.TypeTransfer, Color: "#64748b", Icon: "↗️"})

	// Transaction on 2026-12-31 (<= baseline) should NOT change balance
	_, _ = env.store.CreateTransaction(ctx, db.Transaction{Amount: 50000, Type: db.TypeExpense, CategoryID: expCats[0].ID, Date: "2026-12-31", Note: "Old"}, nil)
	// Transactions after baseline: -1,000 expense, +50,000 income, -10,000 transfer out => +39,000 => 639,000 Kč
	_, _ = env.store.CreateTransaction(ctx, db.Transaction{Amount: 100000, Type: db.TypeExpense, CategoryID: expCats[0].ID, Date: "2027-01-02", Note: "Groceries"}, nil)
	_, _ = env.store.CreateTransaction(ctx, db.Transaction{Amount: 5000000, Type: db.TypeIncome, CategoryID: incCats[0].ID, Date: "2027-01-03", Note: "Salary"}, nil)
	_, _ = env.store.CreateTransaction(ctx, db.Transaction{Amount: 1000000, Type: db.TypeTransfer, CategoryID: outCatID, Date: "2027-01-04", Note: "ČSOB investice"}, nil)

	rec := env.do(httptest.NewRequest(http.MethodGet, "/assets/"+strconv.FormatInt(cashID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET cash detail expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "639,000.00") {
		t.Errorf("expected auto-tracked cash balance 639,000.00 in detail page")
	}

	// Reconcile balance to 640,000 Kč as of 2027-01-05 -> resets baseline cleanly
	valForm := url.Values{"value": {"640000"}, "date": {"2027-01-05"}}
	valReq := httptest.NewRequest(http.MethodPost, "/assets/"+strconv.FormatInt(cashID, 10)+"/value", strings.NewReader(valForm.Encode()))
	valReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = env.do(valReq)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST reconcile expected 303, got %d", rec.Code)
	}
	rec = env.do(httptest.NewRequest(http.MethodGet, "/assets/"+strconv.FormatInt(cashID, 10), nil))
	if !strings.Contains(rec.Body.String(), "640,000.00") {
		t.Errorf("expected reconciled cash balance 640,000.00 in detail page")
	}
}
