package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"coins/internal/db"
)

const transactionsPerPage = 50

// TransactionDateGroup groups transactions under a single YYYY-MM-DD header.
type TransactionDateGroup struct {
	Date         string
	DateLabel    string
	Transactions []db.Transaction
}

// MonthOption represents a selectable YYYY-MM entry in the transactions month filter.
type MonthOption struct {
	Value string
	Label string
}

// TransactionsView holds view data for GET /transactions.
type TransactionsView struct {
	Groups           []TransactionDateGroup
	Categories       []db.Category
	Tags             []db.Tag
	Months           []MonthOption
	FilterCategoryID int64
	FilterTagID      int64
	FilterMonth      string
	FilterFrom       string
	FilterTo         string
	FilterQuery      string
	TotalCount       int
	Page             int
	TotalPages       int
	PrevPageURL      string
	NextPageURL      string
}

// HandleTransactions renders GET /transactions with optional filtering and free-text search.
func (h *Handler) HandleTransactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	_, _ = h.store.ProcessDueRecurring(ctx, todayISO())

	filter := parseTransactionFilter(r)

	txs, err := h.store.ListTransactions(ctx, filter)
	if err != nil {
		http.Error(w, "Failed to load transactions: "+err.Error(), http.StatusInternalServerError)
		return
	}

	categories, err := h.store.ListCategories(ctx, "")
	if err != nil {
		http.Error(w, "Failed to load categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		http.Error(w, "Failed to load tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	rawMonths, err := h.store.ListTransactionMonths(ctx)
	if err != nil {
		http.Error(w, "Failed to load months: "+err.Error(), http.StatusInternalServerError)
		return
	}

	totalCount := len(txs)
	totalPages := (totalCount + transactionsPerPage - 1) / transactionsPerPage
	if totalPages < 1 {
		totalPages = 1
	}
	page := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * transactionsPerPage
	end := start + transactionsPerPage
	if start > totalCount {
		start = totalCount
	}
	if end > totalCount {
		end = totalCount
	}
	pageTxs := txs[start:end]

	var prevPageURL, nextPageURL string
	if page > 1 {
		prevPageURL = buildTransactionsPageURL(r.URL.Query(), page-1)
	}
	if page < totalPages {
		nextPageURL = buildTransactionsPageURL(r.URL.Query(), page+1)
	}

	h.render(w, r, "transactions.html", PageData{
		Title:     "Transactions",
		ActiveNav: "transactions",
		Data: TransactionsView{
			Groups:           groupTransactionsByDate(pageTxs),
			Categories:       categories,
			Tags:             tags,
			Months:           buildMonthOptions(rawMonths, filter.Month),
			FilterCategoryID: filter.CategoryID,
			FilterTagID:      filter.TagID,
			FilterMonth:      filter.Month,
			FilterFrom:       filter.StartDate,
			FilterTo:         filter.EndDate,
			FilterQuery:      filter.Query,
			TotalCount:       totalCount,
			Page:             page,
			TotalPages:       totalPages,
			PrevPageURL:      prevPageURL,
			NextPageURL:      nextPageURL,
		},
	})
}

func buildTransactionsPageURL(q url.Values, page int) string {
	params := url.Values{}
	for _, key := range []string{"q", "month", "category", "tag", "from", "to"} {
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			params.Set(key, v)
		}
	}
	if page > 1 {
		params.Set("page", strconv.Itoa(page))
	}
	encoded := params.Encode()
	if encoded == "" {
		return "/transactions"
	}
	return "/transactions?" + encoded
}

func parseTransactionFilter(r *http.Request) db.TransactionFilter {
	q := r.URL.Query()
	var filter db.TransactionFilter

	if id, err := strconv.ParseInt(q.Get("category"), 10, 64); err == nil && id > 0 {
		filter.CategoryID = id
	}
	if id, err := strconv.ParseInt(q.Get("tag"), 10, 64); err == nil && id > 0 {
		filter.TagID = id
	}
	if raw := strings.TrimSpace(q.Get("month")); raw != "" {
		if _, err := time.Parse("2006-01", raw); err == nil {
			filter.Month = raw
		}
	}
	if filter.Month == "" {
		if raw := strings.TrimSpace(q.Get("from")); raw != "" {
			if _, err := time.Parse("2006-01-02", raw); err == nil {
				filter.StartDate = raw
			}
		}
		if raw := strings.TrimSpace(q.Get("to")); raw != "" {
			if _, err := time.Parse("2006-01-02", raw); err == nil {
				filter.EndDate = raw
			}
		}
	}
	filter.Query = strings.TrimSpace(q.Get("q"))
	return filter
}

func buildMonthOptions(rawMonths []string, activeMonth string) []MonthOption {
	seen := make(map[string]bool, len(rawMonths)+2)
	var keys []string
	add := func(ym string) {
		if ym == "" || seen[ym] {
			return
		}
		seen[ym] = true
		keys = append(keys, ym)
	}
	add(time.Now().Format("2006-01"))
	add(activeMonth)
	for _, ym := range rawMonths {
		add(ym)
	}

	opts := make([]MonthOption, 0, len(keys))
	for _, ym := range keys {
		label := ym
		if parsed, err := time.Parse("2006-01", ym); err == nil {
			label = parsed.Format("January 2006")
		}
		opts = append(opts, MonthOption{Value: ym, Label: label})
	}
	return opts
}

