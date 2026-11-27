package handlers

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"coins/internal/db"
)

// OverviewView holds all server-rendered view data for the Overview page (/).
type OverviewView struct {
	Period      string // "week", "month", "year"
	PeriodLabel string // e.g. "November 2026"
	PrevURL     string
	NextURL     string
	TodayURL    string
	WeekURL     string
	MonthURL    string
	YearURL     string
	CurrentURL  string
	Today       string

	Summary db.PeriodSummary

	// Donut chart
	Breakdown     []BreakdownItem
	DonutGradient template.CSS

	// Bar chart
	BarChartTitle string
	Bars          []BarItem
	BarMaxAmount  int64
	BarCompact    bool // true when rendering 28-31 daily bars in month view

	// Monthly budgets
	BudgetMonthLabel string
	Budgets          []BudgetItem
}

// BreakdownItem wraps a CategoryBreakdown with a drill-down link to filtered transactions.
type BreakdownItem struct {
	db.CategoryBreakdown
	TransactionsURL string
}

// BarItem represents a paired Income + Expense bar column in the zero-JS Flexbox bar chart.
type BarItem struct {
	Label    string
	SubLabel string

	Income              int64
	FormattedIncome     string
	IncomeHeightPercent float64
	HasIncome           bool
	IncomeTooltip       string

	Expense              int64
	FormattedExpense     string
	ExpenseHeightPercent float64
	HasExpense           bool
	ExpenseTooltip       string
}

// BudgetItem is the view model for a single category monthly budget progress row.
type BudgetItem struct {
	db.BudgetStatus
	BarPercent float64 // clamped to 0..100 for CSS width
	Status     string  // "ok" (<80%), "warn" (80-100%), "over" (>100%)
	Remaining  int64   // positive = left, negative = over
}

// HandleOverview renders GET / with period filtering, summary cards,
// pure-CSS donut chart, Flexbox bar chart, monthly budgets, and quick entry form.
func (h *Handler) HandleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	_, _ = h.store.ProcessDueRecurring(ctx, today.Format("2006-01-02"))

	period := r.URL.Query().Get("period")
	if period != "week" && period != "month" && period != "year" {
		period = "month"
	}
	rawDate := strings.TrimSpace(r.URL.Query().Get("date"))

	anchor, startDate, endDate, periodLabel, prevDate, nextDate, budgetMonth := resolvePeriod(period, rawDate, today)

	summary, err := h.store.GetPeriodSummary(ctx, startDate, endDate)
	if err != nil {
		http.Error(w, "Failed to load summary: "+err.Error(), http.StatusInternalServerError)
		return
	}

	rawBreakdown, err := h.store.GetExpenseBreakdownByCategory(ctx, startDate, endDate)
	if err != nil {
		http.Error(w, "Failed to load expense breakdown: "+err.Error(), http.StatusInternalServerError)
		return
	}
	breakdown := make([]BreakdownItem, 0, len(rawBreakdown))
	for _, b := range rawBreakdown {
		var txURL string
		if period == "month" {
			txURL = fmt.Sprintf("/transactions?category=%d&month=%s", b.CategoryID, anchor.Format("2006-01"))
		} else {
			txURL = fmt.Sprintf("/transactions?category=%d&from=%s&to=%s", b.CategoryID, startDate, endDate)
		}
		breakdown = append(breakdown, BreakdownItem{
			CategoryBreakdown: b,
			TransactionsURL:   txURL,
		})
	}

	bars, barTitle, barMax, barCompact, err := h.buildBarChart(r, period, anchor, startDate, endDate)
	if err != nil {
		http.Error(w, "Failed to load bar chart: "+err.Error(), http.StatusInternalServerError)
		return
	}

	rawBudgets, err := h.store.GetBudgetStatuses(ctx, budgetMonth)
	if err != nil {
		http.Error(w, "Failed to load budgets: "+err.Error(), http.StatusInternalServerError)
		return
	}
	budgets := make([]BudgetItem, 0, len(rawBudgets))
	for _, b := range rawBudgets {
		barPct := b.Percentage
		if barPct > 100 {
			barPct = 100
		}
		status := "ok"
		if b.Percentage > 100 {
			status = "over"
		} else if b.Percentage >= 80 {
			status = "warn"
		}
		budgets = append(budgets, BudgetItem{
			BudgetStatus: b,
			BarPercent:   barPct,
			Status:       status,
			Remaining:    b.MonthlyBudget - b.Spent,
		})
	}

	budgetMonthTime, _ := time.Parse("2006-01", budgetMonth)
	budgetMonthLabel := budgetMonth
	if !budgetMonthTime.IsZero() {
		budgetMonthLabel = budgetMonthTime.Format("January 2006")
	}

	currentDateParam := formatDateParam(period, anchor)
	view := OverviewView{
		Period:           period,
		PeriodLabel:      periodLabel,
		PrevURL:          fmt.Sprintf("/?period=%s&date=%s", period, prevDate),
		NextURL:          fmt.Sprintf("/?period=%s&date=%s", period, nextDate),
		TodayURL:         fmt.Sprintf("/?period=%s", period),
		WeekURL:          "/?period=week",
		MonthURL:         "/?period=month",
		YearURL:          "/?period=year",
		CurrentURL:       fmt.Sprintf("/?period=%s&date=%s", period, currentDateParam),
		Today:            today.Format("2006-01-02"),
		Summary:          summary,
		Breakdown:        breakdown,
		DonutGradient:    buildConicGradient(rawBreakdown),
		BarChartTitle:    barTitle,
		Bars:             bars,
		BarMaxAmount:     barMax,
		BarCompact:       barCompact,
		BudgetMonthLabel: budgetMonthLabel,
		Budgets:          budgets,
	}

	h.render(w, r, "overview.html", PageData{
		Title:     "Overview",
		ActiveNav: "overview",
		Data:      view,
	})
}

