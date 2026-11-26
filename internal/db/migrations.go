package db

import (
	"database/sql"
	"fmt"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS categories (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('expense', 'income')),
	color TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	monthly_budget INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS tags (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS transactions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	amount INTEGER NOT NULL CHECK(amount > 0),
	type TEXT NOT NULL CHECK(type IN ('expense', 'income')),
	category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
	date TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS transaction_tags (
	transaction_id INTEGER NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
	tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
	PRIMARY KEY (transaction_id, tag_id)
);

CREATE TABLE IF NOT EXISTS recurring_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	amount INTEGER NOT NULL CHECK(amount > 0),
	type TEXT NOT NULL CHECK(type IN ('expense', 'income')),
	category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
	frequency TEXT NOT NULL CHECK(frequency IN ('weekly', 'monthly', 'yearly')),
	next_date TEXT NOT NULL,
	end_date TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	active INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS recurring_rule_tags (
	rule_id INTEGER NOT NULL REFERENCES recurring_rules(id) ON DELETE CASCADE,
	tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
	PRIMARY KEY (rule_id, tag_id)
);

CREATE TABLE IF NOT EXISTS currencies (
	code TEXT PRIMARY KEY,
	symbol TEXT NOT NULL,
	position TEXT NOT NULL DEFAULT 'after' CHECK(position IN ('before', 'after')),
	rate_to_base REAL NOT NULL DEFAULT 1.0
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS exchange_rates (
	date TEXT NOT NULL,
	from_currency TEXT NOT NULL,
	to_currency TEXT NOT NULL,
	rate REAL NOT NULL,
	PRIMARY KEY (date, from_currency, to_currency)
);

CREATE INDEX IF NOT EXISTS idx_transactions_date ON transactions(date);
CREATE INDEX IF NOT EXISTS idx_transactions_type_date ON transactions(type, date);
CREATE INDEX IF NOT EXISTS idx_transactions_category_id ON transactions(category_id);
CREATE INDEX IF NOT EXISTS idx_transaction_tags_tag_id ON transaction_tags(tag_id);
CREATE INDEX IF NOT EXISTS idx_recurring_rules_due ON recurring_rules(active, next_date);
CREATE INDEX IF NOT EXISTS idx_recurring_rules_category_id ON recurring_rules(category_id);
`

func (s *Store) migrate() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin migration tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("execute schema: %w", err)
	}

	// Incremental column migrations for existing databases.
	alterColumns := []struct {
		table  string
		column string
		ddl    string
	}{
		{"currencies", "rate_to_base", `ALTER TABLE currencies ADD COLUMN rate_to_base REAL NOT NULL DEFAULT 1.0`},
		{"transactions", "original_amount", `ALTER TABLE transactions ADD COLUMN original_amount INTEGER NOT NULL DEFAULT 0`},
		{"transactions", "original_currency", `ALTER TABLE transactions ADD COLUMN original_currency TEXT NOT NULL DEFAULT ''`},
		{"transactions", "exchange_rate", `ALTER TABLE transactions ADD COLUMN exchange_rate REAL NOT NULL DEFAULT 1.0`},
	}
	for _, m := range alterColumns {
		hasCol, err := columnExistsTx(tx, m.table, m.column)
		if err != nil {
			return err
		}
		if !hasCol {
			if _, err := tx.Exec(m.ddl); err != nil {
				return fmt.Errorf("add column %s.%s: %w", m.table, m.column, err)
			}
		}
	}

	// Seed default currencies and active currency setting after column migrations.
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO currencies (code, symbol, position, rate_to_base) VALUES
			('CZK', 'Kč', 'after', 1.0),
			('USD', '$', 'before', 23.0),
			('EUR', '€', 'after', 25.0);
		INSERT OR IGNORE INTO settings (key, value) VALUES
			('currency', 'CZK');
	`); err != nil {
		return fmt.Errorf("seed default currencies: %w", err)
	}

	// Ensure default fallback rates are populated on migrated databases.
	_, _ = tx.Exec(`UPDATE currencies SET rate_to_base = 23.0 WHERE code = 'USD' AND rate_to_base = 1.0`)
	_, _ = tx.Exec(`UPDATE currencies SET rate_to_base = 25.0 WHERE code = 'EUR' AND rate_to_base = 1.0`)

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration tx: %w", err)
	}
	return nil
}

func columnExistsTx(tx interface {
	Query(string, ...any) (*sql.Rows, error)
}, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, fmt.Errorf("scan table_info(%s): %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}
