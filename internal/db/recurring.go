package db

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const maxCatchupPerRule = 120

// ListRecurringRules returns all recurring rules for the current user (active first, then by next_date).
func (s *Store) ListRecurringRules(ctx context.Context) ([]RecurringRule, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.amount, r.type, r.category_id, r.frequency, r.next_date, r.end_date,
		       r.note, r.active, r.asset_id, r.created_at, c.name, c.color, c.icon
		FROM recurring_rules r
		JOIN categories c ON c.id = r.category_id
		WHERE r.user_id = ?
		ORDER BY r.active DESC, r.next_date ASC, r.id DESC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("list recurring rules: %w", err)
	}
	defer rows.Close()

	var rules []RecurringRule
	var ruleIDs []int64
	for rows.Next() {
		var r RecurringRule
		var activeInt int
		var createdAtRaw string
		if err := rows.Scan(
			&r.ID, &r.Amount, &r.Type, &r.CategoryID, &r.Frequency, &r.NextDate, &r.EndDate,
			&r.Note, &activeInt, &r.AssetID, &createdAtRaw, &r.CategoryName, &r.CategoryColor, &r.CategoryIcon,
		); err != nil {
			return nil, fmt.Errorf("scan recurring rule: %w", err)
		}
		r.Active = activeInt != 0
		r.CreatedAt = parseSQLiteTime(createdAtRaw)
		rules = append(rules, r)
		ruleIDs = append(ruleIDs, r.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(ruleIDs) == 0 {
		return rules, nil
	}

	tagMap, err := s.loadTagsForRecurringRules(ctx, ruleIDs)
	if err != nil {
		return nil, err
	}
	for i := range rules {
		rules[i].Tags = tagMap[rules[i].ID]
	}

	return rules, nil
}

func (s *Store) loadTagsForRecurringRules(ctx context.Context, ruleIDs []int64) (map[int64][]Tag, error) {
	placeholders := make([]string, len(ruleIDs))
	args := make([]any, len(ruleIDs))
	for i, id := range ruleIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	query := fmt.Sprintf(`
		SELECT rt.rule_id, t.id, t.name
		FROM recurring_rule_tags rt
		JOIN tags t ON t.id = rt.tag_id
		WHERE rt.rule_id IN (%s)
		ORDER BY t.name ASC
	`, strings.Join(placeholders, ","))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load recurring rule tags: %w", err)
	}
	defer rows.Close()

	result := make(map[int64][]Tag, len(ruleIDs))
	for rows.Next() {
		var ruleID int64
		var tag Tag
		if err := rows.Scan(&ruleID, &tag.ID, &tag.Name); err != nil {
			return nil, fmt.Errorf("scan recurring rule tag: %w", err)
		}
		result[ruleID] = append(result[ruleID], tag)
	}
	return result, rows.Err()
}

// CreateRecurringRule inserts a new recurring rule for the current user and links its tags atomically.
func (s *Store) CreateRecurringRule(ctx context.Context, r RecurringRule, tagIDs []int64) (int64, error) {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin create recurring rule: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	activeInt := 1
	if !r.Active {
		activeInt = 0
	}

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO recurring_rules (user_id, amount, type, category_id, frequency, next_date, end_date, note, active, asset_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uid, r.Amount, r.Type, r.CategoryID, r.Frequency, r.NextDate, strings.TrimSpace(r.EndDate), strings.TrimSpace(r.Note), activeInt, r.AssetID,
	)
	if err != nil {
		return 0, fmt.Errorf("insert recurring rule: %w", err)
	}
	ruleID, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("get recurring rule id: %w", err)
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
			`INSERT INTO recurring_rule_tags (rule_id, tag_id) VALUES (?, ?)`,
			ruleID, tagID,
		); err != nil {
			return 0, fmt.Errorf("insert recurring rule tag: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit create recurring rule: %w", err)
	}
	return ruleID, nil
}

