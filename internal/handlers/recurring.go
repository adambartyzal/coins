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
	Rules              []db.RecurringRule
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
	Tags               []db.Tag
	Assets             []db.Asset
	Today              string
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
	opts, err := h.loadFormOptions(ctx)
	if err != nil {
		http.Error(w, "Failed to load form options: "+err.Error(), http.StatusInternalServerError)
		return
	}
	assets, _ := h.store.ListAssets(ctx)

	h.render(w, r, "recurring.html", PageData{
		Title:     "Recurring",
		ActiveNav: "settings",
		Data: RecurringView{
			Rules:              rules,
			ExpenseCategories:  opts.ExpenseCategories,
			IncomeCategories:   opts.IncomeCategories,
			TransferCategories: opts.TransferCategories,
			Tags:               opts.Tags,
			Assets:             assets,
			Today:              todayISO(),
		},
	})
}

// HandleCreateRecurring handles POST /recurring.
func (h *Handler) HandleCreateRecurring(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	rule, tagIDs, errMsg := h.parseRecurringForm(r, true)
	if errMsg != "" {
		redirectErr(w, r, "/recurring", errMsg)
		return
	}
	rule.Active = true

	if _, err := h.store.CreateRecurringRule(r.Context(), rule, tagIDs); err != nil {
		redirectErr(w, r, "/recurring", "Could not create recurring rule.")
		return
	}

	generated, _ := h.store.ProcessDueRecurring(r.Context(), todayISO())
	msg := "Recurring rule added."
	if generated > 0 {
		msg = fmt.Sprintf("Recurring rule added (%d due transaction(s) recorded).", generated)
	}
	redirectMsg(w, r, "/recurring", msg)
}

// RecurringEditView holds view data for GET /recurring/{id}/edit.
type RecurringEditView struct {
	Rule               db.RecurringRule
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
	Tags               []db.Tag
	Assets             []db.Asset
	SelectedTags       map[int64]bool
}

// HandleEditRecurring renders GET /recurring/{id}/edit.
func (h *Handler) HandleEditRecurring(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	rule, err := h.store.GetRecurringRule(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, "/recurring", "Recurring rule not found.")
			return
		}
		http.Error(w, "Failed to load recurring rule: "+err.Error(), http.StatusInternalServerError)
		return
	}

	opts, err := h.loadFormOptions(ctx)
	if err != nil {
		http.Error(w, "Failed to load form options: "+err.Error(), http.StatusInternalServerError)
		return
	}

	selected := make(map[int64]bool, len(rule.Tags))
	for _, t := range rule.Tags {
		selected[t.ID] = true
	}
	assets, _ := h.store.ListAssets(ctx)

	h.render(w, r, "recurring_edit.html", PageData{
		Title:     "Edit Recurring Rule",
		ActiveNav: "settings",
		Data: RecurringEditView{
			Rule:               rule,
			ExpenseCategories:  opts.ExpenseCategories,
			IncomeCategories:   opts.IncomeCategories,
			TransferCategories: opts.TransferCategories,
			Tags:               opts.Tags,
			Assets:             assets,
			SelectedTags:       selected,
		},
	})
}

// HandleUpdateRecurring handles POST /recurring/{id}/update.
func (h *Handler) HandleUpdateRecurring(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	editURL := "/recurring/" + strconv.FormatInt(id, 10) + "/edit"

	rule, tagIDs, errMsg := h.parseRecurringForm(r, false)
	if errMsg != "" {
		redirectErr(w, r, editURL, errMsg)
		return
	}
	rule.ID = id
	rule.Active = r.FormValue("active") == "1"

	if err := h.store.UpdateRecurringRule(r.Context(), rule, tagIDs); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, "/recurring", "Recurring rule not found.")
			return
		}
		redirectErr(w, r, editURL, "Could not update recurring rule.")
		return
	}

	_, _ = h.store.ProcessDueRecurring(r.Context(), todayISO())
	redirectMsg(w, r, "/recurring", "Recurring rule updated.")
}

// HandleDeleteRecurring handles POST /recurring/{id}/delete.
func (h *Handler) HandleDeleteRecurring(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid rule ID", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteRecurringRule(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, "/recurring", "Recurring rule not found.")
			return
		}
		redirectErr(w, r, "/recurring", "Could not delete recurring rule.")
		return
	}

	redirectMsg(w, r, "/recurring", "Recurring rule deleted.")
}

func (h *Handler) parseRecurringForm(r *http.Request, allowEmptyNextDate bool) (db.RecurringRule, []int64, string) {
	amountCents, err := parseMoneyToCents(r.FormValue("amount"))
	if err != nil || amountCents <= 0 {
		return db.RecurringRule{}, nil, "Please enter a valid positive amount."
	}

	txType := strings.TrimSpace(r.FormValue("type"))
	cat, catErr := h.resolveCategory(r.Context(), r, txType)
	if catErr != "" {
		return db.RecurringRule{}, nil, catErr
	}
	if !isValidType(txType) {
		txType = cat.Type
	}
	catID := cat.ID

	freq := strings.TrimSpace(r.FormValue("frequency"))
	if freq != db.FreqWeekly && freq != db.FreqMonthly && freq != db.FreqYearly {
		return db.RecurringRule{}, nil, "Please select a valid frequency."
	}

	nextDate := strings.TrimSpace(r.FormValue("next_date"))
	if nextDate == "" && allowEmptyNextDate {
		nextDate = todayISO()
	}
	if _, err := time.Parse("2006-01-02", nextDate); err != nil {
		return db.RecurringRule{}, nil, "Please enter a valid date (YYYY-MM-DD)."
	}

	endDate := strings.TrimSpace(r.FormValue("end_date"))
	if endDate != "" {
		if _, err := time.Parse("2006-01-02", endDate); err != nil {
			return db.RecurringRule{}, nil, "Please enter a valid end date (YYYY-MM-DD)."
		}
		if endDate < nextDate {
			return db.RecurringRule{}, nil, "End date cannot be earlier than the start date."
		}
	}

	var assetID int64
	if txType == db.TypeTransfer {
		if rawID := strings.TrimSpace(r.FormValue("asset_id")); rawID != "" {
			if id, err := strconv.ParseInt(rawID, 10, 64); err == nil && id > 0 {
				assetID = id
			}
		}
		if assetID == 0 && allowEmptyNextDate && strings.TrimSpace(r.FormValue("note")) != "" {
			if matched, ok, err := h.store.MatchAssetByNote(r.Context(), r.FormValue("note")); err == nil && ok {
				assetID = matched.ID
			}
		}
	}

	return db.RecurringRule{
		Amount:     h.toBaseCents(r.Context(), amountCents, nextDate),
		Type:       txType,
		CategoryID: catID,
		Frequency:  freq,
		NextDate:   nextDate,
		EndDate:    endDate,
		Note:       r.FormValue("note"),
		AssetID:    assetID,
	}, parseTagIDs(r.Form["tag_ids"]), ""
}
