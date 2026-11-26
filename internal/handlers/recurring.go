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

// RecurringView holds view data for GET /recurring.
type RecurringView struct {
	Rules             []db.RecurringRule
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	Today             string
}

// HandleRecurring renders GET /recurring.
func (h *Handler) HandleRecurring(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	_, _ = h.store.ProcessDueRecurring(ctx, todayISO())

	rules, err := h.store.ListRecurringRules(ctx)
	if err != nil {
		http.Error(w, "Failed to load recurring rules: "+err.Error(), http.StatusInternalServerError)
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

	h.render(w, r, "recurring.html", PageData{
		Title:     "Recurring",
		ActiveNav: "recurring",
		Data: RecurringView{
			Rules:             rules,
			ExpenseCategories: expenseCats,
			IncomeCategories:  incomeCats,
			Tags:              tags,
			Today:             todayISO(),
		},
	})
}

// HandleCreateRecurring handles POST /recurring.
func (h *Handler) HandleCreateRecurring(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	amountCents, err := parseMoneyToCents(r.FormValue("amount"))
	if err != nil || amountCents <= 0 {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Please enter a valid positive amount."), http.StatusSeeOther)
		return
	}

	catID, err := strconv.ParseInt(r.FormValue("category_id"), 10, 64)
	if err != nil || catID <= 0 {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Please select a category."), http.StatusSeeOther)
		return
	}

	cat, err := h.store.GetCategory(r.Context(), catID)
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Selected category does not exist."), http.StatusSeeOther)
		return
	}

	txType := strings.TrimSpace(r.FormValue("type"))
	if txType != db.TypeExpense && txType != db.TypeIncome {
		txType = cat.Type
	}
	if txType != cat.Type {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Selected category belongs to "+cat.Type+"s, not "+txType+"s."), http.StatusSeeOther)
		return
	}

	freq := strings.TrimSpace(r.FormValue("frequency"))
	if freq != db.FreqWeekly && freq != db.FreqMonthly && freq != db.FreqYearly {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Please select a valid frequency."), http.StatusSeeOther)
		return
	}

	nextDate := strings.TrimSpace(r.FormValue("next_date"))
	if nextDate == "" {
		nextDate = todayISO()
	}
	if _, err := time.Parse("2006-01-02", nextDate); err != nil {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Please enter a valid start date (YYYY-MM-DD)."), http.StatusSeeOther)
		return
	}

	endDate := strings.TrimSpace(r.FormValue("end_date"))
	if endDate != "" {
		if _, err := time.Parse("2006-01-02", endDate); err != nil {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "Please enter a valid end date (YYYY-MM-DD)."), http.StatusSeeOther)
			return
		}
		if endDate < nextDate {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "End date cannot be earlier than the start date."), http.StatusSeeOther)
			return
		}
	}

	var tagIDs []int64
	for _, rawTag := range r.Form["tag_ids"] {
		if id, err := strconv.ParseInt(rawTag, 10, 64); err == nil && id > 0 {
			tagIDs = append(tagIDs, id)
		}
	}

	storedAmount := h.toBaseCents(r.Context(), amountCents, nextDate)

	_, err = h.store.CreateRecurringRule(r.Context(), db.RecurringRule{
		Amount:     storedAmount,
		Type:       txType,
		CategoryID: catID,
		Frequency:  freq,
		NextDate:   nextDate,
		EndDate:    endDate,
		Note:       r.FormValue("note"),
		Active:     true,
	}, tagIDs)
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Could not create recurring rule."), http.StatusSeeOther)
		return
	}

	generated, _ := h.store.ProcessDueRecurring(r.Context(), todayISO())
	msg := "Recurring rule added."
	if generated > 0 {
		msg = fmt.Sprintf("Recurring rule added (%d due transaction(s) recorded).", generated)
	}
	http.Redirect(w, r, appendQueryParam("/recurring", "msg", msg), http.StatusSeeOther)
}

