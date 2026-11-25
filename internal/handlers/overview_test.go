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
