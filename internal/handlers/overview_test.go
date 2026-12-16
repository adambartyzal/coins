package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"coins/internal/db"
	"coins/internal/handlers"
)

type testEnv struct {
	mux     *http.ServeMux
	store   *db.Store
	handler *handlers.Handler
	user    db.User
	cookie  *http.Cookie
}

func (e *testEnv) userCtx(t *testing.T) context.Context {
	return db.WithUserID(t.Context(), e.user.ID)
}

func (e *testEnv) do(req *http.Request) *httptest.ResponseRecorder {
	if e.cookie != nil {
		req.AddCookie(e.cookie)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Register first user (automatically claims seeded sample data).
	user, err := store.CreateUser(t.Context(), "adam@example.com", "secret123")
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	token, err := store.CreateSession(t.Context(), user.ID, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	h, err := handlers.New(store, os.DirFS("../../web/templates"))
	if err != nil {
		t.Fatalf("handlers.New() failed: %v", err)
	}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, os.DirFS("../../web/static"))

	return &testEnv{
		mux:     mux,
		store:   store,
		handler: h,
		user:    user,
		cookie:  &http.Cookie{Name: "coins_session", Value: token},
	}
}

func TestOverviewPeriodsRenderZeroJSChartsAndBudgets(t *testing.T) {
	env := newTestEnv(t)

	for _, path := range []string{
		"/",
		"/?period=week",
		"/?period=month",
		"/?period=year",
	} {
		rec := env.do(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned status %d: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()

		if strings.Contains(body, "ZgotmplZ") {
			t.Fatalf("GET %s contains ZgotmplZ", path)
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
	env := newTestEnv(t)

	cats, err := env.store.ListCategories(env.userCtx(t), db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}

	form := url.Values{
		"type":        {"expense"},
		"amount":      {"12.50"},
		"category_id": {strconvFormatInt(cats[0].ID)},
		"date":        {"2026-11-25"},
		"note":        {"Test espresso"},
		"redirect":    {"/?period=month&date=2026-11"},
	}

	req := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := env.do(req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions returned status %d, expected 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/?period=month&date=2026-11") || !strings.Contains(loc, "msg=") {
		t.Fatalf("unexpected redirect location: %q", loc)
	}
}

func TestAddTransactionPageRendersZeroJS(t *testing.T) {
	env := newTestEnv(t)

	rec := env.do(httptest.NewRequest(http.MethodGet, "/add", nil))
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
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	rec := env.do(httptest.NewRequest(http.MethodGet, "/recurring", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recurring returned %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("GET /recurring rendered unsafe template or script")
	}

	cats, err := env.store.ListCategories(ctx, db.TypeExpense)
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
	postRec := env.do(postReq)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /recurring returned %d, expected 303", postRec.Code)
	}

	rules, err := env.store.ListRecurringRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].Amount != 1599 {
		t.Fatalf("expected 1 recurring rule with amount 1599, got %+v (err=%v)", rules, err)
	}

	editPath := "/recurring/" + strconvFormatInt(rules[0].ID) + "/edit"
	eRec := env.do(httptest.NewRequest(http.MethodGet, editPath, nil))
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
	uRec := env.do(uReq)
	if uRec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s returned %d, expected 303", updPath, uRec.Code)
	}

	updated, err := env.store.GetRecurringRule(ctx, rules[0].ID)
	if err != nil || updated.Amount != 2450 || updated.Frequency != db.FreqWeekly || updated.Note != "Updated sub" {
		t.Fatalf("recurring rule not updated as expected: %+v (err=%v)", updated, err)
	}
}

func TestSettingsCurrencySwitchReflectsOnOverview(t *testing.T) {
	env := newTestEnv(t)

	rec := env.do(httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "Kč") {
		t.Fatalf("expected default currency Kč on Overview")
	}

	sRec := env.do(httptest.NewRequest(http.MethodGet, "/settings", nil))
	if sRec.Code != http.StatusOK || strings.Contains(sRec.Body.String(), "ZgotmplZ") || strings.Contains(strings.ToLower(sRec.Body.String()), "<script") {
		t.Fatalf("GET /settings failed: status=%d", sRec.Code)
	}

	form := url.Values{"currency": {"EUR"}}
	pReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(form.Encode()))
	pReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pRec := env.do(pReq)
	if pRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/currency returned %d, expected 303", pRec.Code)
	}

	rec2 := env.do(httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec2.Body.String(), "€") {
		t.Fatalf("expected € on Overview after switching currency to EUR")
	}
}