// RecurringEditView holds view data for GET /recurring/{id}/edit.
type RecurringEditView struct {
	Rule              db.RecurringRule
	ExpenseCategories []db.Category
	IncomeCategories  []db.Category
	Tags              []db.Tag
	SelectedTags      map[int64]bool
}

// HandleEditRecurring renders GET /recurring/{id}/edit.
func (h *Handler) HandleEditRecurring(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	rule, err := h.store.GetRecurringRule(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "Recurring rule not found."), http.StatusSeeOther)
			return
		}
		http.Error(w, "Failed to load recurring rule: "+err.Error(), http.StatusInternalServerError)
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

	selected := make(map[int64]bool, len(rule.Tags))
	for _, t := range rule.Tags {
		selected[t.ID] = true
	}

	h.render(w, r, "recurring_edit.html", PageData{
		Title:     "Edit Recurring Rule",
		ActiveNav: "recurring",
		Data: RecurringEditView{
			Rule:              rule,
			ExpenseCategories: expenseCats,
			IncomeCategories:  incomeCats,
			Tags:              tags,
			SelectedTags:      selected,
		},
	})
}

// HandleUpdateRecurring handles POST /recurring/{id}/update.
func (h *Handler) HandleUpdateRecurring(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	editURL := "/recurring/" + strconv.FormatInt(id, 10) + "/edit"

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

	freq := strings.TrimSpace(r.FormValue("frequency"))
	if freq != db.FreqWeekly && freq != db.FreqMonthly && freq != db.FreqYearly {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Please select a valid frequency."), http.StatusSeeOther)
		return
	}

	nextDate := strings.TrimSpace(r.FormValue("next_date"))
	if _, err := time.Parse("2006-01-02", nextDate); err != nil {
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Please enter a valid next date (YYYY-MM-DD)."), http.StatusSeeOther)
		return
	}

	endDate := strings.TrimSpace(r.FormValue("end_date"))
	if endDate != "" {
		if _, err := time.Parse("2006-01-02", endDate); err != nil {
			http.Redirect(w, r, appendQueryParam(editURL, "err", "Please enter a valid end date (YYYY-MM-DD)."), http.StatusSeeOther)
			return
		}
		if endDate < nextDate {
			http.Redirect(w, r, appendQueryParam(editURL, "err", "End date cannot be earlier than the next date."), http.StatusSeeOther)
			return
		}
	}

	var tagIDs []int64
	for _, rawTag := range r.Form["tag_ids"] {
		if tid, err := strconv.ParseInt(rawTag, 10, 64); err == nil && tid > 0 {
			tagIDs = append(tagIDs, tid)
		}
	}

	active := r.FormValue("active") == "1"
	storedAmount := h.toBaseCents(r.Context(), amountCents, nextDate)

	err = h.store.UpdateRecurringRule(r.Context(), db.RecurringRule{
		ID:         id,
		Amount:     storedAmount,
		Type:       txType,
		CategoryID: catID,
		Frequency:  freq,
		NextDate:   nextDate,
		EndDate:    endDate,
		Note:       r.FormValue("note"),
		Active:     active,
	}, tagIDs)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "Recurring rule not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam(editURL, "err", "Could not update recurring rule."), http.StatusSeeOther)
		return
	}

	_, _ = h.store.ProcessDueRecurring(r.Context(), todayISO())
	http.Redirect(w, r, appendQueryParam("/recurring", "msg", "Recurring rule updated."), http.StatusSeeOther)
}

// HandleToggleRecurring handles POST /recurring/{id}/toggle.
func (h *Handler) HandleToggleRecurring(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	if err := h.store.ToggleRecurringRule(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "Recurring rule not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Could not update recurring rule."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/recurring", "msg", "Recurring rule updated."), http.StatusSeeOther)
}

// HandleDeleteRecurring handles POST /recurring/{id}/delete.
func (h *Handler) HandleDeleteRecurring(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteRecurringRule(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/recurring", "err", "Recurring rule not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/recurring", "err", "Could not delete recurring rule."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/recurring", "msg", "Recurring rule deleted."), http.StatusSeeOther)
}
