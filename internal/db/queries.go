package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// --- Categories ---

// ListCategories returns all categories for the current user, optionally filtered by type,
// ordered from most frequently used (by transaction count) to least frequently used.
func (s *Store) ListCategories(ctx context.Context, catType string) ([]Category, error) {
	uid := UserIDFromContext(ctx)
	query := `
		SELECT c.id, c.name, c.type, c.color, c.icon, c.monthly_budget
		FROM categories c
		LEFT JOIN transactions t ON t.category_id = c.id AND t.user_id = c.user_id
		WHERE c.user_id = ?`
	args := []any{uid}
	if catType != "" {
		query += ` AND c.type = ?`
		args = append(args, catType)
	}
	query += ` GROUP BY c.id, c.name, c.type, c.color, c.icon, c.monthly_budget ORDER BY COUNT(t.id) DESC, c.name ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	defer rows.Close()

	var categories []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.Color, &c.Icon, &c.MonthlyBudget); err != nil {
			return nil, fmt.Errorf("scan category: %w", err)
		}
		categories = append(categories, c)
	}
	return categories, rows.Err()
}

// GetCategory retrieves a single category by ID for the current user.
func (s *Store) GetCategory(ctx context.Context, id int64) (Category, error) {
	uid := UserIDFromContext(ctx)
	var c Category
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, name, type, color, icon, monthly_budget FROM categories WHERE id = ? AND user_id = ?`,
		id, uid,
	).Scan(&c.ID, &c.Name, &c.Type, &c.Color, &c.Icon, &c.MonthlyBudget)
	if errors.Is(err, sql.ErrNoRows) {
		return Category{}, ErrNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("get category: %w", err)
	}
	return c, nil
}

// CreateCategory inserts a new category for the current user and returns its ID.
func (s *Store) CreateCategory(ctx context.Context, c Category) (int64, error) {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(
		ctx,
		`INSERT INTO categories (user_id, name, type, color, icon, monthly_budget) VALUES (?, ?, ?, ?, ?, ?)`,
		uid, strings.TrimSpace(c.Name), c.Type, c.Color, strings.TrimSpace(c.Icon), c.MonthlyBudget,
	)
	if err != nil {
		return 0, fmt.Errorf("create category: %w", err)
	}
	return res.LastInsertId()
}

