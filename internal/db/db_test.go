package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenMigratesAndSeedsIdempotently(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "coins.db")

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}

	ctx := context.Background()
	cats, err := store.ListCategories(ctx, "")
	if err != nil {
		t.Fatalf("ListCategories() failed: %v", err)
	}
	if len(cats) != 10 {
		t.Fatalf("expected 10 seeded categories, got %d", len(cats))
	}

	tags, err := store.ListTags(ctx)
	if err != nil {
		t.Fatalf("ListTags() failed: %v", err)
	}
	if len(tags) != 6 {
		t.Fatalf("expected 6 seeded tags, got %d", len(tags))
	}

	txs, err := store.ListTransactions(ctx, TransactionFilter{})
	if err != nil {
		t.Fatalf("ListTransactions() failed: %v", err)
	}
	if len(txs) == 0 {
		t.Fatalf("expected seeded sample transactions, got 0")
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	// Re-open the same file and verify seed does not duplicate records.
	store2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("second Open() failed: %v", err)
	}
	defer store2.Close()

	cats2, err := store2.ListCategories(ctx, "")
	if err != nil {
		t.Fatalf("second ListCategories() failed: %v", err)
	}
	if len(cats2) != len(cats) {
		t.Fatalf("expected %d categories on re-open, got %d", len(cats), len(cats2))
	}

	txs2, err := store2.ListTransactions(ctx, TransactionFilter{})
	if err != nil {
		t.Fatalf("second ListTransactions() failed: %v", err)
	}
	if len(txs2) != len(txs) {
		t.Fatalf("expected %d transactions on re-open, got %d", len(txs), len(txs2))
	}
}

func TestCategoriesCRUDAndDeleteProtection(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Create a new category
	catID, err := store.CreateCategory(ctx, Category{
		Name:          "Coffee",
		Type:          TypeExpense,
		Color:         "#6f4e37",
		Icon:          "☕",
		MonthlyBudget: 5000,
	})
	if err != nil {
		t.Fatalf("CreateCategory() failed: %v", err)
	}

	got, err := store.GetCategory(ctx, catID)
	if err != nil {
		t.Fatalf("GetCategory() failed: %v", err)
	}
	if got.Name != "Coffee" || got.MonthlyBudget != 5000 {
		t.Fatalf("unexpected category: %+v", got)
	}

	// Update it
	got.Name = "Specialty Coffee"
	got.MonthlyBudget = 8000
	if err := store.UpdateCategory(ctx, got); err != nil {
		t.Fatalf("UpdateCategory() failed: %v", err)
	}

	// Add a transaction referencing it -> delete must fail with ErrCategoryInUse
	txID, err := store.CreateTransaction(ctx, Transaction{
		Amount:     450,
		Type:       TypeExpense,
		CategoryID: catID,
		Date:       "2026-11-15",
		Note:       "Flat white",
	}, nil)
	if err != nil {
		t.Fatalf("CreateTransaction() failed: %v", err)
	}

	if err := store.DeleteCategory(ctx, catID); !errors.Is(err, ErrCategoryInUse) {
		t.Fatalf("expected ErrCategoryInUse, got %v", err)
	}

	// Delete the transaction, then deleting the category should succeed
	if err := store.DeleteTransaction(ctx, txID); err != nil {
		t.Fatalf("DeleteTransaction() failed: %v", err)
	}
	if err := store.DeleteCategory(ctx, catID); err != nil {
		t.Fatalf("DeleteCategory() after removing tx failed: %v", err)
	}
}