func resolvePeriod(period, rawDate string, today time.Time) (
	anchor time.Time,
	startDate, endDate, label, prevDate, nextDate, budgetMonth string,
) {
	switch period {
	case "week":
		anchor = today
		if rawDate != "" {
			if parsed, err := time.Parse("2006-01-02", rawDate); err == nil {
				anchor = parsed
			} else if parsed, err := time.Parse("2006-01", rawDate); err == nil {
				anchor = parsed
			} else if parsed, err := time.Parse("2006", rawDate); err == nil {
				anchor = parsed
			}
		}
		// Normalize week to Monday..Sunday
		weekday := int(anchor.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		monday := anchor.AddDate(0, 0, -(weekday - 1))
		sunday := monday.AddDate(0, 0, 6)

		anchor = monday
		startDate = monday.Format("2006-01-02")
		endDate = sunday.Format("2006-01-02")
		if monday.Month() == sunday.Month() {
			label = fmt.Sprintf("%s %d – %d, %d", monday.Format("Jan"), monday.Day(), sunday.Day(), sunday.Year())
		} else if monday.Year() == sunday.Year() {
			label = fmt.Sprintf("%s %d – %s %d, %d", monday.Format("Jan"), monday.Day(), sunday.Format("Jan"), sunday.Day(), sunday.Year())
		} else {
			label = fmt.Sprintf("%s – %s", monday.Format("Jan 2, 2006"), sunday.Format("Jan 2, 2006"))
		}
		prevDate = monday.AddDate(0, 0, -7).Format("2006-01-02")
		nextDate = monday.AddDate(0, 0, 7).Format("2006-01-02")
		budgetMonth = monday.Format("2006-01")

	case "year":
		anchor = time.Date(today.Year(), 1, 1, 0, 0, 0, 0, today.Location())
		if rawDate != "" {
			if parsed, err := time.Parse("2006", rawDate); err == nil {
				anchor = parsed
			} else if parsed, err := time.Parse("2006-01", rawDate); err == nil {
				anchor = time.Date(parsed.Year(), 1, 1, 0, 0, 0, 0, today.Location())
			} else if parsed, err := time.Parse("2006-01-02", rawDate); err == nil {
				anchor = time.Date(parsed.Year(), 1, 1, 0, 0, 0, 0, today.Location())
			}
		}
		startDate = fmt.Sprintf("%04d-01-01", anchor.Year())
		endDate = fmt.Sprintf("%04d-12-31", anchor.Year())
		label = fmt.Sprintf("%04d", anchor.Year())
		prevDate = fmt.Sprintf("%04d", anchor.Year()-1)
		nextDate = fmt.Sprintf("%04d", anchor.Year()+1)
		if anchor.Year() == today.Year() {
			budgetMonth = today.Format("2006-01")
		} else {
			budgetMonth = fmt.Sprintf("%04d-12", anchor.Year())
		}

	default: // "month"
		anchor = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
		if rawDate != "" {
			if parsed, err := time.Parse("2006-01", rawDate); err == nil {
				anchor = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, today.Location())
			} else if parsed, err := time.Parse("2006-01-02", rawDate); err == nil {
				anchor = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, today.Location())
			} else if parsed, err := time.Parse("2006", rawDate); err == nil {
				anchor = time.Date(parsed.Year(), 1, 1, 0, 0, 0, 0, today.Location())
			}
		}
		lastDay := anchor.AddDate(0, 1, -1)
		startDate = anchor.Format("2006-01-02")
		endDate = lastDay.Format("2006-01-02")
		label = anchor.Format("January 2006")
		prevDate = anchor.AddDate(0, -1, 0).Format("2006-01")
		nextDate = anchor.AddDate(0, 1, 0).Format("2006-01")
		budgetMonth = anchor.Format("2006-01")
	}
	return
}

