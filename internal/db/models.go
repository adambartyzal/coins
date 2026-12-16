package db

import (
	"errors"
	"time"
)

var (
	ErrNotFound           = errors.New("record not found")
	ErrCategoryInUse      = errors.New("category has existing transactions and cannot be deleted")
	ErrTagInUse           = errors.New("tag is assigned to existing transactions and cannot be deleted")
	ErrDuplicateTag       = errors.New("tag with this name already exists")
	ErrDuplicateCurrency  = errors.New("currency with this code already exists")
	ErrCurrencyInUse      = errors.New("active currency cannot be deleted")
	ErrDuplicateEmail     = errors.New("an account with this email already exists")
	ErrInvalidCredentials = errors.New("invalid email or password")
)

// User represents a registered user account.
type User struct {
	ID        int64
	Email     string
	CreatedAt time.Time
}

const (
	BaseCurrencyCode = "CZK"

	CurrencyPosBefore = "before"
	CurrencyPosAfter  = "after"
)

// Currency represents a display currency configured in settings.
type Currency struct {
	Code       string  // e.g. "CZK", "USD", "EUR"
	Symbol     string  // e.g. "Kč", "$", "€"
	Position   string  // "before" or "after"
	RateToBase float64 // fallback rate relative to base currency (CZK = 1.0)
}

const (
	TypeExpense  = "expense"
	TypeIncome   = "income"
	TypeTransfer = "transfer"

	FreqWeekly  = "weekly"
	FreqMonthly = "monthly"
	FreqYearly  = "yearly"
)

// RecurringRule represents a scheduled recurring income or expense template.
type RecurringRule struct {
	ID         int64
	Amount     int64  // minor units (cents), always positive
	Type       string // "expense" or "income"
	CategoryID int64
	Frequency  string // "weekly", "monthly", "yearly"
	NextDate   string // YYYY-MM-DD
	EndDate    string // optional YYYY-MM-DD, empty means no end
	Note       string
	Active     bool
	CreatedAt  time.Time

	// Joined fields for display
	CategoryName  string
	CategoryColor string
	CategoryIcon  string
	Tags          []Tag
}

// Category represents an expense or income category with an optional monthly budget.
type Category struct {
	ID            int64
	Name          string
	Type          string // "expense" or "income"
	Color         string // hex color code, e.g. "#e74c3c"
	Icon          string // emoji or short label, e.g. "🍔"
	MonthlyBudget int64  // minor units (cents); 0 means no limit
}

// Tag represents a label that can be attached to transactions.
type Tag struct {
	ID               int64
	Name             string
	TransactionCount int
}

// Transaction represents a single income or expense entry.
type Transaction struct {
	ID         int64
	Amount     int64  // minor units (cents) in base/active currency, always positive
	Type       string // "expense" or "income"
	CategoryID int64
	Date       string // YYYY-MM-DD
	Note       string
	CreatedAt  time.Time

	// Optional original currency details when entered in a foreign currency
	OriginalAmount   int64
	OriginalCurrency string
	ExchangeRate     float64

	// Joined fields for display
	CategoryName  string
	CategoryColor string
	CategoryIcon  string
	Tags          []Tag
}

// TransactionFilter specifies optional filters for listing transactions.
type TransactionFilter struct {
	CategoryID int64
	TagID      int64
	Month      string // YYYY-MM
	StartDate  string // YYYY-MM-DD
	EndDate    string // YYYY-MM-DD
	Type       string // "expense" or "income"
	Query      string // free-text search across note, category, tags, currency
}

// PeriodSummary holds aggregated income, expense, and net balance for a date range.
type PeriodSummary struct {
	TotalIncome  int64
	TotalExpense int64
	NetBalance   int64
}

// CategoryBreakdown represents a single slice of the expense donut chart.
type CategoryBreakdown struct {
	CategoryID    int64
	CategoryName  string
	CategoryColor string
	CategoryIcon  string
	Total         int64
	Percentage    float64
}

// TimeSeriesPoint represents a single bar in an expense bar chart.
type TimeSeriesPoint struct {
	Key   string // e.g., "2026-11-01" or "2026-11"
	Total int64
}

// CashflowPoint represents income and expense totals for a single time bucket.
type CashflowPoint struct {
	Key     string // e.g., "2026-11-01" or "2026-11"
	Income  int64
	Expense int64
}

// BudgetStatus tracks monthly spending progress against a category's monthly budget.
type BudgetStatus struct {
	CategoryID    int64
	CategoryName  string
	CategoryColor string
	CategoryIcon  string
	MonthlyBudget int64
	Spent         int64
	Percentage    float64
}