// GetRecurringRule retrieves a single recurring rule by ID for the current user with category info and tags.
func (s *Store) GetRecurringRule(ctx context.Context, id int64) (RecurringRule, error) {
	uid := UserIDFromContext(ctx)
	var r RecurringRule
	var activeInt int
	var createdAtRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.amount, r.type, r.category_id, r.frequency, r.next_date, r.end_date,
		       r.note, r.active, r.asset_id, r.created_at, c.name, c.color, c.icon
		FROM recurring_rules r
		JOIN categories c ON c.id = r.category_id
		WHERE r.id = ? AND r.user_id = ?
	`, id, uid).Scan(
		&r.ID, &r.Amount, &r.Type, &r.CategoryID, &r.Frequency, &r.NextDate, &r.EndDate,
		&r.Note, &activeInt, &r.AssetID, &createdAtRaw, &r.CategoryName, &r.CategoryColor, &r.CategoryIcon,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return RecurringRule{}, ErrNotFound
		}
		return RecurringRule{}, fmt.Errorf("get recurring rule: %w", err)
	}
	r.Active = activeInt != 0
	r.CreatedAt = parseSQLiteTime(createdAtRaw)

	tagMap, err := s.loadTagsForRecurringRules(ctx, []int64{r.ID})
	if err != nil {
		return RecurringRule{}, err
	}
	r.Tags = tagMap[r.ID]
	return r, nil
}

// UpdateRecurringRule updates an existing recurring rule for the current user and replaces its assigned tags atomically.
func (s *Store) UpdateRecurringRule(ctx context.Context, r RecurringRule, tagIDs []int64) error {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update recurring rule: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	activeInt := 1
	if !r.Active {
		activeInt = 0
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE recurring_rules
		 SET amount = ?, type = ?, category_id = ?, frequency = ?, next_date = ?, end_date = ?, note = ?, active = ?, asset_id = ?
		 WHERE id = ? AND user_id = ?`,
		r.Amount, r.Type, r.CategoryID, r.Frequency, r.NextDate, strings.TrimSpace(r.EndDate), strings.TrimSpace(r.Note), activeInt, r.AssetID, r.ID, uid,
	)
	if err != nil {
		return fmt.Errorf("update recurring rule: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM recurring_rule_tags WHERE rule_id = ?`, r.ID); err != nil {
		return fmt.Errorf("clear recurring rule tags: %w", err)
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
			`INSERT INTO recurring_rule_tags (rule_id, tag_id) VALUES (?, ?)`,
			r.ID, tagID,
		); err != nil {
			return fmt.Errorf("insert recurring rule tag: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update recurring rule: %w", err)
	}
	return nil
}

