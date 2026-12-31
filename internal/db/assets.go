package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ListAssets returns all assets owned by the current user ordered by kind and name.
func (s *Store) ListAssets(ctx context.Context) ([]Asset, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, name, kind, ticker, currency, color, icon, match_keywords,
		       initial_units, initial_invested, initial_date, manual_value,
		       last_price, last_price_at, created_at
		FROM assets
		WHERE user_id = ?
		ORDER BY CASE kind WHEN 'cash' THEN 0 WHEN 'etf' THEN 1 WHEN 'crypto' THEN 2 ELSE 3 END, LOWER(name) ASC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}
	defer rows.Close()

	var assets []Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		assets = append(assets, a)
	}
	return assets, rows.Err()
}

// GetAsset returns a single asset owned by the current user.
func (s *Store) GetAsset(ctx context.Context, id int64) (Asset, error) {
	uid := UserIDFromContext(ctx)
	row := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, name, kind, ticker, currency, color, icon, match_keywords,
		       initial_units, initial_invested, initial_date, manual_value,
		       last_price, last_price_at, created_at
		FROM assets
		WHERE id = ? AND user_id = ?
	`, id, uid)
	a, err := scanAsset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	return a, err
}

func scanAsset(s interface{ Scan(...any) error }) (Asset, error) {
	var a Asset
	var lastPriceAt sql.NullString
	var createdAtRaw string
	err := s.Scan(
		&a.ID, &a.UserID, &a.Name, &a.Kind, &a.Ticker, &a.Currency, &a.Color, &a.Icon, &a.MatchKeywords,
		&a.InitialUnits, &a.InitialInvested, &a.InitialDate, &a.ManualValue,
		&a.LastPrice, &lastPriceAt, &createdAtRaw,
	)
	if err != nil {
		return Asset{}, err
	}
	if lastPriceAt.Valid && strings.TrimSpace(lastPriceAt.String) != "" {
		t := parseSQLiteTime(lastPriceAt.String)
		if !t.IsZero() {
			a.LastPriceAt = &t
		}
	}
	a.CreatedAt = parseSQLiteTime(createdAtRaw)
	return a, nil
}

// CreateAsset inserts a new asset for the current user.
func (s *Store) CreateAsset(ctx context.Context, a Asset) (int64, error) {
	uid := UserIDFromContext(ctx)
	cur := strings.ToUpper(strings.TrimSpace(a.Currency))
	if cur == "" {
		cur = BaseCurrencyCode
	}
	color := strings.TrimSpace(a.Color)
	if color == "" {
		color = "#3b82f6"
	}
	icon := strings.TrimSpace(a.Icon)
	if icon == "" {
		switch a.Kind {
		case AssetKindCash:
			icon = "💳"
		case AssetKindCrypto:
			icon = "₿"
		case AssetKindManual:
			icon = "🏦"
		default:
			icon = "📈"
		}
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO assets (
			user_id, name, kind, ticker, currency, color, icon, match_keywords,
			initial_units, initial_invested, initial_date, manual_value
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, uid, strings.TrimSpace(a.Name), a.Kind, strings.ToUpper(strings.TrimSpace(a.Ticker)),
		cur, color, icon, strings.TrimSpace(a.MatchKeywords),
		a.InitialUnits, a.InitialInvested, strings.TrimSpace(a.InitialDate), a.ManualValue,
	)
	if err != nil {
		return 0, fmt.Errorf("create asset: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("asset last insert id: %w", err)
	}

	// For manual/cash assets with an initial value, also record a snapshot point on initial_date (or today).
	if (a.Kind == AssetKindManual || a.Kind == AssetKindCash) && a.ManualValue > 0 {
		snapDate := strings.TrimSpace(a.InitialDate)
		if snapDate == "" {
			snapDate = time.Now().Format("2006-01-02")
		}
		_ = s.UpsertAssetPrices(ctx, id, []AssetPricePoint{{
			AssetID: id,
			Date:    snapDate,
			Price:   float64(a.ManualValue) / 100.0,
		}})
	}

	return id, nil
}

// UpdateAsset updates an existing asset's editable fields.
func (s *Store) UpdateAsset(ctx context.Context, a Asset) error {
	uid := UserIDFromContext(ctx)
	cur := strings.ToUpper(strings.TrimSpace(a.Currency))
	if cur == "" {
		cur = BaseCurrencyCode
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE assets
		SET name = ?, kind = ?, ticker = ?, currency = ?, color = ?, icon = ?,
		    match_keywords = ?, initial_units = ?, initial_invested = ?, initial_date = ?, manual_value = ?
		WHERE id = ? AND user_id = ?
	`, strings.TrimSpace(a.Name), a.Kind, strings.ToUpper(strings.TrimSpace(a.Ticker)),
		cur, strings.TrimSpace(a.Color), strings.TrimSpace(a.Icon),
		strings.TrimSpace(a.MatchKeywords), a.InitialUnits, a.InitialInvested,
		strings.TrimSpace(a.InitialDate), a.ManualValue, a.ID, uid,
	)
	if err != nil {
		return fmt.Errorf("update asset %d: %w", a.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update asset rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAsset deletes an asset and unlinks any transactions or recurring rules pointing to it.
func (s *Store) DeleteAsset(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete asset: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE transactions SET asset_id = 0, asset_units = 0 WHERE asset_id = ? AND user_id = ?`, id, uid); err != nil {
		return fmt.Errorf("unlink transactions from asset: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recurring_rules SET asset_id = 0 WHERE asset_id = ? AND user_id = ?`, id, uid); err != nil {
		return fmt.Errorf("unlink recurring rules from asset: %w", err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM assets WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete asset: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete asset rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// UpdateAssetMarketPrice updates the cached spot price and optional detected currency for a market asset.
func (s *Store) UpdateAssetMarketPrice(ctx context.Context, assetID int64, price float64, currency string) error {
	uid := UserIDFromContext(ctx)
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency != "" {
		_, err := s.db.ExecContext(ctx, `
			UPDATE assets
			SET last_price = ?, currency = ?, last_price_at = CURRENT_TIMESTAMP
			WHERE id = ? AND user_id = ?
		`, price, currency, assetID, uid)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE assets
		SET last_price = ?, last_price_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ?
	`, price, assetID, uid)
	return err
}

// RecordManualAssetValue updates a manual asset's current value (in CZK cents) and appends a daily snapshot.
func (s *Store) RecordManualAssetValue(ctx context.Context, assetID int64, valueCents int64, date string) error {
	uid := UserIDFromContext(ctx)
	if strings.TrimSpace(date) == "" {
		date = time.Now().Format("2006-01-02")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin record manual value: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE assets
		SET manual_value = ?,
		    initial_date = CASE WHEN kind = 'cash' THEN ? ELSE initial_date END,
		    last_price_at = CURRENT_TIMESTAMP
		WHERE id = ? AND user_id = ?
	`, valueCents, date, assetID, uid)
	if err != nil {
		return fmt.Errorf("update manual_value: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrNotFound
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO asset_prices (asset_id, date, price) VALUES (?, ?, ?)
		ON CONFLICT(asset_id, date) DO UPDATE SET price = excluded.price
	`, assetID, date, float64(valueCents)/100.0); err != nil {
		return fmt.Errorf("upsert manual snapshot: %w", err)
	}
	return tx.Commit()
}

// UpsertAssetPrices stores historical price/value points for an asset.
func (s *Store) UpsertAssetPrices(ctx context.Context, assetID int64, points []AssetPricePoint) error {
	if len(points) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert asset prices: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO asset_prices (asset_id, date, price) VALUES (?, ?, ?)
		ON CONFLICT(asset_id, date) DO UPDATE SET price = excluded.price
	`)
	if err != nil {
		return fmt.Errorf("prepare upsert asset prices: %w", err)
	}
	defer stmt.Close()

	for _, p := range points {
		if p.Date == "" || p.Price <= 0 {
			continue
		}
		if _, err := stmt.ExecContext(ctx, assetID, p.Date, p.Price); err != nil {
			return fmt.Errorf("exec upsert asset price: %w", err)
		}
	}
	return tx.Commit()
}

// ListAssetPrices returns historical price/value points for an asset ordered by date ascending.
func (s *Store) ListAssetPrices(ctx context.Context, assetID int64, fromDate string) ([]AssetPricePoint, error) {
	query := `SELECT asset_id, date, price FROM asset_prices WHERE asset_id = ?`
	args := []any{assetID}
	if fromDate != "" {
		query += ` AND date >= ?`
		args = append(args, fromDate)
	}
	query += ` ORDER BY date ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list asset prices: %w", err)
	}
	defer rows.Close()

	var pts []AssetPricePoint
	for rows.Next() {
		var p AssetPricePoint
		if err := rows.Scan(&p.AssetID, &p.Date, &p.Price); err != nil {
			return nil, fmt.Errorf("scan asset price: %w", err)
		}
		pts = append(pts, p)
	}
	return pts, rows.Err()
}

// ListAssetTransactions returns all transactions linked to the given asset ordered by date ascending.
func (s *Store) ListAssetTransactions(ctx context.Context, assetID int64) ([]Transaction, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT tr.id, tr.amount, tr.type, tr.category_id, tr.date, tr.note, tr.created_at,
		       tr.original_amount, tr.original_currency, tr.exchange_rate,
		       tr.asset_id, tr.asset_units,
		       c.name, c.color, c.icon
		FROM transactions tr
		JOIN categories c ON c.id = tr.category_id
		WHERE tr.user_id = ? AND tr.asset_id = ?
		ORDER BY tr.date ASC, tr.id ASC
	`, uid, assetID)
	if err != nil {
		return nil, fmt.Errorf("list asset transactions: %w", err)
	}
	defer rows.Close()

	var txs []Transaction
	for rows.Next() {
		var tr Transaction
		var createdAtRaw string
		if err := rows.Scan(
			&tr.ID, &tr.Amount, &tr.Type, &tr.CategoryID, &tr.Date, &tr.Note, &createdAtRaw,
			&tr.OriginalAmount, &tr.OriginalCurrency, &tr.ExchangeRate,
			&tr.AssetID, &tr.AssetUnits,
			&tr.CategoryName, &tr.CategoryColor, &tr.CategoryIcon,
		); err != nil {
			return nil, fmt.Errorf("scan asset transaction: %w", err)
		}
		tr.CreatedAt = parseSQLiteTime(createdAtRaw)
		txs = append(txs, tr)
	}
	return txs, rows.Err()
}

// MatchAssetByNote returns the first asset whose ticker, name, or comma-separated match_keywords
// matches the given transfer note (case-insensitive substring match).
func (s *Store) MatchAssetByNote(ctx context.Context, note string) (Asset, bool, error) {
	noteLower := strings.ToLower(strings.TrimSpace(note))
	if noteLower == "" {
		return Asset{}, false, nil
	}
	assets, err := s.ListAssets(ctx)
	if err != nil {
		return Asset{}, false, err
	}
	for _, a := range assets {
		if AssetMatchesNote(a, noteLower) {
			return a, true, nil
		}
	}
	return Asset{}, false, nil
}

// AssetMatchesNote checks whether a lowercased note matches an asset's keywords, ticker, or name.
func AssetMatchesNote(a Asset, noteLower string) bool {
	if noteLower == "" {
		return false
	}
	if a.Ticker != "" && strings.Contains(noteLower, strings.ToLower(a.Ticker)) {
		return true
	}
	if a.Name != "" && strings.Contains(noteLower, strings.ToLower(a.Name)) {
		return true
	}
	for _, kw := range strings.Split(a.MatchKeywords, ",") {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if len(kw) >= 2 && strings.Contains(noteLower, kw) {
			return true
		}
	}
	return false
}

// AutoLinkAssetTransfers scans unlinked transfer transactions for the current user
// and links those whose note matches the asset's keywords/ticker/name.
// If fromDate is non-empty, only transfers on or after fromDate are linked.
func (s *Store) AutoLinkAssetTransfers(ctx context.Context, a Asset, fromDate string) (int, error) {
	uid := UserIDFromContext(ctx)
	query := `
		SELECT id, note
		FROM transactions
		WHERE user_id = ? AND type = 'transfer' AND asset_id = 0
	`
	args := []any{uid}
	if fromDate != "" {
		query += ` AND date >= ?`
		args = append(args, fromDate)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("query unlinked transfers: %w", err)
	}

	var matchedIDs []int64
	for rows.Next() {
		var id int64
		var note string
		if err := rows.Scan(&id, &note); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan unlinked transfer: %w", err)
		}
		if AssetMatchesNote(a, strings.ToLower(strings.TrimSpace(note))) {
			matchedIDs = append(matchedIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	if len(matchedIDs) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin auto-link transfers: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, id := range matchedIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE transactions SET asset_id = ? WHERE id = ? AND user_id = ?`, a.ID, id, uid); err != nil {
			return 0, fmt.Errorf("link transfer %d: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit auto-link transfers: %w", err)
	}
	return len(matchedIDs), nil
}

// IsTransferIn returns true when a transfer category represents money coming back IN (sell/withdrawal).
func IsTransferIn(categoryName string) bool {
	lower := strings.ToLower(strings.TrimSpace(categoryName))
	if strings.Contains(lower, "out") || strings.Contains(lower, "invest") || strings.Contains(lower, "buy") {
		return false
	}
	return strings.Contains(lower, "in") || strings.Contains(lower, "sell") || strings.Contains(lower, "withdraw")
}

// CashflowDelta represents a single date's net cash impact in base currency cents.
type CashflowDelta struct {
	Date  string
	Delta int64
}

// ListCashflowDeltasAfter returns per-date net operating cash deltas for all transactions
// strictly after afterDate (+income, -expense, +transfer_in, -transfer_out).
func (s *Store) ListCashflowDeltasAfter(ctx context.Context, afterDate string) ([]CashflowDelta, error) {
	uid := UserIDFromContext(ctx)
	query := `
		SELECT tr.date, tr.type, tr.amount, c.name
		FROM transactions tr
		JOIN categories c ON c.id = tr.category_id
		WHERE tr.user_id = ?
	`
	args := []any{uid}
	if strings.TrimSpace(afterDate) != "" {
		query += ` AND tr.date > ?`
		args = append(args, afterDate)
	}
	query += ` ORDER BY tr.date ASC, tr.id ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list cashflow deltas: %w", err)
	}
	defer rows.Close()

	var result []CashflowDelta
	for rows.Next() {
		var date, txType, catName string
		var amount int64
		if err := rows.Scan(&date, &txType, &amount, &catName); err != nil {
			return nil, fmt.Errorf("scan cashflow delta: %w", err)
		}
		var delta int64
		switch txType {
		case TypeIncome:
			delta = amount
		case TypeExpense:
			delta = -amount
		case TypeTransfer:
			if IsTransferIn(catName) {
				delta = amount
			} else {
				delta = -amount
			}
		}
		if len(result) > 0 && result[len(result)-1].Date == date {
			result[len(result)-1].Delta += delta
		} else {
			result = append(result, CashflowDelta{Date: date, Delta: delta})
		}
	}
	return result, rows.Err()
}