func TestForeignCurrencyConversionAndCaching(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	apiHits := 0
	mockFX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rates":{"CZK":25.15}}`))
	}))
	defer mockFX.Close()
	env.handler.SetFXBaseURL(mockFX.URL)

	cats, err := env.store.ListCategories(ctx, db.TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}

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
	rec := env.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions returned %d, expected 303", rec.Code)
	}
	if apiHits != 1 {
		t.Fatalf("expected 1 FX API hit, got %d", apiHits)
	}

	txs, err := env.store.ListTransactions(ctx, db.TransactionFilter{StartDate: "2026-11-25", EndDate: "2026-11-25"})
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
	if found == nil || found.Amount != 25150 || found.OriginalAmount != 1000 || found.OriginalCurrency != "EUR" {
		t.Fatalf("unexpected converted transaction: %+v", found)
	}

	// Second EUR transaction on same date should hit SQLite cache (apiHits stays 1)
	req2 := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	env.do(req2)
	if apiHits != 1 {
		t.Fatalf("expected cached FX rate (apiHits=1), got %d", apiHits)
	}

	listRec := env.do(httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(listRec.Body.String(), "10.00 EUR") {
		t.Fatalf("expected original currency 10.00 EUR on /transactions")
	}
}

func TestDisplayCurrencySwitchPreservesValue(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	mockFX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("base") == "EUR" {
			_, _ = w.Write([]byte(`{"rates":{"CZK":25.0}}`))
			return
		}
		_, _ = w.Write([]byte(`{"rates":{"EUR":0.04}}`))
	}))
	defer mockFX.Close()
	env.handler.SetFXBaseURL(mockFX.URL)

	sForm := url.Values{"currency": {"EUR"}}
	sReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(sForm.Encode()))
	sReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	env.do(sReq)

	cats, err := env.store.ListCategories(ctx, db.TypeExpense)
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
	env.do(txReq)

	eurRec := env.do(httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(eurRec.Body.String(), "-5.00 €") {
		t.Fatalf("expected -5.00 € when displaying in EUR")
	}

	cForm := url.Values{"currency": {"CZK"}}
	cReq := httptest.NewRequest(http.MethodPost, "/settings/currency", strings.NewReader(cForm.Encode()))
	cReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	env.do(cReq)

	czkRec := env.do(httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(czkRec.Body.String(), "-125.00 Kč") {
		t.Fatalf("expected -125.00 Kč after switching back to CZK")
	}
}

func TestEditAndUpdateTransactionFlow(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	txs, err := env.store.ListTransactions(ctx, db.TransactionFilter{Type: db.TypeExpense})
	if err != nil || len(txs) == 0 {
		t.Fatalf("ListTransactions failed: %v", err)
	}
	target := txs[0]

	editPath := "/transactions/" + strconvFormatInt(target.ID) + "/edit"
	rec := env.do(httptest.NewRequest(http.MethodGet, editPath, nil))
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
	postRec := env.do(postReq)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s returned %d, expected 303", updatePath, postRec.Code)
	}

	updated, err := env.store.GetTransaction(ctx, target.ID)
	if err != nil {
		t.Fatalf("GetTransaction after update failed: %v", err)
	}
	if updated.Amount != 4299 || updated.Note != "Edited from test" || updated.Date != "2026-11-24" {
		t.Fatalf("transaction not updated as expected: %+v", updated)
	}
}

