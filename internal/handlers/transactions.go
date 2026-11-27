package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"coins/internal/db"
)

// TransactionDateGroup groups transactions under a single YYYY-MM-DD header.
type TransactionDateGroup struct {
	Date         string
	DateLabel    string
	DailyNet     int64
	Transactions []db.Transaction
}

// MonthOption represents a selectable YYYY-MM entry in the transactions month filter.
type MonthOption struct {
	Value string
	Label string
}

// TransactionsView holds view data for GET /transactions.
type TransactionsView struct {
	Groups            []TransactionDateGroup
	Categories        []db.Category
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	Months            []MonthOption
	FilterCategoryID  int64
	FilterTagID       int64
	FilterMonth       string
	FilterFrom        string
	FilterTo          string
	FilterQuery       string
	Today             string
	TotalCount        int
}

// HandleTransactions renders GET /transactions with optional filtering by category, tag, and month.
func (h *Handler) HandleTransactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	_, _ = h.store.ProcessDueRecurring(ctx, todayISO())

	var filter db.TransactionFilter
	if raw := r.URL.Query().Get("category"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			filter.CategoryID = id
		}
	}
	if raw := r.URL.Query().Get("tag"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			filter.TagID = id
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("month")); raw != "" {
		if _, err := time.Parse("2006-01", raw); err == nil {
			filter.Month = raw
		}
	}
	if filter.Month == "" {
		if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
			if _, err := time.Parse("2006-01-02", raw); err == nil {
				filter.StartDate = raw
			}
		}
		if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
			if _, err := time.Parse("2006-01-02", raw); err == nil {
				filter.EndDate = raw
			}
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("q")); raw != "" {
		filter.Query = raw
	}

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
	var expenseCats, incomeCats []db.Category
	for _, c := range categories {
		if c.Type == db.TypeIncome {
			incomeCats = append(incomeCats, c)
		} else {
			expenseCats = append(expenseCats, c)
		}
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
	monthSeen := make(map[string]bool, len(rawMonths)+2)
	addMonth := func(ym string) {
		if ym == "" || monthSeen[ym] {
			return
		}
		monthSeen[ym] = true
	}
	currentMonth := time.Now().Format("2006-01")
	var monthKeys []string
	if !monthSeen[currentMonth] {
		addMonth(currentMonth)
		monthKeys = append(monthKeys, currentMonth)
	}
	if filter.Month != "" && !monthSeen[filter.Month] {
		addMonth(filter.Month)
		monthKeys = append(monthKeys, filter.Month)
	}
	for _, ym := range rawMonths {
		if !monthSeen[ym] {
			addMonth(ym)
			monthKeys = append(monthKeys, ym)
		}
	}
	months := make([]MonthOption, 0, len(monthKeys))
	for _, ym := range monthKeys {
		label := ym
		if parsed, err := time.Parse("2006-01", ym); err == nil {
			label = parsed.Format("January 2006")
		}
		months = append(months, MonthOption{Value: ym, Label: label})
	}

	var groups []TransactionDateGroup
	for _, tr := range txs {
		if len(groups) == 0 || groups[len(groups)-1].Date != tr.Date {
			label := tr.Date
			if parsed, err := time.Parse("2006-01-02", tr.Date); err == nil {
				label = parsed.Format("Monday, Jan 2, 2006")
			}
			groups = append(groups, TransactionDateGroup{
				Date:      tr.Date,
				DateLabel: label,
			})
		}
		last := &groups[len(groups)-1]
		last.Transactions = append(last.Transactions, tr)
		if tr.Type == db.TypeIncome {
			last.DailyNet += tr.Amount
		} else {
			last.DailyNet -= tr.Amount
		}
	}

	h.render(w, r, "transactions.html", PageData{
		Title:     "Transactions",
		ActiveNav: "transactions",
		Data: TransactionsView{
			Groups:            groups,
			Categories:        categories,
			ExpenseCategories: expenseCats,
			IncomeCategories:  incomeCats,
			Tags:              tags,
			Months:            months,
			FilterCategoryID:  filter.CategoryID,
			FilterTagID:       filter.TagID,
			FilterMonth:       filter.Month,
			FilterFrom:        filter.StartDate,
			FilterTo:          filter.EndDate,
			FilterQuery:       filter.Query,
			Today:             todayISO(),
			TotalCount:        len(txs),
		},
	})
}

// TransactionNewView holds view data for GET /add.
type TransactionNewView struct {
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	Currencies        []db.Currency
	ActiveCurrency    db.Currency
	Today             string
}