func groupTransactionsByDate(txs []db.Transaction) []TransactionDateGroup {
	var groups []TransactionDateGroup
	for _, tr := range txs {
		if len(groups) == 0 || groups[len(groups)-1].Date != tr.Date {
			label := tr.Date
			if parsed, err := time.Parse("2006-01-02", tr.Date); err == nil {
				label = parsed.Format("Monday, Jan 2, 2006")
			}
			groups = append(groups, TransactionDateGroup{Date: tr.Date, DateLabel: label})
		}
		last := &groups[len(groups)-1]
		last.Transactions = append(last.Transactions, tr)
	}
	return groups
}

// TransactionNewView holds view data for GET /add.
type TransactionNewView struct {
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
	Tags               []db.Tag
	Currencies         []db.Currency
	Assets             []db.Asset
	ActiveCurrency     db.Currency
	Today              string
}

// HandleNewTransaction renders GET /add (dedicated quick transaction entry page).
func (h *Handler) HandleNewTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	opts, err := h.loadFormOptions(ctx)
	if err != nil {
		http.Error(w, "Failed to load form options: "+err.Error(), http.StatusInternalServerError)
		return
	}
	currencies, err := h.store.ListCurrencies(ctx)
	if err != nil {
		http.Error(w, "Failed to load currencies: "+err.Error(), http.StatusInternalServerError)
		return
	}
	assets, _ := h.store.ListAssets(ctx)

	activeCur, _ := h.displayCurrency(ctx)
	h.render(w, r, "transaction_new.html", PageData{
		Title:     "Add Transaction",
		ActiveNav: "add",
		Data: TransactionNewView{
			ExpenseCategories:  opts.ExpenseCategories,
			IncomeCategories:   opts.IncomeCategories,
			TransferCategories: opts.TransferCategories,
			Tags:               opts.Tags,
			Currencies:         currencies,
			Assets:             assets,
			ActiveCurrency:     activeCur,
			Today:              todayISO(),
		},
	})
}

// HandleCreateTransaction handles POST /transactions.
func (h *Handler) HandleCreateTransaction(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.FormValue("redirect"), "/")
	activeCur, _ := h.displayCurrency(r.Context())
	tx, tagIDs, conversionNote, errMsg := h.parseTransactionForm(r, activeCur.Code, true)
	if errMsg != "" {
		redirectErr(w, r, redirectTo, errMsg)
		return
	}

	if _, err := h.store.CreateTransaction(r.Context(), tx, tagIDs); err != nil {
		redirectErr(w, r, redirectTo, "Could not save transaction.")
		return
	}

	msg := "Transaction added."
	if conversionNote != "" {
		msg = "Transaction added (" + conversionNote + ")."
	}
	redirectMsg(w, r, redirectTo, msg)
}

// TransactionEditView holds view data for GET /transactions/{id}/edit.
type TransactionEditView struct {
	Transaction        db.Transaction
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
	Tags               []db.Tag
	SelectedTags       map[int64]bool
	Currencies         []db.Currency
	Assets             []db.Asset
	InputAmount        string
	SelectedCurrency   string
	RedirectTo         string
}

// HandleEditTransaction renders GET /transactions/{id}/edit.
func (h *Handler) HandleEditTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.URL.Query().Get("redirect"), "/transactions")

	tr, err := h.store.GetTransaction(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, redirectTo, "Transaction not found.")
			return
		}
		http.Error(w, "Failed to load transaction: "+err.Error(), http.StatusInternalServerError)
		return
	}

	opts, err := h.loadFormOptions(ctx)
	if err != nil {
		http.Error(w, "Failed to load form options: "+err.Error(), http.StatusInternalServerError)
		return
	}
	currencies, err := h.store.ListCurrencies(ctx)
	if err != nil {
		http.Error(w, "Failed to load currencies: "+err.Error(), http.StatusInternalServerError)
		return
	}

	selected := make(map[int64]bool, len(tr.Tags))
	for _, t := range tr.Tags {
		selected[t.ID] = true
	}
	assets, _ := h.store.ListAssets(ctx)

	inputAmount := FormatInputMoney(tr.Amount)
	selectedCurrency := db.BaseCurrencyCode
	if tr.OriginalCurrency != "" && tr.OriginalAmount > 0 {
		inputAmount = FormatInputMoney(tr.OriginalAmount)
		selectedCurrency = tr.OriginalCurrency
	}

	h.render(w, r, "transaction_edit.html", PageData{
		Title:     "Edit Transaction",
		ActiveNav: "transactions",
		Data: TransactionEditView{
			Transaction:        tr,
			ExpenseCategories:  opts.ExpenseCategories,
			IncomeCategories:   opts.IncomeCategories,
			TransferCategories: opts.TransferCategories,
			Tags:               opts.Tags,
			SelectedTags:       selected,
			Currencies:         currencies,
			Assets:             assets,
			InputAmount:        inputAmount,
			SelectedCurrency:   selectedCurrency,
			RedirectTo:         redirectTo,
		},
	})
}

