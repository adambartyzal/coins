package handlers

import (
	"errors"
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

// TransactionsView holds view data for GET /transactions.
type TransactionsView struct {
	Groups            []TransactionDateGroup
	Categories        []db.Category
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	FilterCategoryID  int64
	FilterTagID       int64
	FilterMonth       string
	Today             string
	TotalCount        int
}

// HandleTransactions renders GET /transactions with optional filtering by category, tag, and month.
func (h *Handler) HandleTransactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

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
			FilterCategoryID:  filter.CategoryID,
			FilterTagID:       filter.TagID,
			FilterMonth:       filter.Month,
			Today:             todayISO(),
			TotalCount:        len(txs),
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

	_, err = h.store.CreateTransaction(r.Context(), db.Transaction{
		Amount:     amountCents,
		Type:       txType,
		CategoryID: catID,
		Date:       dateStr,
		Note:       r.FormValue("note"),
	}, tagIDs)
	if err != nil {
		http.Redirect(w, r, appendQueryParam(redirectTo, "err", "Could not save transaction."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam(redirectTo, "msg", "Transaction added."), http.StatusSeeOther)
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
