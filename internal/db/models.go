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

// APIToken represents a revocable bearer token for external integrations (e.g. iOS Shortcuts).
type APIToken struct {
	ID          int64
	UserID      int64
	Name        string
	TokenPrefix string
	LastUsedAt  *time.Time
	CreatedAt   time.Time
}

// ShortcutSettings holds per-user defaults for Apple Pay / iOS Shortcut imports.
type ShortcutSettings struct {
	DefaultCategoryID int64
	DefaultTagID      int64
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

	AssetKindETF    = "etf"
	AssetKindCrypto = "crypto"
	AssetKindManual = "manual"
	AssetKindCash   = "cash"
)

// Asset represents an investment or savings account tracked in the portfolio.
type Asset struct {
	ID              int64
	UserID          int64
	Name            string
	Kind            string  // "etf", "crypto", "manual"
	Ticker          string  // Yahoo Finance ticker e.g. "PRAE.DE", "BTC-USD"
	Currency        string  // e.g. "EUR", "USD", "CZK"
	Color           string  // hex color for charts
	Icon            string  // emoji
	MatchKeywords   string  // comma-separated note keywords for auto-matching transfers
	InitialUnits    float64 // starting unit count (for etf/crypto)
	InitialInvested int64   // starting invested amount in base currency cents (CZK)
	InitialDate     string  // optional YYYY-MM-DD starting date
	ManualValue     int64   // current value in base currency cents (for manual assets)
	LastPrice       float64 // cached price per unit in Asset.Currency
	LastPriceAt     *time.Time
	CreatedAt       time.Time
}

// AssetPricePoint represents a single historical price (or manual value) on a YYYY-MM-DD date.
type AssetPricePoint struct {
	AssetID int64
	Date    string
	Price   float64
}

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
	AssetID    int64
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

	// Optional link to an investment/savings asset (used for Transfer transactions)
	AssetID    int64
	AssetUnits float64
	AssetName  string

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