func formatDateParam(period string, anchor time.Time) string {
	switch period {
	case "week":
		return anchor.Format("2006-01-02")
	case "year":
		return anchor.Format("2006")
	default:
		return anchor.Format("2006-01")
	}
}

func buildConicGradient(breakdown []db.CategoryBreakdown) template.CSS {
	if len(breakdown) == 0 {
		return template.CSS("conic-gradient(var(--surface-subtle) 0% 100%)")
	}
	var stops []string
	var cursor float64
	for i, item := range breakdown {
		next := cursor + item.Percentage
		if i == len(breakdown)-1 {
			next = 100.0
		}
		stops = append(stops, fmt.Sprintf("%s %.2f%% %.2f%%", item.CategoryColor, cursor, next))
		cursor = next
	}
	return template.CSS("conic-gradient(" + strings.Join(stops, ", ") + ")")
}

func (h *Handler) buildBarChart(
	r *http.Request,
	period string,
	anchor time.Time,
	startDate, endDate string,
) ([]BarItem, string, int64, bool, error) {
	ctx := r.Context()

	switch period {
	case "week":
		points, err := h.store.GetCashflowByDay(ctx, startDate, endDate)
		if err != nil {
			return nil, "", 0, false, err
		}
		byKey := indexCashflow(points)
		bars := make([]BarItem, 0, 7)
		var maxVal int64
		for i := 0; i < 7; i++ {
			d := anchor.AddDate(0, 0, i)
			key := d.Format("2006-01-02")
			cf := byKey[key]
			maxVal = max3(maxVal, cf.Income, cf.Expense)
			dayTitle := d.Format("Mon, Jan 2")
			bars = append(bars, h.makeBarItem(d.Format("Mon"), d.Format("2"), dayTitle, cf.Income, cf.Expense))
		}
		applyBarHeights(bars, maxVal)
		return bars, "Income vs. Expenses (Selected Week)", maxVal, false, nil

	case "year":
		points, err := h.store.GetCashflowByMonth(ctx, startDate, endDate)
		if err != nil {
			return nil, "", 0, false, err
		}
		byKey := indexCashflow(points)
		bars := make([]BarItem, 0, 12)
		var maxVal int64
		for m := 1; m <= 12; m++ {
			d := time.Date(anchor.Year(), time.Month(m), 1, 0, 0, 0, 0, anchor.Location())
			key := d.Format("2006-01")
			cf := byKey[key]
			maxVal = max3(maxVal, cf.Income, cf.Expense)
			bars = append(bars, h.makeBarItem(d.Format("Jan"), "", d.Format("January 2006"), cf.Income, cf.Expense))
		}
		applyBarHeights(bars, maxVal)
		return bars, fmt.Sprintf("Income vs. Expenses (%d)", anchor.Year()), maxVal, true, nil

	default: // "month" -> 4 weekly buckets covering the selected month
		points, err := h.store.GetCashflowByDay(ctx, startDate, endDate)
		if err != nil {
			return nil, "", 0, false, err
		}
		byKey := indexCashflow(points)
		daysInMonth := anchor.AddDate(0, 1, -1).Day()
		ranges := [4][2]int{
			{1, 7},
			{8, 14},
			{15, 21},
			{22, daysInMonth},
		}
		monthShort := anchor.Format("Jan")
		bars := make([]BarItem, 0, 4)
		var maxVal int64
		for i, rg := range ranges {
			var inc, exp int64
			for day := rg[0]; day <= rg[1]; day++ {
				d := time.Date(anchor.Year(), anchor.Month(), day, 0, 0, 0, 0, anchor.Location())
				cf := byKey[d.Format("2006-01-02")]
				inc += cf.Income
				exp += cf.Expense
			}
			maxVal = max3(maxVal, inc, exp)
			label := fmt.Sprintf("W%d", i+1)
			subLabel := fmt.Sprintf("%d–%d", rg[0], rg[1])
			title := fmt.Sprintf("%s %d–%d, %d", monthShort, rg[0], rg[1], anchor.Year())
			bars = append(bars, h.makeBarItem(label, subLabel, title, inc, exp))
		}
		applyBarHeights(bars, maxVal)
		return bars, fmt.Sprintf("Income vs. Expenses (%s)", anchor.Format("January 2006")), maxVal, false, nil
	}
}