// UpdateCategory updates an existing category's editable fields for the current user.
func (s *Store) UpdateCategory(ctx context.Context, c Category) error {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(
		ctx,
		`UPDATE categories SET name = ?, color = ?, icon = ?, monthly_budget = ? WHERE id = ? AND user_id = ?`,
		strings.TrimSpace(c.Name), c.Color, strings.TrimSpace(c.Icon), c.MonthlyBudget, c.ID, uid,
	)
	if err != nil {
		return fmt.Errorf("update category: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCategory deletes a category if it has no associated transactions or recurring rules.
func (s *Store) DeleteCategory(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	var txCount int
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT (SELECT COUNT(*) FROM transactions WHERE category_id = ? AND user_id = ?) + (SELECT COUNT(*) FROM recurring_rules WHERE category_id = ? AND user_id = ?)`,
		id, uid, id, uid,
	).Scan(&txCount); err != nil {
		return fmt.Errorf("check category usage: %w", err)
	}
	if txCount > 0 {
		return ErrCategoryInUse
	}

	res, err := s.db.ExecContext(ctx, `DELETE FROM categories WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete category: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Tags ---

// ListTags returns all tags for the current user ordered by name along with their transaction counts.
func (s *Store) ListTags(ctx context.Context) ([]Tag, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.name, COUNT(tt.transaction_id) AS tx_count
		FROM tags t
		LEFT JOIN transaction_tags tt ON tt.tag_id = t.id
		WHERE t.user_id = ?
		GROUP BY t.id, t.name
		ORDER BY t.name ASC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	defer rows.Close()

	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.TransactionCount); err != nil {
			return nil, fmt.Errorf("scan tag: %w", err)
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// CreateTag creates a new unique tag for the current user and returns its ID.
func (s *Store) CreateTag(ctx context.Context, name string) (int64, error) {
	uid := UserIDFromContext(ctx)
	name = strings.TrimSpace(name)
	res, err := s.db.ExecContext(ctx, `INSERT INTO tags (user_id, name) VALUES (?, ?)`, uid, name)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return 0, ErrDuplicateTag
		}
		return 0, fmt.Errorf("create tag: %w", err)
	}
	return res.LastInsertId()
}

// DeleteTag deletes a tag only if it belongs to the current user and is not assigned to any transactions.
func (s *Store) DeleteTag(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	var count int
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM transaction_tags tt JOIN tags t ON t.id = tt.tag_id WHERE tt.tag_id = ? AND t.user_id = ?`,
		id, uid,
	).Scan(&count); err != nil {
		return fmt.Errorf("check tag usage: %w", err)
	}
	if count > 0 {
		return ErrTagInUse
	}

	res, err := s.db.ExecContext(ctx, `DELETE FROM tags WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete tag: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Transactions ---

// ListTransactions returns transactions matching the filter for the current user, ordered newest first,
// with category details and assigned tags populated.
func (s *Store) ListTransactions(ctx context.Context, f TransactionFilter) ([]Transaction, error) {
	uid := UserIDFromContext(ctx)
	where := []string{"tr.user_id = ?"}
	args := []any{uid}

	if f.CategoryID > 0 {
		where = append(where, "tr.category_id = ?")
		args = append(args, f.CategoryID)
	}
	if f.TagID > 0 {
		where = append(where, "EXISTS (SELECT 1 FROM transaction_tags tt WHERE tt.transaction_id = tr.id AND tt.tag_id = ?)")
		args = append(args, f.TagID)
	}
	if f.Month != "" {
		where = append(where, "substr(tr.date, 1, 7) = ?")
		args = append(args, f.Month)
	}
	if f.StartDate != "" {
		where = append(where, "tr.date >= ?")
		args = append(args, f.StartDate)
	}
	if f.EndDate != "" {
		where = append(where, "tr.date <= ?")
		args = append(args, f.EndDate)
	}
	if f.Type != "" {
		where = append(where, "tr.type = ?")
		args = append(args, f.Type)
	}

	query := `
		SELECT tr.id, tr.amount, tr.type, tr.category_id, tr.date, tr.note, tr.created_at,
		       tr.original_amount, tr.original_currency, tr.exchange_rate,
		       tr.asset_id, tr.asset_units, COALESCE(a.name, ''),
		       c.name, c.color, c.icon
		FROM transactions tr
		JOIN categories c ON c.id = tr.category_id
		LEFT JOIN assets a ON a.id = tr.asset_id
	`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY tr.date DESC, tr.id DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list transactions: %w", err)
	}
	defer rows.Close()

	var txs []Transaction
	var txIDs []int64
	for rows.Next() {
		var tr Transaction
		var createdAtRaw string
		if err := rows.Scan(
			&tr.ID, &tr.Amount, &tr.Type, &tr.CategoryID, &tr.Date, &tr.Note, &createdAtRaw,
			&tr.OriginalAmount, &tr.OriginalCurrency, &tr.ExchangeRate,
			&tr.AssetID, &tr.AssetUnits, &tr.AssetName,
			&tr.CategoryName, &tr.CategoryColor, &tr.CategoryIcon,
		); err != nil {
			return nil, fmt.Errorf("scan transaction: %w", err)
		}
		tr.CreatedAt = parseSQLiteTime(createdAtRaw)
		txs = append(txs, tr)
		txIDs = append(txIDs, tr.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(txIDs) == 0 {
		return txs, nil
	}

	tagMap, err := s.loadTagsForTransactions(ctx, txIDs)
	if err != nil {
		return nil, err
	}
	for i := range txs {
		txs[i].Tags = tagMap[txs[i].ID]
	}

	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		filtered := txs[:0]
		for _, tr := range txs {
			if transactionMatchesQuery(tr, q) {
				filtered = append(filtered, tr)
			}
		}
		txs = filtered
	}

	return txs, nil
}

func transactionMatchesQuery(tr Transaction, qLower string) bool {
	if strings.Contains(strings.ToLower(tr.Note), qLower) ||
		strings.Contains(strings.ToLower(tr.CategoryName), qLower) ||
		strings.Contains(strings.ToLower(tr.OriginalCurrency), qLower) {
		return true
	}
	for _, tag := range tr.Tags {
		if strings.Contains(strings.ToLower(tag.Name), qLower) {
			return true
		}
	}
	return false
}

func (s *Store) loadTagsForTransactions(ctx context.Context, txIDs []int64) (map[int64][]Tag, error) {
	placeholders := make([]string, len(txIDs))
	args := make([]any, len(txIDs))
	for i, id := range txIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	query := fmt.Sprintf(`
		SELECT tt.transaction_id, t.id, t.name
		FROM transaction_tags tt
		JOIN tags t ON t.id = tt.tag_id
		WHERE tt.transaction_id IN (%s)
		ORDER BY t.name ASC
	`, strings.Join(placeholders, ","))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load transaction tags: %w", err)
	}
	defer rows.Close()

	result := make(map[int64][]Tag, len(txIDs))
	for rows.Next() {
		var txID int64
		var tag Tag
		if err := rows.Scan(&txID, &tag.ID, &tag.Name); err != nil {
			return nil, fmt.Errorf("scan transaction tag: %w", err)
		}
		result[txID] = append(result[txID], tag)
	}
	return result, rows.Err()
}

// CreateTransaction inserts a transaction for the current user and links the given tag IDs atomically.
func (s *Store) CreateTransaction(ctx context.Context, t Transaction, tagIDs []int64) (int64, error) {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin create transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	exRate := t.ExchangeRate
	if exRate <= 0 {
		exRate = 1.0
	}
	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO transactions (user_id, amount, type, category_id, date, note, original_amount, original_currency, exchange_rate, asset_id, asset_units)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uid, t.Amount, t.Type, t.CategoryID, t.Date, strings.TrimSpace(t.Note),
		t.OriginalAmount, strings.ToUpper(strings.TrimSpace(t.OriginalCurrency)), exRate, t.AssetID, t.AssetUnits,
	)
	if err != nil {
		return 0, fmt.Errorf("insert transaction: %w", err)
	}
	txID, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("get transaction id: %w", err)
	}

	seen := make(map[int64]struct{}, len(tagIDs))
	for _, tagID := range tagIDs {
		if tagID <= 0 {
			continue
		}
		if _, dup := seen[tagID]; dup {
			continue
		}
		seen[tagID] = struct{}{}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO transaction_tags (transaction_id, tag_id) VALUES (?, ?)`,
			txID, tagID,
		); err != nil {
			return 0, fmt.Errorf("insert transaction tag: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit create transaction: %w", err)
	}
	return txID, nil
}

// GetTransaction retrieves a single transaction by ID for the current user along with category details and tags.
func (s *Store) GetTransaction(ctx context.Context, id int64) (Transaction, error) {
	uid := UserIDFromContext(ctx)
	var tr Transaction
	var createdAtRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT tr.id, tr.amount, tr.type, tr.category_id, tr.date, tr.note, tr.created_at,
		       tr.original_amount, tr.original_currency, tr.exchange_rate,
		       tr.asset_id, tr.asset_units, COALESCE(a.name, ''),
		       c.name, c.color, c.icon
		FROM transactions tr
		JOIN categories c ON c.id = tr.category_id
		LEFT JOIN assets a ON a.id = tr.asset_id
		WHERE tr.id = ? AND tr.user_id = ?
	`, id, uid).Scan(
		&tr.ID, &tr.Amount, &tr.Type, &tr.CategoryID, &tr.Date, &tr.Note, &createdAtRaw,
		&tr.OriginalAmount, &tr.OriginalCurrency, &tr.ExchangeRate,
		&tr.AssetID, &tr.AssetUnits, &tr.AssetName,
		&tr.CategoryName, &tr.CategoryColor, &tr.CategoryIcon,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Transaction{}, ErrNotFound
	}
	if err != nil {
		return Transaction{}, fmt.Errorf("get transaction: %w", err)
	}
	tr.CreatedAt = parseSQLiteTime(createdAtRaw)

	tagMap, err := s.loadTagsForTransactions(ctx, []int64{tr.ID})
	if err != nil {
		return Transaction{}, err
	}
	tr.Tags = tagMap[tr.ID]
	return tr, nil
}

// UpdateTransaction updates an existing transaction for the current user and replaces its assigned tags atomically.
func (s *Store) UpdateTransaction(ctx context.Context, t Transaction, tagIDs []int64) error {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	exRate := t.ExchangeRate
	if exRate <= 0 {
		exRate = 1.0
	}
	res, err := tx.ExecContext(
		ctx,
		`UPDATE transactions
		 SET amount = ?, type = ?, category_id = ?, date = ?, note = ?,
		     original_amount = ?, original_currency = ?, exchange_rate = ?,
		     asset_id = ?, asset_units = ?
		 WHERE id = ? AND user_id = ?`,
		t.Amount, t.Type, t.CategoryID, t.Date, strings.TrimSpace(t.Note),
		t.OriginalAmount, strings.ToUpper(strings.TrimSpace(t.OriginalCurrency)), exRate,
		t.AssetID, t.AssetUnits, t.ID, uid,
	)
	if err != nil {
		return fmt.Errorf("update transaction: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM transaction_tags WHERE transaction_id = ?`, t.ID); err != nil {
		return fmt.Errorf("clear transaction tags: %w", err)
	}

	seen := make(map[int64]struct{}, len(tagIDs))
	for _, tagID := range tagIDs {
		if tagID <= 0 {
			continue
		}
		if _, dup := seen[tagID]; dup {
			continue
		}
		seen[tagID] = struct{}{}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO transaction_tags (transaction_id, tag_id) VALUES (?, ?)`,
			t.ID, tagID,
		); err != nil {
			return fmt.Errorf("insert transaction tag: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update transaction: %w", err)
	}
	return nil
}

// DeleteTransaction deletes a transaction for the current user (and cascades to transaction_tags).
func (s *Store) DeleteTransaction(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(ctx, `DELETE FROM transactions WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete transaction: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Chart & Dashboard Aggregations ---

// GetPeriodSummary returns total income, total expenses, and net balance for [startDate, endDate].
func (s *Store) GetPeriodSummary(ctx context.Context, startDate, endDate string) (PeriodSummary, error) {
	uid := UserIDFromContext(ctx)
	var summary PeriodSummary
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN type = 'income' THEN amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = 'expense' THEN amount ELSE 0 END), 0)
		FROM transactions
		WHERE user_id = ? AND date >= ? AND date <= ?
	`, uid, startDate, endDate).Scan(&summary.TotalIncome, &summary.TotalExpense)
	if err != nil {
		return PeriodSummary{}, fmt.Errorf("get period summary: %w", err)
	}
	summary.NetBalance = summary.TotalIncome - summary.TotalExpense
	return summary, nil
}

// GetExpenseBreakdownByCategory returns expense totals grouped by category for [startDate, endDate].
func (s *Store) GetExpenseBreakdownByCategory(ctx context.Context, startDate, endDate string) ([]CategoryBreakdown, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.name, c.color, c.icon, SUM(tr.amount) AS total
		FROM transactions tr
		JOIN categories c ON c.id = tr.category_id
		WHERE tr.user_id = ? AND tr.type = 'expense' AND tr.date >= ? AND tr.date <= ?
		GROUP BY c.id, c.name, c.color, c.icon
		ORDER BY total DESC, c.name ASC
	`, uid, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("get expense breakdown: %w", err)
	}
	defer rows.Close()

	var items []CategoryBreakdown
	var grandTotal int64
	for rows.Next() {
		var b CategoryBreakdown
		if err := rows.Scan(&b.CategoryID, &b.CategoryName, &b.CategoryColor, &b.CategoryIcon, &b.Total); err != nil {
			return nil, fmt.Errorf("scan expense breakdown: %w", err)
		}
		grandTotal += b.Total
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if grandTotal > 0 {
		for i := range items {
			items[i].Percentage = float64(items[i].Total) * 100.0 / float64(grandTotal)
		}
	}
	return items, nil
}

// GetCashflowByDay returns daily income and expense totals (key = YYYY-MM-DD) within [startDate, endDate].
func (s *Store) GetCashflowByDay(ctx context.Context, startDate, endDate string) ([]CashflowPoint, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			date,
			COALESCE(SUM(CASE WHEN type = 'income' THEN amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = 'expense' THEN amount ELSE 0 END), 0)
		FROM transactions
		WHERE user_id = ? AND date >= ? AND date <= ?
		GROUP BY date
		ORDER BY date ASC
	`, uid, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("get cashflow by day: %w", err)
	}
	defer rows.Close()

	var points []CashflowPoint
	for rows.Next() {
		var p CashflowPoint
		if err := rows.Scan(&p.Key, &p.Income, &p.Expense); err != nil {
			return nil, fmt.Errorf("scan daily cashflow: %w", err)
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetCashflowByMonth returns monthly income and expense totals (key = YYYY-MM) within [startDate, endDate].
func (s *Store) GetCashflowByMonth(ctx context.Context, startDate, endDate string) ([]CashflowPoint, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			substr(date, 1, 7) AS ym,
			COALESCE(SUM(CASE WHEN type = 'income' THEN amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = 'expense' THEN amount ELSE 0 END), 0)
		FROM transactions
		WHERE user_id = ? AND date >= ? AND date <= ?
		GROUP BY ym
		ORDER BY ym ASC
	`, uid, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("get cashflow by month: %w", err)
	}
	defer rows.Close()

	var points []CashflowPoint
	for rows.Next() {
		var p CashflowPoint
		if err := rows.Scan(&p.Key, &p.Income, &p.Expense); err != nil {
			return nil, fmt.Errorf("scan monthly cashflow: %w", err)
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetExpensesByDay returns daily expense totals (key = YYYY-MM-DD) within [startDate, endDate].
func (s *Store) GetExpensesByDay(ctx context.Context, startDate, endDate string) ([]TimeSeriesPoint, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT date, SUM(amount)
		FROM transactions
		WHERE user_id = ? AND type = 'expense' AND date >= ? AND date <= ?
		GROUP BY date
		ORDER BY date ASC
	`, uid, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("get expenses by day: %w", err)
	}
	defer rows.Close()

	var points []TimeSeriesPoint
	for rows.Next() {
		var p TimeSeriesPoint
		if err := rows.Scan(&p.Key, &p.Total); err != nil {
			return nil, fmt.Errorf("scan daily expense: %w", err)
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// ListTransactionMonths returns all distinct YYYY-MM months present in transactions for the current user, newest first.
func (s *Store) ListTransactionMonths(ctx context.Context) ([]string, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT substr(date, 1, 7) AS ym
		FROM transactions
		WHERE user_id = ?
		ORDER BY ym DESC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("list transaction months: %w", err)
	}
	defer rows.Close()

	var months []string
	for rows.Next() {
		var ym string
		if err := rows.Scan(&ym); err != nil {
			return nil, fmt.Errorf("scan month: %w", err)
		}
		months = append(months, ym)
	}
	return months, rows.Err()
}

// GetExpensesByMonth returns monthly expense totals (key = YYYY-MM) within [startDate, endDate].
func (s *Store) GetExpensesByMonth(ctx context.Context, startDate, endDate string) ([]TimeSeriesPoint, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT substr(date, 1, 7) AS ym, SUM(amount)
		FROM transactions
		WHERE user_id = ? AND type = 'expense' AND date >= ? AND date <= ?
		GROUP BY ym
		ORDER BY ym ASC
	`, uid, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("get expenses by month: %w", err)
	}
	defer rows.Close()

	var points []TimeSeriesPoint
	for rows.Next() {
		var p TimeSeriesPoint
		if err := rows.Scan(&p.Key, &p.Total); err != nil {
			return nil, fmt.Errorf("scan monthly expense: %w", err)
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetBudgetStatuses returns monthly budget progress for all categories with monthly_budget > 0
// for the given YYYY-MM month and current user.
func (s *Store) GetBudgetStatuses(ctx context.Context, month string) ([]BudgetStatus, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			c.id,
			c.name,
			c.color,
			c.icon,
			c.monthly_budget,
			COALESCE(SUM(CASE WHEN tr.type = 'expense' AND substr(tr.date, 1, 7) = ? THEN tr.amount ELSE 0 END), 0) AS spent
		FROM categories c
		LEFT JOIN transactions tr ON tr.category_id = c.id AND tr.user_id = c.user_id
		WHERE c.user_id = ? AND c.monthly_budget > 0
		GROUP BY c.id, c.name, c.color, c.icon, c.monthly_budget
		ORDER BY c.name ASC
	`, month, uid)
	if err != nil {
		return nil, fmt.Errorf("get budget statuses: %w", err)
	}
	defer rows.Close()

	var statuses []BudgetStatus
	for rows.Next() {
		var bs BudgetStatus
		if err := rows.Scan(
			&bs.CategoryID, &bs.CategoryName, &bs.CategoryColor, &bs.CategoryIcon,
			&bs.MonthlyBudget, &bs.Spent,
		); err != nil {
			return nil, fmt.Errorf("scan budget status: %w", err)
		}
		if bs.MonthlyBudget > 0 {
			bs.Percentage = float64(bs.Spent) * 100.0 / float64(bs.MonthlyBudget)
		}
		statuses = append(statuses, bs)
	}
	return statuses, rows.Err()
}

func parseSQLiteTime(raw string) time.Time {
	layouts := []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05Z",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}