func TestAuthAndMultiUserIsolation(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	h, err := handlers.New(store, os.DirFS("../../web/templates"))
	if err != nil {
		t.Fatalf("handlers.New failed: %v", err)
	}
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, os.DirFS("../../web/static"))

	// Unauthenticated visit with 0 users -> redirects to /register
	rec0 := httptest.NewRecorder()
	mux.ServeHTTP(rec0, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec0.Code != http.StatusSeeOther || rec0.Header().Get("Location") != "/register" {
		t.Fatalf("expected 303 -> /register, got %d -> %q", rec0.Code, rec0.Header().Get("Location"))
	}

	// Register User 1 (claims seeded transactions)
	reg1 := url.Values{"email": {"user1@example.com"}, "password": {"pass1234"}, "password_confirm": {"pass1234"}}
	r1Req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(reg1.Encode()))
	r1Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r1Rec := httptest.NewRecorder()
	mux.ServeHTTP(r1Rec, r1Req)
	if r1Rec.Code != http.StatusSeeOther {
		t.Fatalf("register user1 failed: %d", r1Rec.Code)
	}

	// Unauthenticated visit now redirects to /login
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec1.Code != http.StatusSeeOther || rec1.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 -> /login, got %d -> %q", rec1.Code, rec1.Header().Get("Location"))
	}

	// Register User 2 (should get clean empty transaction list, isolated from User 1)
	reg2 := url.Values{"email": {"sister@example.com"}, "password": {"pass5678"}, "password_confirm": {"pass5678"}}
	r2Req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(reg2.Encode()))
	r2Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r2Rec := httptest.NewRecorder()
	mux.ServeHTTP(r2Rec, r2Req)
	var u2Cookie *http.Cookie
	for _, c := range r2Rec.Result().Cookies() {
		if c.Name == "coins_session" {
			u2Cookie = c
		}
	}
	if u2Cookie == nil {
		t.Fatalf("expected session cookie after user2 registration")
	}

	// User 2 visits /transactions -> should see empty state, not User 1's seeded transactions
	u2TxReq := httptest.NewRequest(http.MethodGet, "/transactions", nil)
	u2TxReq.AddCookie(u2Cookie)
	u2TxRec := httptest.NewRecorder()
	mux.ServeHTTP(u2TxRec, u2TxReq)
	if !strings.Contains(u2TxRec.Body.String(), "No transactions match") {
		t.Fatalf("expected User 2 to have isolated empty transactions")
	}

	// Logout invalidates User 2's session
	loReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
	loReq.AddCookie(u2Cookie)
	loRec := httptest.NewRecorder()
	mux.ServeHTTP(loRec, loReq)
	if loRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /logout returned %d", loRec.Code)
	}

	// Using old cookie after logout redirects to /login
	afterReq := httptest.NewRequest(http.MethodGet, "/", nil)
	afterReq.AddCookie(u2Cookie)
	afterRec := httptest.NewRecorder()
	mux.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusSeeOther || afterRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected redirect to /login after logout, got %d -> %q", afterRec.Code, afterRec.Header().Get("Location"))
	}

	// Disabling registrations blocks /register and hides the signup link on /login
	h.SetAllowRegister(false)
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if strings.Contains(loginRec.Body.String(), "/register") {
		t.Fatalf("expected /login to hide /register link when allowRegister=false")
	}

	botForm := url.Values{"email": {"bot@example.com"}, "password": {"botpass123"}, "password_confirm": {"botpass123"}}
	botReq := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(botForm.Encode()))
	botReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	botRec := httptest.NewRecorder()
	mux.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusSeeOther || !strings.HasPrefix(botRec.Header().Get("Location"), "/login") {
		t.Fatalf("expected POST /register blocked when allowRegister=false, got %d -> %q", botRec.Code, botRec.Header().Get("Location"))
	}
	if count, _ := store.CountUsers(t.Context()); count != 2 {
		t.Fatalf("expected user count to remain 2, got %d", count)
	}
}

func TestTransferExcludedFromOverviewStats(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	summaryBefore, err := env.store.GetPeriodSummary(ctx, "2026-11-01", "2026-11-30")
	if err != nil {
		t.Fatalf("GetPeriodSummary failed: %v", err)
	}

	transferCatID, err := env.store.CreateCategory(ctx, db.Category{
		Name:  "Transfer",
		Type:  db.TypeTransfer,
		Color: "#64748b",
		Icon:  "🔄",
	})
	if err != nil {
		t.Fatalf("CreateCategory(transfer) failed: %v", err)
	}

	form := url.Values{
		"type":        {db.TypeTransfer},
		"amount":      {"5000.00"},
		"category_id": {strconvFormatInt(transferCatID)},
		"date":        {"2026-11-26"},
		"note":        {"Move to savings"},
		"redirect":    {"/transactions"},
	}
	req := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := env.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /transactions (transfer) returned %d", rec.Code)
	}

	// Overview totals must be unchanged by transfers
	summaryAfter, err := env.store.GetPeriodSummary(ctx, "2026-11-01", "2026-11-30")
	if err != nil {
		t.Fatalf("GetPeriodSummary after failed: %v", err)
	}
	if summaryAfter != summaryBefore {
		t.Fatalf("transfer altered overview summary: before=%+v after=%+v", summaryBefore, summaryAfter)
	}

	// Transactions page should show the transfer with ⇄ marker
	txRec := env.do(httptest.NewRequest(http.MethodGet, "/transactions", nil))
	if !strings.Contains(txRec.Body.String(), "⇄") || !strings.Contains(txRec.Body.String(), "Move to savings") {
		t.Fatalf("expected transfer row with ⇄ on /transactions")
	}
}