func (h *Handler) makeBarItem(label, subLabel, title string, income, expense int64) BarItem {
	cur, rate := h.displayCurrency()
	incFmt := FormatMoneyWith(scaleCents(income, rate), cur)
	expFmt := FormatMoneyWith(scaleCents(expense, rate), cur)
	return BarItem{
		Label:            label,
		SubLabel:         subLabel,
		Income:           income,
		FormattedIncome:  incFmt,
		HasIncome:        income > 0,
		IncomeTooltip:    fmt.Sprintf("%s — Income: %s", title, incFmt),
		Expense:          expense,
		FormattedExpense: expFmt,
		HasExpense:       expense > 0,
		ExpenseTooltip:   fmt.Sprintf("%s — Expenses: %s", title, expFmt),
	}
}

func max3(a, b, c int64) int64 {
	if b > a {
		a = b
	}
	if c > a {
		a = c
	}
	return a
}

func indexCashflow(points []db.CashflowPoint) map[string]db.CashflowPoint {
	m := make(map[string]db.CashflowPoint, len(points))
	for _, p := range points {
		m[p.Key] = p
	}
	return m
}

func applyBarHeights(bars []BarItem, maxVal int64) {
	if maxVal <= 0 {
		return
	}
	for i := range bars {
		bars[i].IncomeHeightPercent = float64(bars[i].Income) * 100.0 / float64(maxVal)
		bars[i].ExpenseHeightPercent = float64(bars[i].Expense) * 100.0 / float64(maxVal)
	}
}