// ToggleRecurringRule flips a recurring rule's active state between active and paused.
func (s *Store) ToggleRecurringRule(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(
		ctx,
		`UPDATE recurring_rules SET active = CASE WHEN active = 1 THEN 0 ELSE 1 END WHERE id = ? AND user_id = ?`,
		id, uid,
	)
	if err != nil {
		return fmt.Errorf("toggle recurring rule: %w", err)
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

// DeleteRecurringRule deletes a recurring rule for the current user (already-generated transactions are preserved).
func (s *Store) DeleteRecurringRule(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(ctx, `DELETE FROM recurring_rules WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete recurring rule: %w", err)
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

// ProcessDueRecurring generates transactions for all active recurring rules whose next_date <= today (YYYY-MM-DD).
// When ctx carries a user ID (> 0), only that user's rules are processed; otherwise all due rules are processed.
func (s *Store) ProcessDueRecurring(ctx context.Context, today string) (int, error) {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin process recurring: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	query := `
		SELECT id, user_id, amount, type, category_id, frequency, next_date, end_date, note, asset_id
		FROM recurring_rules
		WHERE active = 1 AND next_date <= ?
	`
	args := []any{today}
	if uid > 0 {
		query += ` AND user_id = ?`
		args = append(args, uid)
	}
	query += ` ORDER BY next_date ASC, id ASC`

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("query due recurring rules: %w", err)
	}

	type dueRule struct {
		RecurringRule
		userID int64
	}
	var due []dueRule
	for rows.Next() {
		var r dueRule
		if err := rows.Scan(&r.ID, &r.userID, &r.Amount, &r.Type, &r.CategoryID, &r.Frequency, &r.NextDate, &r.EndDate, &r.Note, &r.AssetID); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan due recurring rule: %w", err)
		}
		due = append(due, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	if len(due) == 0 {
		return 0, nil
	}

	created := 0
	for _, r := range due {
		tagRows, err := tx.QueryContext(ctx, `SELECT tag_id FROM recurring_rule_tags WHERE rule_id = ?`, r.ID)
		if err != nil {
			return 0, fmt.Errorf("query recurring rule tags: %w", err)
		}
		var tagIDs []int64
		for tagRows.Next() {
			var tid int64
			if err := tagRows.Scan(&tid); err != nil {
				tagRows.Close()
				return 0, fmt.Errorf("scan recurring tag id: %w", err)
			}
			tagIDs = append(tagIDs, tid)
		}
		tagRows.Close()

		nextDate := r.NextDate
		activeInt := 1

		for steps := 0; steps < maxCatchupPerRule && activeInt == 1 && nextDate <= today; steps++ {
			if r.EndDate != "" && nextDate > r.EndDate {
				activeInt = 0
				break
			}

			res, err := tx.ExecContext(
				ctx,
				`INSERT INTO transactions (user_id, amount, type, category_id, date, note, asset_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				r.userID, r.Amount, r.Type, r.CategoryID, nextDate, r.Note, r.AssetID,
			)
			if err != nil {
				return 0, fmt.Errorf("insert recurring transaction: %w", err)
			}
			txID, err := res.LastInsertId()
			if err != nil {
				return 0, fmt.Errorf("get recurring transaction id: %w", err)
			}

			for _, tid := range tagIDs {
				if _, err := tx.ExecContext(
					ctx,
					`INSERT INTO transaction_tags (transaction_id, tag_id) VALUES (?, ?)`,
					txID, tid,
				); err != nil {
					return 0, fmt.Errorf("insert recurring transaction tag: %w", err)
				}
			}

			created++
			advanced, err := advanceRecurringDate(nextDate, r.Frequency)
			if err != nil {
				activeInt = 0
				break
			}
			nextDate = advanced
			if r.EndDate != "" && nextDate > r.EndDate {
				activeInt = 0
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE recurring_rules SET next_date = ?, active = ? WHERE id = ?`,
			nextDate, activeInt, r.ID,
		); err != nil {
			return 0, fmt.Errorf("update recurring rule schedule: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit process recurring: %w", err)
	}
	return created, nil
}

// advanceRecurringDate advances a YYYY-MM-DD date by one frequency interval,
// clamping month-end days (e.g. Jan 31 -> Feb 28) instead of overflowing into the next month.
func advanceRecurringDate(dateStr, freq string) (string, error) {
	d, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return "", err
	}
	switch freq {
	case FreqWeekly:
		return d.AddDate(0, 0, 7).Format("2006-01-02"), nil
	case FreqMonthly:
		return addMonthsClamped(d, 1).Format("2006-01-02"), nil
	case FreqYearly:
		return addMonthsClamped(d, 12).Format("2006-01-02"), nil
	default:
		return "", fmt.Errorf("unknown frequency %q", freq)
	}
}

func addMonthsClamped(d time.Time, months int) time.Time {
	firstOfTarget := time.Date(d.Year(), d.Month()+time.Month(months), 1, 0, 0, 0, 0, d.Location())
	lastDay := firstOfTarget.AddDate(0, 1, -1).Day()
	day := d.Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(firstOfTarget.Year(), firstOfTarget.Month(), day, 0, 0, 0, 0, d.Location())
}
