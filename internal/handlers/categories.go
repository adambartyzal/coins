package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"coins/internal/db"
)

// CategoriesView holds view data for GET /categories.
type CategoriesView struct {
	ExpenseCategories  []db.Category
	IncomeCategories   []db.Category
	TransferCategories []db.Category
}

// HandleCategories renders GET /categories.
func (h *Handler) HandleCategories(w http.ResponseWriter, r *http.Request) {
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
	transferCats, err := h.store.ListCategories(ctx, db.TypeTransfer)
	if err != nil {
		http.Error(w, "Failed to load transfer categories: "+err.Error(), http.StatusInternalServerError)
		return
	}

	h.render(w, r, "categories.html", PageData{
		Title:     "Categories & Budgets",
		ActiveNav: "settings",
		Data: CategoriesView{
			ExpenseCategories:  expenseCats,
			IncomeCategories:   incomeCats,
			TransferCategories: transferCats,
		},
	})
}

// HandleCreateCategory handles POST /categories.
func (h *Handler) HandleCreateCategory(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Category name is required."), http.StatusSeeOther)
		return
	}

	catType := strings.TrimSpace(r.FormValue("type"))
	if !isValidType(catType) {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Category type must be expense, income, or transfer."), http.StatusSeeOther)
		return
	}

	color := strings.TrimSpace(r.FormValue("color"))
	if !isHexColor(color) {
		color = "#3498db"
	}

	budgetCents, err := parseMoneyToCents(r.FormValue("monthly_budget"))
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Invalid monthly budget amount."), http.StatusSeeOther)
		return
	}
	if catType != db.TypeExpense {
		budgetCents = 0
	} else if budgetCents > 0 {
		budgetCents = h.toBaseCents(r.Context(), budgetCents, todayISO())
	}

	_, err = h.store.CreateCategory(r.Context(), db.Category{
		Name:          name,
		Type:          catType,
		Color:         color,
		Icon:          strings.TrimSpace(r.FormValue("icon")),
		MonthlyBudget: budgetCents,
	})
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Could not create category."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/categories", "msg", "Category created."), http.StatusSeeOther)
}

// HandleUpdateCategory handles POST /categories/{id}/update.
func (h *Handler) HandleUpdateCategory(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid category ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	existing, err := h.store.GetCategory(r.Context(), id)
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Category not found."), http.StatusSeeOther)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Category name cannot be empty."), http.StatusSeeOther)
		return
	}

	color := strings.TrimSpace(r.FormValue("color"))
	if !isHexColor(color) {
		color = existing.Color
	}

	budgetCents, err := parseMoneyToCents(r.FormValue("monthly_budget"))
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Invalid monthly budget amount."), http.StatusSeeOther)
		return
	}
	if existing.Type != db.TypeExpense {
		budgetCents = 0
	} else if budgetCents > 0 {
		budgetCents = h.toBaseCents(r.Context(), budgetCents, todayISO())
	}

	err = h.store.UpdateCategory(r.Context(), db.Category{
		ID:            id,
		Name:          name,
		Color:         color,
		Icon:          strings.TrimSpace(r.FormValue("icon")),
		MonthlyBudget: budgetCents,
	})
	if err != nil {
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Could not update category."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/categories", "msg", "Category updated."), http.StatusSeeOther)
}

// HandleDeleteCategory handles POST /categories/{id}/delete.
func (h *Handler) HandleDeleteCategory(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid category ID", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteCategory(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrCategoryInUse) {
			http.Redirect(w, r, appendQueryParam("/categories", "err", "Cannot delete category: it still has existing transactions."), http.StatusSeeOther)
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/categories", "err", "Category not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/categories", "err", "Could not delete category."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/categories", "msg", "Category deleted."), http.StatusSeeOther)
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, ch := range s[1:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}