// HandleUpdateTransaction handles POST /transactions/{id}/update.
func (h *Handler) HandleUpdateTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.FormValue("redirect"), "/transactions")
	editURL := "/transactions/" + strconv.FormatInt(id, 10) + "/edit"
	if redirectTo != "/transactions" {
		editURL = appendQueryParam(editURL, "redirect", redirectTo)
	}

	tx, tagIDs, _, errMsg := h.parseTransactionForm(r, db.BaseCurrencyCode, false)
	if errMsg != "" {
		redirectErr(w, r, editURL, errMsg)
		return
	}
	tx.ID = id

	if err := h.store.UpdateTransaction(r.Context(), tx, tagIDs); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, redirectTo, "Transaction not found.")
			return
		}
		redirectErr(w, r, editURL, "Could not update transaction.")
		return
	}

	redirectMsg(w, r, redirectTo, "Transaction updated.")
}

// HandleDeleteTransaction handles POST /transactions/{id}/delete.
func (h *Handler) HandleDeleteTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.FormValue("redirect"), "/transactions")

	if err := h.store.DeleteTransaction(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, redirectTo, "Transaction not found.")
			return
		}
		redirectErr(w, r, redirectTo, "Could not delete transaction.")
		return
	}

	redirectMsg(w, r, redirectTo, "Transaction deleted.")
}

// parseTransactionForm validates form fields and converts foreign currencies into BaseCurrencyCode (CZK).
func (h *Handler) parseTransactionForm(r *http.Request, defaultCurrency string, allowEmptyDate bool) (db.Transaction, []int64, string, string) {
	amountCents, err := parseMoneyToCents(r.FormValue("amount"))
	if err != nil || amountCents <= 0 {
		return db.Transaction{}, nil, "", "Please enter a valid positive amount."
	}

	txType := strings.TrimSpace(r.FormValue("type"))
	cat, catErr := h.resolveCategory(r.Context(), r, txType)
	if catErr != "" {
		return db.Transaction{}, nil, "", catErr
	}
	if !isValidType(txType) {
		txType = cat.Type
	}
	catID := cat.ID

	dateStr := strings.TrimSpace(r.FormValue("date"))
	if dateStr == "" && allowEmptyDate {
		dateStr = todayISO()
	}
	if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		return db.Transaction{}, nil, "", "Please enter a valid date (YYYY-MM-DD)."
	}

	inputCurCode := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if inputCurCode == "" {
		inputCurCode = defaultCurrency
	}

	tx := db.Transaction{
		Amount:       amountCents,
		Type:         txType,
		CategoryID:   catID,
		Date:         dateStr,
		Note:         r.FormValue("note"),
		ExchangeRate: 1.0,
	}

	if txType == db.TypeTransfer {
		if rawID := strings.TrimSpace(r.FormValue("asset_id")); rawID != "" {
			if id, err := strconv.ParseInt(rawID, 10, 64); err == nil && id > 0 {
				tx.AssetID = id
			}
		}
		if tx.AssetID == 0 && allowEmptyDate && strings.TrimSpace(tx.Note) != "" {
			if matched, ok, err := h.store.MatchAssetByNote(r.Context(), tx.Note); err == nil && ok {
				tx.AssetID = matched.ID
			}
		}
		if rawUnits := strings.TrimSpace(strings.ReplaceAll(r.FormValue("asset_units"), ",", ".")); rawUnits != "" {
			if u, err := strconv.ParseFloat(rawUnits, 64); err == nil && u > 0 {
				tx.AssetUnits = u
			}
		}
	}

	var conversionNote string
	if inputCurCode != db.BaseCurrencyCode {
		converted, rate, usedFallback, convErr := h.fx.Convert(r.Context(), h.store, amountCents, inputCurCode, db.BaseCurrencyCode, dateStr)
		if convErr != nil {
			return db.Transaction{}, nil, "", "Could not convert " + inputCurCode + " to " + db.BaseCurrencyCode + "."
		}
		tx.Amount = converted
		tx.OriginalAmount = amountCents
		tx.OriginalCurrency = inputCurCode
		tx.ExchangeRate = rate

		baseCur, errBase := h.store.GetCurrency(r.Context(), db.BaseCurrencyCode)
		if errBase != nil {
			baseCur = db.Currency{Code: db.BaseCurrencyCode, Symbol: "Kč", Position: db.CurrencyPosAfter}
		}
		rateNote := fmt.Sprintf("rate %.4g", rate)
		if usedFallback {
			rateNote = fmt.Sprintf("fallback rate %.4g — offline", rate)
		}
		conversionNote = fmt.Sprintf("%s %s → %s, %s", FormatInputMoney(amountCents), inputCurCode, FormatMoneyWith(converted, baseCur), rateNote)
	}

	return tx, parseTagIDs(r.Form["tag_ids"]), conversionNote, ""
}
