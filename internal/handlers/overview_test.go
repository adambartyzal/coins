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
