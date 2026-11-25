package db

import (
	"fmt"
	"time"
)

type seedCategory struct {
	name          string
	catType       string
	color         string
	icon          string
	monthlyBudget int64
}

type seedTx struct {
	monthsAgo int
	day       int
	category  string
	txType    string
	amount    int64
	note      string
	tags      []string
}

func (s *Store) seedIfEmpty() error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM categories`).Scan(&count); err != nil {
		return fmt.Errorf("check categories count: %w", err)
	}
	if count > 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin seed tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	defaultCategories := []seedCategory{
		{name: "Groceries", catType: TypeExpense, color: "#2ecc71", icon: "🛒", monthlyBudget: 60000},
		{name: "Dining Out", catType: TypeExpense, color: "#e67e22", icon: "🍔", monthlyBudget: 25000},
		{name: "Housing & Rent", catType: TypeExpense, color: "#3498db", icon: "🏠", monthlyBudget: 150000},
		{name: "Transport", catType: TypeExpense, color: "#9b59b6", icon: "🚇", monthlyBudget: 15000},
		{name: "Utilities", catType: TypeExpense, color: "#1abc9c", icon: "💡", monthlyBudget: 20000},
		{name: "Entertainment", catType: TypeExpense, color: "#e74c3c", icon: "🎬", monthlyBudget: 12000},
		{name: "Shopping", catType: TypeExpense, color: "#f39c12", icon: "🛍️", monthlyBudget: 0},
		{name: "Health", catType: TypeExpense, color: "#e84393", icon: "💊", monthlyBudget: 0},
		{name: "Salary", catType: TypeIncome, color: "#27ae60", icon: "💼", monthlyBudget: 0},
		{name: "Freelance", catType: TypeIncome, color: "#16a085", icon: "💻", monthlyBudget: 0},
	}

	catIDs := make(map[string]int64, len(defaultCategories))
	for _, c := range defaultCategories {
		res, err := tx.Exec(
			`INSERT INTO categories (name, type, color, icon, monthly_budget) VALUES (?, ?, ?, ?, ?)`,
			c.name, c.catType, c.color, c.icon, c.monthlyBudget,
		)
		if err != nil {
			return fmt.Errorf("insert seed category %q: %w", c.name, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("get seed category id %q: %w", c.name, err)
		}
		catIDs[c.name] = id
	}

	defaultTags := []string{"recurring", "essential", "work", "weekend", "online", "subscription"}
	tagIDs := make(map[string]int64, len(defaultTags))
	for _, name := range defaultTags {
		res, err := tx.Exec(`INSERT INTO tags (name) VALUES (?)`, name)
		if err != nil {
			return fmt.Errorf("insert seed tag %q: %w", name, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("get seed tag id %q: %w", name, err)
		}
		tagIDs[name] = id
	}

	// Sample transactions across the current month and past 5 months so
	// week, month, year, donut, and budget progress views have realistic data.
	sampleTransactions := []seedTx{
		// Current month (monthsAgo: 0)
		{monthsAgo: 0, day: 1, category: "Salary", txType: TypeIncome, amount: 420000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 0, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 0, day: 3, category: "Groceries", txType: TypeExpense, amount: 14250, note: "Weekly supermarket run", tags: []string{"essential"}},
		{monthsAgo: 0, day: 4, category: "Utilities", txType: TypeExpense, amount: 11800, note: "Electricity & internet", tags: []string{"recurring", "essential"}},
		{monthsAgo: 0, day: 6, category: "Dining Out", txType: TypeExpense, amount: 6400, note: "Dinner with friends", tags: []string{"weekend"}},
		{monthsAgo: 0, day: 8, category: "Transport", txType: TypeExpense, amount: 7500, note: "Monthly transit pass", tags: []string{"recurring", "work"}},
		{monthsAgo: 0, day: 10, category: "Groceries", txType: TypeExpense, amount: 13800, note: "Fresh produce & pantry", tags: []string{"essential"}},
		{monthsAgo: 0, day: 11, category: "Entertainment", txType: TypeExpense, amount: 5500, note: "Concert tickets", tags: []string{"weekend", "online"}},
		{monthsAgo: 0, day: 13, category: "Dining Out", txType: TypeExpense, amount: 8900, note: "Sushi lunch & coffee", tags: []string{"work"}},
		{monthsAgo: 0, day: 15, category: "Freelance", txType: TypeIncome, amount: 65000, note: "UI consulting sprint", tags: []string{"work"}},
		{monthsAgo: 0, day: 16, category: "Entertainment", txType: TypeExpense, amount: 8200, note: "Streaming & cinema night", tags: []string{"subscription", "weekend"}},
		{monthsAgo: 0, day: 17, category: "Groceries", txType: TypeExpense, amount: 16400, note: "Market & bakery", tags: []string{"essential"}},
		{monthsAgo: 0, day: 19, category: "Dining Out", txType: TypeExpense, amount: 7200, note: "Pizza & craft beer", tags: []string{"weekend"}},
		{monthsAgo: 0, day: 21, category: "Shopping", txType: TypeExpense, amount: 9800, note: "Running shoes", tags: []string{"online"}},
		{monthsAgo: 0, day: 22, category: "Health", txType: TypeExpense, amount: 4500, note: "Pharmacy & vitamins", tags: []string{"essential"}},
		{monthsAgo: 0, day: 24, category: "Transport", txType: TypeExpense, amount: 3400, note: "Airport taxi", tags: []string{"work"}},

		// 1 month ago
		{monthsAgo: 1, day: 1, category: "Salary", txType: TypeIncome, amount: 420000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 1, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 1, day: 5, category: "Groceries", txType: TypeExpense, amount: 26500, note: "Groceries", tags: []string{"essential"}},
		{monthsAgo: 1, day: 9, category: "Utilities", txType: TypeExpense, amount: 12400, note: "Electricity & gas", tags: []string{"recurring", "essential"}},
		{monthsAgo: 1, day: 14, category: "Dining Out", txType: TypeExpense, amount: 18500, note: "Restaurants & cafes", tags: []string{"weekend"}},
		{monthsAgo: 1, day: 18, category: "Groceries", txType: TypeExpense, amount: 24200, note: "Supermarket", tags: []string{"essential"}},
		{monthsAgo: 1, day: 21, category: "Transport", txType: TypeExpense, amount: 9200, note: "Transit & rideshare", tags: []string{"recurring"}},
		{monthsAgo: 1, day: 25, category: "Entertainment", txType: TypeExpense, amount: 9400, note: "Books & streaming", tags: []string{"subscription", "online"}},

		// 2 months ago
		{monthsAgo: 2, day: 1, category: "Salary", txType: TypeIncome, amount: 420000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 2, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 2, day: 6, category: "Groceries", txType: TypeExpense, amount: 48000, note: "Monthly groceries", tags: []string{"essential"}},
		{monthsAgo: 2, day: 10, category: "Utilities", txType: TypeExpense, amount: 11200, note: "Internet & water", tags: []string{"recurring"}},
		{monthsAgo: 2, day: 15, category: "Freelance", txType: TypeIncome, amount: 48000, note: "Backend audit", tags: []string{"work"}},
		{monthsAgo: 2, day: 19, category: "Shopping", txType: TypeExpense, amount: 23500, note: "Headphones", tags: []string{"online"}},
		{monthsAgo: 2, day: 22, category: "Dining Out", txType: TypeExpense, amount: 16200, note: "Weekend brunch & dinner", tags: []string{"weekend"}},

		// 3 months ago
		{monthsAgo: 3, day: 1, category: "Salary", txType: TypeIncome, amount: 410000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 3, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 3, day: 7, category: "Groceries", txType: TypeExpense, amount: 52500, note: "Groceries", tags: []string{"essential"}},
		{monthsAgo: 3, day: 12, category: "Transport", txType: TypeExpense, amount: 11500, note: "Train tickets", tags: []string{"weekend"}},
		{monthsAgo: 3, day: 18, category: "Health", txType: TypeExpense, amount: 14000, note: "Dental checkup", tags: []string{"essential"}},
		{monthsAgo: 3, day: 24, category: "Dining Out", txType: TypeExpense, amount: 19800, note: "Dining out", tags: []string{"weekend"}},

		// 4 months ago
		{monthsAgo: 4, day: 1, category: "Salary", txType: TypeIncome, amount: 410000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 4, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 4, day: 8, category: "Groceries", txType: TypeExpense, amount: 46500, note: "Groceries", tags: []string{"essential"}},
		{monthsAgo: 4, day: 14, category: "Utilities", txType: TypeExpense, amount: 10900, note: "Utilities", tags: []string{"recurring"}},
		{monthsAgo: 4, day: 20, category: "Entertainment", txType: TypeExpense, amount: 11500, note: "Festival pass", tags: []string{"weekend"}},

		// 5 months ago
		{monthsAgo: 5, day: 1, category: "Salary", txType: TypeIncome, amount: 410000, note: "Monthly salary", tags: []string{"recurring", "work"}},
		{monthsAgo: 5, day: 1, category: "Housing & Rent", txType: TypeExpense, amount: 145000, note: "Apartment rent", tags: []string{"recurring", "essential"}},
		{monthsAgo: 5, day: 9, category: "Groceries", txType: TypeExpense, amount: 49200, note: "Groceries", tags: []string{"essential"}},
		{monthsAgo: 5, day: 15, category: "Dining Out", txType: TypeExpense, amount: 14400, note: "Dining out", tags: []string{"weekend"}},
		{monthsAgo: 5, day: 21, category: "Transport", txType: TypeExpense, amount: 8800, note: "Transit pass", tags: []string{"recurring"}},
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	for _, st := range sampleTransactions {
		txDate := seedDate(today, st.monthsAgo, st.day)
		res, err := tx.Exec(
			`INSERT INTO transactions (amount, type, category_id, date, note) VALUES (?, ?, ?, ?, ?)`,
			st.amount, st.txType, catIDs[st.category], txDate.Format("2006-01-02"), st.note,
		)
		if err != nil {
			return fmt.Errorf("insert seed transaction %q: %w", st.note, err)
		}
		txID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("get seed transaction id: %w", err)
		}
		for _, tagName := range st.tags {
			if tagID, ok := tagIDs[tagName]; ok {
				if _, err := tx.Exec(
					`INSERT INTO transaction_tags (transaction_id, tag_id) VALUES (?, ?)`,
					txID, tagID,
				); err != nil {
					return fmt.Errorf("link seed tag %q: %w", tagName, err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed tx: %w", err)
	}
	return nil
}

// seedDate computes a valid date `monthsAgo` months before `today`, clamped to
// the last day of that month and never later than `today`.
func seedDate(today time.Time, monthsAgo, day int) time.Time {
	firstOfTarget := time.Date(today.Year(), today.Month()-time.Month(monthsAgo), 1, 0, 0, 0, 0, today.Location())
	lastDayOfTarget := firstOfTarget.AddDate(0, 1, -1).Day()
	if day > lastDayOfTarget {
		day = lastDayOfTarget
	}
	candidate := time.Date(firstOfTarget.Year(), firstOfTarget.Month(), day, 0, 0, 0, 0, today.Location())
	if candidate.After(today) {
		return today
	}
	return candidate
}