func TestCategoryFrequencyOrderAndTypeAhead(t *testing.T) {
	env := newTestEnv(t)
	ctx := env.userCtx(t)

	// Create two G* expense categories and give "Groceries" more transactions than "Gifts".
	giftsID, err := env.store.CreateCategory(ctx, db.Category{
		Name: "Gifts", Type: db.TypeExpense, Color: "#f59e0b", Icon: "🎁",
	})
	if err != nil {
		t.Fatalf("CreateCategory Gifts failed: %v", err)
	}
	groceriesID, err := env.store.CreateCategory(ctx, db.Category{
		Name: "Groceries", Type: db.TypeExpense, Color: "#22c55e", Icon: "🛒",
	})
	if err != nil {
		t.Fatalf("CreateCategory Groceries failed: %v", err)
	}
	for i := 0; i < 10; i++ {
		if _, err := env.store.CreateTransaction(ctx, db.Transaction{
			Amount: 10000, Type: db.TypeExpense, CategoryID: groceriesID, Date: "2026-11-10", Note: "Shop",
		}, nil); err != nil {
			t.Fatalf("seed Groceries tx failed: %v", err)
		}
	}
	if _, err := env.store.CreateTransaction(ctx, db.Transaction{
		Amount: 5000, Type: db.TypeExpense, CategoryID: giftsID, Date: "2026-11-10", Note: "Gift",
	}, nil); err != nil {
		t.Fatalf("seed Gifts tx failed: %v", err)
	}

	// Verify /add renders Category before Amount and Groceries before Gifts in datalist.
	addRec := env.do(httptest.NewRequest(http.MethodGet, "/add", nil))
	if addRec.Code != http.StatusOK {
		t.Fatalf("GET /add returned %d", addRec.Code)
	}
	body := addRec.Body.String()
	catPos := strings.Index(body, `id="tx-category"`)
	amtPos := strings.Index(body, `id="tx-amount"`)
	if catPos < 0 || amtPos < 0 || catPos > amtPos {
		t.Fatalf("expected Category field before Amount field on /add")
	}
	grocPos := strings.Index(body, `value="Groceries"`)
	giftPos := strings.Index(body, `value="Gifts"`)
	if grocPos < 0 || giftPos < 0 || grocPos > giftPos {
		t.Fatalf("expected Groceries before Gifts in datalist by frequency")
	}

	// Submitting prefix "G" should resolve to the most frequent G* expense category ("Groceries").
	form := url.Values{
		"type":     {"expense"},
		"category": {"G"},
		"amount":   {"42.00"},
		"date":     {"2026-11-26"},
		"note":     {"Prefix test"},
		"redirect": {"/add"},
	}
	req := httptest.NewRequest(http.MethodPost, "/transactions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := env.do(req)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=Transaction+added") {
		t.Fatalf("POST /transactions with category=G failed: status=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	txs, err := env.store.ListTransactions(ctx, db.TransactionFilter{Query: "Prefix test"})
	if err != nil || len(txs) != 1 {
		t.Fatalf("expected 1 Prefix test transaction, got %d (err=%v)", len(txs), err)
	}
	if txs[0].CategoryID != groceriesID {
		t.Fatalf("expected category=G to resolve to Groceries (%d), got %d (%s)", groceriesID, txs[0].CategoryID, txs[0].CategoryName)
	}
}

func TestLoginRateLimit(t *testing.T) {
	env := newTestEnv(t)

	postLogin := func(ip, password string) *httptest.ResponseRecorder {
		form := url.Values{
			"email":    {"adam@example.com"},
			"password": {password},
		}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		env.mux.ServeHTTP(rec, req)
		return rec
	}

	// 5 failed attempts return invalid credentials error.
	for i := 0; i < 5; i++ {
		rec := postLogin("203.0.113.10", "wrong-password")
		if !strings.Contains(rec.Header().Get("Location"), "Invalid+email+or+password") {
			t.Fatalf("attempt %d: expected invalid credentials error, got %q", i+1, rec.Header().Get("Location"))
		}
	}

	// 6th attempt from same IP is rate-limited even with the right password.
	blocked := postLogin("203.0.113.10", "secret123")
	if !strings.Contains(blocked.Header().Get("Location"), "Too+many+failed+login+attempts") {
		t.Fatalf("expected rate-limit error on 6th attempt, got %q", blocked.Header().Get("Location"))
	}

	// Different IP is unaffected and can sign in normally.
	other := postLogin("203.0.113.11", "secret123")
	if other.Header().Get("Location") != "/" {
		t.Fatalf("expected different IP to sign in to /, got %q", other.Header().Get("Location"))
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