func TestTagsCRUDAndDeleteProtection(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	tagID, err := store.CreateTag(ctx, "travel")
	if err != nil {
		t.Fatalf("CreateTag() failed: %v", err)
	}

	// Duplicate tag name should return ErrDuplicateTag
	if _, err := store.CreateTag(ctx, "travel"); !errors.Is(err, ErrDuplicateTag) {
		t.Fatalf("expected ErrDuplicateTag, got %v", err)
	}

	cats, err := store.ListCategories(ctx, TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories() failed: %v", err)
	}

	txID, err := store.CreateTransaction(ctx, Transaction{
		Amount:     12000,
		Type:       TypeExpense,
		CategoryID: cats[0].ID,
		Date:       "2026-11-10",
		Note:       "Flight seat upgrade",
	}, []int64{tagID})
	if err != nil {
		t.Fatalf("CreateTransaction() failed: %v", err)
	}

	// Tag is in use -> DeleteTag must fail
	if err := store.DeleteTag(ctx, tagID); !errors.Is(err, ErrTagInUse) {
		t.Fatalf("expected ErrTagInUse, got %v", err)
	}

	// Filter transactions by tag
	filtered, err := store.ListTransactions(ctx, TransactionFilter{TagID: tagID})
	if err != nil {
		t.Fatalf("ListTransactions(TagID) failed: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ID != txID || len(filtered[0].Tags) != 1 {
		t.Fatalf("unexpected filtered transactions: %+v", filtered)
	}

	// Deleting transaction cascades transaction_tags, allowing tag deletion
	if err := store.DeleteTransaction(ctx, txID); err != nil {
		t.Fatalf("DeleteTransaction() failed: %v", err)
	}
	if err := store.DeleteTag(ctx, tagID); err != nil {
		t.Fatalf("DeleteTag() failed after tx delete: %v", err)
	}
}

func TestGetAndUpdateTransaction(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	cats, err := store.ListCategories(ctx, TypeExpense)
	if err != nil || len(cats) < 2 {
		t.Fatalf("expected at least 2 expense categories, got %v", err)
	}
	tags, err := store.ListTags(ctx)
	if err != nil || len(tags) < 2 {
		t.Fatalf("expected at least 2 tags, got %v", err)
	}

	txID, err := store.CreateTransaction(ctx, Transaction{
		Amount:     1500,
		Type:       TypeExpense,
		CategoryID: cats[0].ID,
		Date:       "2026-11-20",
		Note:       "Initial note",
	}, []int64{tags[0].ID})
	if err != nil {
		t.Fatalf("CreateTransaction() failed: %v", err)
	}

	err = store.UpdateTransaction(ctx, Transaction{
		ID:         txID,
		Amount:     2750,
		Type:       TypeExpense,
		CategoryID: cats[1].ID,
		Date:       "2026-11-21",
		Note:       "Updated note",
	}, []int64{tags[1].ID})
	if err != nil {
		t.Fatalf("UpdateTransaction() failed: %v", err)
	}

	got, err := store.GetTransaction(ctx, txID)
	if err != nil {
		t.Fatalf("GetTransaction() failed: %v", err)
	}
	if got.Amount != 2750 || got.CategoryID != cats[1].ID || got.Date != "2026-11-21" || got.Note != "Updated note" {
		t.Fatalf("unexpected updated transaction: %+v", got)
	}
	if len(got.Tags) != 1 || got.Tags[0].ID != tags[1].ID {
		t.Fatalf("expected replaced tag %d, got %+v", tags[1].ID, got.Tags)
	}
}

func TestAggregationsAndBudgets(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now()
	month := now.Format("2006-01")
	start := month + "-01"
	end := month + "-31"

	summary, err := store.GetPeriodSummary(ctx, start, end)
	if err != nil {
		t.Fatalf("GetPeriodSummary() failed: %v", err)
	}
	if summary.TotalIncome <= 0 || summary.TotalExpense <= 0 {
		t.Fatalf("expected positive seeded income and expense for %s, got %+v", month, summary)
	}
	if summary.NetBalance != summary.TotalIncome-summary.TotalExpense {
		t.Fatalf("unexpected NetBalance: %+v", summary)
	}

	breakdown, err := store.GetExpenseBreakdownByCategory(ctx, start, end)
	if err != nil {
		t.Fatalf("GetExpenseBreakdownByCategory() failed: %v", err)
	}
	if len(breakdown) == 0 {
		t.Fatalf("expected non-empty category breakdown for %s", month)
	}
	var pctSum float64
	for _, b := range breakdown {
		pctSum += b.Percentage
	}
	if pctSum < 99.9 || pctSum > 100.1 {
		t.Fatalf("expected breakdown percentages to sum to ~100, got %.2f", pctSum)
	}

	daily, err := store.GetExpensesByDay(ctx, start, end)
	if err != nil {
		t.Fatalf("GetExpensesByDay() failed: %v", err)
	}
	if len(daily) == 0 {
		t.Fatalf("expected non-empty daily expenses for %s", month)
	}

	sixMonthsAgo := now.AddDate(0, -6, 0).Format("2006-01-02")
	monthly, err := store.GetExpensesByMonth(ctx, sixMonthsAgo, end)
	if err != nil {
		t.Fatalf("GetExpensesByMonth() failed: %v", err)
	}
	if len(monthly) < 5 {
		t.Fatalf("expected at least 5 months of seeded expense data, got %d", len(monthly))
	}

	budgets, err := store.GetBudgetStatuses(ctx, month)
	if err != nil {
		t.Fatalf("GetBudgetStatuses() failed: %v", err)
	}
	if len(budgets) != 6 {
		t.Fatalf("expected 6 categories with monthly budgets, got %d", len(budgets))
	}
}

func TestRecurringRulesProcessingAndMonthEndClamping(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	cats, err := store.ListCategories(ctx, TypeExpense)
	if err != nil || len(cats) == 0 {
		t.Fatalf("ListCategories failed: %v", err)
	}
	tags, err := store.ListTags(ctx)
	if err != nil || len(tags) == 0 {
		t.Fatalf("ListTags failed: %v", err)
	}

	// Create a monthly rule starting Jan 31, 2026 with end date Mar 15, 2026
	ruleID, err := store.CreateRecurringRule(ctx, RecurringRule{
		Amount:     1999,
		Type:       TypeExpense,
		CategoryID: cats[0].ID,
		Frequency:  FreqMonthly,
		NextDate:   "2026-01-31",
		EndDate:    "2026-03-15",
		Note:       "Cloud storage",
		Active:     true,
	}, []int64{tags[0].ID})
	if err != nil {
		t.Fatalf("CreateRecurringRule failed: %v", err)
	}

	// Process as of 2026-03-20 -> should create Jan 31 and Feb 28, then auto-deactivate (next Mar 28 > end_date Mar 15)
	created, err := store.ProcessDueRecurring(ctx, "2026-03-20")
	if err != nil {
		t.Fatalf("ProcessDueRecurring failed: %v", err)
	}
	if created != 2 {
		t.Fatalf("expected 2 generated transactions, got %d", created)
	}

	// Running again should be idempotent (0 new)
	createdAgain, err := store.ProcessDueRecurring(ctx, "2026-03-20")
	if err != nil {
		t.Fatalf("second ProcessDueRecurring failed: %v", err)
	}
	if createdAgain != 0 {
		t.Fatalf("expected 0 on second run, got %d", createdAgain)
	}

	rules, err := store.ListRecurringRules(ctx)
	if err != nil || len(rules) != 1 {
		t.Fatalf("ListRecurringRules failed: %v (len=%d)", err, len(rules))
	}
	if rules[0].Active {
		t.Fatalf("expected rule to auto-deactivate after passing end_date")
	}
	if rules[0].NextDate != "2026-03-28" {
		t.Fatalf("expected next_date 2026-03-28, got %s", rules[0].NextDate)
	}

	// Toggle back to active, then delete
	if err := store.ToggleRecurringRule(ctx, ruleID); err != nil {
		t.Fatalf("ToggleRecurringRule failed: %v", err)
	}
	if err := store.DeleteRecurringRule(ctx, ruleID); err != nil {
		t.Fatalf("DeleteRecurringRule failed: %v", err)
	}
}

func TestCurrenciesAndSettingsCRUD(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Default currency should be CZK
	active, err := store.GetActiveCurrency(ctx)
	if err != nil {
		t.Fatalf("GetActiveCurrency failed: %v", err)
	}
	if active.Code != "CZK" || active.Symbol != "Kč" {
		t.Fatalf("expected default CZK (Kč), got %+v", active)
	}

	// Default seeded currencies: CZK, EUR, USD
	list, err := store.ListCurrencies(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("expected 3 default currencies, got %d (err=%v)", len(list), err)
	}

	// Cannot delete active currency
	if err := store.DeleteCurrency(ctx, "CZK"); !errors.Is(err, ErrCurrencyInUse) {
		t.Fatalf("expected ErrCurrencyInUse deleting CZK, got %v", err)
	}

	// Add custom currency GBP, switch to it, then delete USD
	if err := store.CreateCurrency(ctx, Currency{Code: "gbp", Symbol: "£", Position: CurrencyPosBefore}); err != nil {
		t.Fatalf("CreateCurrency(GBP) failed: %v", err)
	}
	if err := store.CreateCurrency(ctx, Currency{Code: "GBP", Symbol: "£", Position: CurrencyPosBefore}); !errors.Is(err, ErrDuplicateCurrency) {
		t.Fatalf("expected ErrDuplicateCurrency, got %v", err)
	}

	switched, err := store.SetActiveCurrency(ctx, "GBP")
	if err != nil || switched.Code != "GBP" {
		t.Fatalf("SetActiveCurrency(GBP) failed: %+v, err=%v", switched, err)
	}
	if err := store.DeleteCurrency(ctx, "USD"); err != nil {
		t.Fatalf("DeleteCurrency(USD) failed: %v", err)
	}
}
