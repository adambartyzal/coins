package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var defaultCurrency = Currency{
	Code:       "CZK",
	Symbol:     "Kč",
	Position:   CurrencyPosAfter,
	RateToBase: 1.0,
}

// ListCurrencies returns all configured currencies ordered by code.
func (s *Store) ListCurrencies(ctx context.Context) ([]Currency, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT code, symbol, position, rate_to_base
		FROM currencies
		ORDER BY code ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list currencies: %w", err)
	}
	defer rows.Close()

	var list []Currency
	for rows.Next() {
		var c Currency
		if err := rows.Scan(&c.Code, &c.Symbol, &c.Position, &c.RateToBase); err != nil {
			return nil, fmt.Errorf("scan currency: %w", err)
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// GetCurrency retrieves a single currency by its code.
func (s *Store) GetCurrency(ctx context.Context, code string) (Currency, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	var c Currency
	err := s.db.QueryRowContext(
		ctx,
		`SELECT code, symbol, position, rate_to_base FROM currencies WHERE code = ?`,
		code,
	).Scan(&c.Code, &c.Symbol, &c.Position, &c.RateToBase)
	if errors.Is(err, sql.ErrNoRows) {
		return Currency{}, ErrNotFound
	}
	if err != nil {
		return Currency{}, fmt.Errorf("get currency %q: %w", code, err)
	}
	return c, nil
}

// GetActiveCurrency returns the currently selected currency from settings (defaulting to CZK).
func (s *Store) GetActiveCurrency(ctx context.Context) (Currency, error) {
	var code string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'currency'`).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultCurrency, nil
	}
	if err != nil {
		return defaultCurrency, fmt.Errorf("get active currency setting: %w", err)
	}

	c, err := s.GetCurrency(ctx, code)
	if errors.Is(err, ErrNotFound) {
		return defaultCurrency, nil
	}
	if err != nil {
		return defaultCurrency, err
	}
	return c, nil
}

// SetActiveCurrency sets the active currency in settings after verifying it exists.
func (s *Store) SetActiveCurrency(ctx context.Context, code string) (Currency, error) {
	c, err := s.GetCurrency(ctx, code)
	if err != nil {
		return Currency{}, err
	}

	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO settings (key, value) VALUES ('currency', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		c.Code,
	); err != nil {
		return Currency{}, fmt.Errorf("save active currency: %w", err)
	}
	return c, nil
}

// CreateCurrency adds a new currency option to settings.
func (s *Store) CreateCurrency(ctx context.Context, c Currency) error {
	c.Code = strings.ToUpper(strings.TrimSpace(c.Code))
	c.Symbol = strings.TrimSpace(c.Symbol)
	if c.Position != CurrencyPosBefore && c.Position != CurrencyPosAfter {
		c.Position = CurrencyPosAfter
	}
	if c.RateToBase <= 0 {
		c.RateToBase = 1.0
	}

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO currencies (code, symbol, position, rate_to_base) VALUES (?, ?, ?, ?)`,
		c.Code, c.Symbol, c.Position, c.RateToBase,
	)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unique") || strings.Contains(lower, "primary key") {
			return ErrDuplicateCurrency
		}
		return fmt.Errorf("create currency: %w", err)
	}
	return nil
}

// DeleteCurrency removes a currency unless it is currently active.
func (s *Store) DeleteCurrency(ctx context.Context, code string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	active, err := s.GetActiveCurrency(ctx)
	if err != nil {
		return err
	}
	if active.Code == code {
		return ErrCurrencyInUse
	}

	res, err := s.db.ExecContext(ctx, `DELETE FROM currencies WHERE code = ?`, code)
	if err != nil {
		return fmt.Errorf("delete currency: %w", err)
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

// GetCachedRate looks up a cached exchange rate for (date, from, to).
func (s *Store) GetCachedRate(ctx context.Context, date, from, to string) (float64, bool, error) {
	var rate float64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT rate FROM exchange_rates WHERE date = ? AND from_currency = ? AND to_currency = ?`,
		date, strings.ToUpper(from), strings.ToUpper(to),
	).Scan(&rate)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("get cached rate: %w", err)
	}
	return rate, true, nil
}

// SaveCachedRate stores an exchange rate in the SQLite cache.
func (s *Store) SaveCachedRate(ctx context.Context, date, from, to string, rate float64) error {
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO exchange_rates (date, from_currency, to_currency, rate)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(date, from_currency, to_currency) DO UPDATE SET rate = excluded.rate`,
		date, strings.ToUpper(from), strings.ToUpper(to), rate,
	)
	if err != nil {
		return fmt.Errorf("save cached rate: %w", err)
	}
	return nil
}