// HandleNewTransaction renders GET /add (dedicated quick transaction entry page).
func (h *Handler) HandleNewTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	expenseCats, err := h.store.ListCategories(ctx, db.TypeExpense)
	if err != nil {
		http.Error(w, "Failed to load expense categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	incomeCats, err := h.store.ListCategories(ctx, db.TypeIncome)
	if err != nil {
		http.Error(w, "Failed to load income categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		http.Error(w, "Failed to load tags: "+err.Error(), http.StatusInternalServerError)
		return
	}
	currencies, err := h.store.ListCurrencies(ctx)
	if err != nil {
		http.Error(w, "Failed to load currencies: "+err.Error(), http.StatusInternalServerError)
		return
	}

	h.render(w, r, "transaction_new.html", PageData{
		Title:     "Add Transaction",
		ActiveNav: "add",
		Data: TransactionNewView{
			ExpenseCategories: expenseCats,
			IncomeCategories:  incomeCats,
			Tags:              tags,
			Currencies:        currencies,
			ActiveCurrency:    h.activeCurrency(),
			Today:             todayISO(),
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

	amountCents, err := parseMoneyToCents(r.FormValue("amount"))
	if err != nil || amountCents <= 0 {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Please enter a valid positive amount."), http.StatusSeeOther)
		return
	}

	catID, err := strconv.ParseInt(r.FormValue("category_id"), 10, 64)
	if err != nil || catID <= 0 {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Please select a category."), http.StatusSeeOther)
		return
	}

	cat, err := h.store.GetCategory(r.Context(), catID)
	if err != nil {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Selected category does not exist."), http.StatusSeeOther)
		return
	}

	txType := strings.TrimSpace(r.FormValue("type"))
	if txType != db.TypeExpense && txType != db.TypeIncome {
		txType = cat.Type
	}
	if txType != cat.Type {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Selected category belongs to "+cat.Type+"s, not "+txType+"s."), http.StatusSeeOther)
		return
	}

	dateStr := strings.TrimSpace(r.FormValue("date"))
	if dateStr == "" {
		dateStr = todayISO()
	}
	if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Please enter a valid date (YYYY-MM-DD)."), http.StatusSeeOther)
		return
	}

	var tagIDs []int64
	for _, rawTag := range r.Form["tag_ids"] {
		if id, err := strconv.ParseInt(rawTag, 10, 64); err == nil && id > 0 {
			tagIDs = append(tagIDs, id)
		}
	}

	activeCur := h.activeCurrency()
	inputCurCode := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if inputCurCode == "" {
		inputCurCode = activeCur.Code
	}

	// Always store amounts internally in BaseCurrencyCode (CZK) so switching
	// the display currency in Settings converts consistently without corrupting data.
	storedAmount := amountCents
	var origAmount int64
	var origCurrency string
	exRate := 1.0
	msg := "Transaction added."

	if inputCurCode != db.BaseCurrencyCode {
		converted, rate, usedFallback, convErr := h.fx.Convert(r.Context(), h.store, amountCents, inputCurCode, db.BaseCurrencyCode, dateStr)
		if convErr != nil {
			http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Could not convert "+inputCurCode+" to "+db.BaseCurrencyCode+"."), http.StatusSeeOther)
			return
		}
		storedAmount = converted
		origAmount = amountCents
		origCurrency = inputCurCode
		exRate = rate

		baseCur, errBase := h.store.GetCurrency(r.Context(), db.BaseCurrencyCode)
		if errBase != nil {
			baseCur = db.Currency{Code: db.BaseCurrencyCode, Symbol: "Kč", Position: db.CurrencyPosAfter}
		}
		sourceNote := fmt.Sprintf("rate %.4g", rate)
		if usedFallback {
			sourceNote = fmt.Sprintf("fallback rate %.4g — offline", rate)
		}
		msg = fmt.Sprintf(
			"Transaction added (%s %s → %s, %s).",
			FormatInputMoney(origAmount), origCurrency, FormatMoneyWith(storedAmount, baseCur), sourceNote,
		)
	}

	_, err = h.store.CreateTransaction(r.Context(), db.Transaction{
		Amount:           storedAmount,
		Type:             txType,
		CategoryID:       catID,
		Date:             dateStr,
		Note:             r.FormValue("note"),
		OriginalAmount:   origAmount,
		OriginalCurrency: origCurrency,
		ExchangeRate:     exRate,
	}, tagIDs)
	if err != nil {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Could not save transaction."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam(redirectTo, "msg", msg), http.StatusSeeOther)
}

// TransactionEditView holds view data for GET /transactions/{id}/edit.
type TransactionEditView struct {
	Transaction       db.Transaction
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	SelectedTags      map[int64]bool
	Currencies        []db.Currency
	InputAmount       string
	SelectedCurrency  string
	RedirectTo        string
}

// HandleEditTransaction renders GET /transactions/{id}/edit.
func (h *Handler) HandleEditTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.URL.Query().Get("redirect"), "/transactions")

	tr, err := h.store.GetTransaction(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Transaction not found."), http.StatusSeeOther)
			return
		}
		http.Error(w, "Failed to load transaction: "+err.Error(), http.StatusInternalServerError)
		return
	}

	expenseCats, err := h.store.ListCategories(ctx, db.TypeExpense)
	if err != nil {
		http.Error(w, "Failed to load expense categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	incomeCats, err := h.store.ListCategories(ctx, db.TypeIncome)
	if err != nil {
		http.Error(w, "Failed to load income categories: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags, err := h.store.ListTags(ctx)
	if err != nil {
		http.Error(w, "Failed to load tags: "+err.Error(), http.StatusInternalServerError)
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
			Transaction:       tr,
			ExpenseCategories: expenseCats,
			IncomeCategories:  incomeCats,
			Tags:              tags,
			SelectedTags:      selected,
			Currencies:        currencies,
			InputAmount:       inputAmount,
			SelectedCurrency:  selectedCurrency,
			RedirectTo:        redirectTo,
		},
	})
}

// HandleUpdateTransaction handles POST /transactions/{id}/update.
func (h *Handler) HandleUpdateTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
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

	amountCents, err := parseMoneyToCents(r.FormValue("amount"))
	if err != nil || amountCents <= 0 {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Please enter a valid positive amount."), http.StatusSeeOther)
		return
	}

	catID, err := strconv.ParseInt(r.FormValue("category_id"), 10, 64)
	if err != nil || catID <= 0 {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Please select a category."), http.StatusSeeOther)
		return
	}

	cat, err := h.store.GetCategory(r.Context(), catID)
	if err != nil {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Selected category does not exist."), http.StatusSeeOther)
		return
	}

	txType := strings.TrimSpace(r.FormValue("type"))
	if txType != db.TypeExpense && txType != db.TypeIncome {
		txType = cat.Type
	}
	if txType != cat.Type {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Selected category belongs to "+cat.Type+"s, not "+txType+"s."), http.StatusSeeOther)
		return
	}

	dateStr := strings.TrimSpace(r.FormValue("date"))
	if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Please enter a valid date (YYYY-MM-DD)."), http.StatusSeeOther)
		return
	}

	var tagIDs []int64
	for _, rawTag := range r.Form["tag_ids"] {
		if tid, err := strconv.ParseInt(rawTag, 10, 64); err == nil && tid > 0 {
			tagIDs = append(tagIDs, tid)
		}
	}

	inputCurCode := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if inputCurCode == "" {
		inputCurCode = db.BaseCurrencyCode
	}

	storedUpdateAmount := amountCents
	var origAmount int64
	var origCurrency string
	exRate := 1.0

	if inputCurCode != db.BaseCurrencyCode {
		converted, rate, _, convErr := h.fx.Convert(r.Context(), h.store, amountCents, inputCurCode, db.BaseCurrencyCode, dateStr)
		if convErr != nil {
			http.Redirect(w, r, appendQueryParam(editURL, "err", "Could not convert "+inputCurCode+" to "+db.BaseCurrencyCode+"."), http.StatusSeeOther)
			return
		}
		storedUpdateAmount = converted
		origAmount = amountCents
		origCurrency = inputCurCode
		exRate = rate
	}

	err = h.store.UpdateTransaction(r.Context(), db.Transaction{
		ID:               id,
		Amount:           storedUpdateAmount,
		Type:             txType,
		CategoryID:       catID,
		Date:             dateStr,
		Note:             r.FormValue("note"),
		OriginalAmount:   origAmount,
		OriginalCurrency: origCurrency,
		ExchangeRate:     exRate,
	}, tagIDs)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Transaction not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Could not update transaction."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam(redirectTo, "msg", "Transaction updated."), http.StatusSeeOther)
}

// HandleDeleteTransaction handles POST /transactions/{id}/delete.
func (h *Handler) HandleDeleteTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid transaction ID", http.StatusBadRequest)
		return
	}

	redirectTo := safeRedirectTarget(r.FormValue("redirect"), "/transactions")

	if err := h.store.DeleteTransaction(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Transaction not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Could not delete transaction."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam(redirectTo, "msg", "Transaction deleted."), http.StatusSeeOther)
}
