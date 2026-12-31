package db

import (
	"database/sql"
	"fmt"
	"strings"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS sessions (
	token TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS api_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL DEFAULT 'iOS Shortcut',
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL DEFAULT '',
	last_used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS categories (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
	color TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	monthly_budget INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS tags (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	UNIQUE(user_id, name)
);

CREATE TABLE IF NOT EXISTS transactions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	amount INTEGER NOT NULL CHECK(amount > 0),
	type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
	category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
	date TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	original_amount INTEGER NOT NULL DEFAULT 0,
	original_currency TEXT NOT NULL DEFAULT '',
	exchange_rate REAL NOT NULL DEFAULT 1.0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS transaction_tags (
	transaction_id INTEGER NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
	tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
	PRIMARY KEY (transaction_id, tag_id)
);

CREATE TABLE IF NOT EXISTS recurring_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	amount INTEGER NOT NULL CHECK(amount > 0),
	type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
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

CREATE TABLE IF NOT EXISTS user_settings (
	user_id INTEGER NOT NULL,
	key TEXT NOT NULL,
	value TEXT NOT NULL,
	PRIMARY KEY (user_id, key)
);

CREATE TABLE IF NOT EXISTS exchange_rates (
	date TEXT NOT NULL,
	from_currency TEXT NOT NULL,
	to_currency TEXT NOT NULL,
	rate REAL NOT NULL,
	PRIMARY KEY (date, from_currency, to_currency)
);

CREATE TABLE IF NOT EXISTS assets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	kind TEXT NOT NULL CHECK(kind IN ('etf', 'crypto', 'manual', 'cash')),
	ticker TEXT NOT NULL DEFAULT '',
	currency TEXT NOT NULL DEFAULT 'CZK',
	color TEXT NOT NULL DEFAULT '#3b82f6',
	icon TEXT NOT NULL DEFAULT '📈',
	match_keywords TEXT NOT NULL DEFAULT '',
	initial_units REAL NOT NULL DEFAULT 0,
	initial_invested INTEGER NOT NULL DEFAULT 0,
	initial_date TEXT NOT NULL DEFAULT '',
	manual_value INTEGER NOT NULL DEFAULT 0,
	last_price REAL NOT NULL DEFAULT 0,
	last_price_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS asset_prices (
	asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	date TEXT NOT NULL,
	price REAL NOT NULL,
	PRIMARY KEY (asset_id, date)
);

CREATE INDEX IF NOT EXISTS idx_transactions_date ON transactions(date);
CREATE INDEX IF NOT EXISTS idx_transactions_type_date ON transactions(type, date);
CREATE INDEX IF NOT EXISTS idx_transactions_category_id ON transactions(category_id);
CREATE INDEX IF NOT EXISTS idx_transaction_tags_tag_id ON transaction_tags(tag_id);
CREATE INDEX IF NOT EXISTS idx_recurring_rules_due ON recurring_rules(active, next_date);
CREATE INDEX IF NOT EXISTS idx_recurring_rules_category_id ON recurring_rules(category_id);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user_id ON api_tokens(user_id);
CREATE INDEX IF NOT EXISTS idx_assets_user_id ON assets(user_id);
CREATE INDEX IF NOT EXISTS idx_asset_prices_asset_date ON asset_prices(asset_id, date);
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
		{"categories", "user_id", `ALTER TABLE categories ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0`},
		{"tags", "user_id", `ALTER TABLE tags ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0`},
		{"transactions", "user_id", `ALTER TABLE transactions ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0`},
		{"recurring_rules", "user_id", `ALTER TABLE recurring_rules ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0`},
		{"currencies", "rate_to_base", `ALTER TABLE currencies ADD COLUMN rate_to_base REAL NOT NULL DEFAULT 1.0`},
		{"transactions", "asset_id", `ALTER TABLE transactions ADD COLUMN asset_id INTEGER NOT NULL DEFAULT 0`},
		{"transactions", "asset_units", `ALTER TABLE transactions ADD COLUMN asset_units REAL NOT NULL DEFAULT 0`},
		{"recurring_rules", "asset_id", `ALTER TABLE recurring_rules ADD COLUMN asset_id INTEGER NOT NULL DEFAULT 0`},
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

	// Ensure user_id indexes exist after column migrations.
	_, _ = tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_categories_user_id ON categories(user_id);
		CREATE INDEX IF NOT EXISTS idx_tags_user_id ON tags(user_id);
		CREATE INDEX IF NOT EXISTS idx_transactions_user_date ON transactions(user_id, date);
		CREATE INDEX IF NOT EXISTS idx_recurring_rules_user_due ON recurring_rules(user_id, active, next_date);
	`)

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

	// Migrate legacy tags table from global UNIQUE(name) to UNIQUE(user_id, name) if needed.
	if err := s.migrateTagsUniqueConstraint(); err != nil {
		return err
	}

	// Migrate legacy CHECK(type IN ('expense', 'income')) tables to also allow 'transfer'.
	if err := s.migrateTransferTypeChecks(); err != nil {
		return err
	}

	// Migrate assets table CHECK constraint to also allow 'cash'.
	if err := s.migrateAssetKindCash(); err != nil {
		return err
	}
	return nil
}

func (s *Store) migrateTransferTypeChecks() error {
	var catSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'categories'`).Scan(&catSQL); err != nil {
		return nil
	}
	if strings.Contains(strings.ToLower(catSQL), "'transfer'") {
		return nil
	}

	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF;`); err != nil {
		return fmt.Errorf("disable fk for transfer migration: %w", err)
	}
	defer func() {
		_, _ = s.db.Exec(`PRAGMA foreign_keys = ON;`)
	}()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin transfer migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		CREATE TABLE categories_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL,
			type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
			color TEXT NOT NULL,
			icon TEXT NOT NULL DEFAULT '',
			monthly_budget INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO categories_new (id, user_id, name, type, color, icon, monthly_budget)
		SELECT id, user_id, name, type, color, icon, monthly_budget FROM categories;
		DROP TABLE categories;
		ALTER TABLE categories_new RENAME TO categories;
		CREATE INDEX IF NOT EXISTS idx_categories_user_id ON categories(user_id);

		CREATE TABLE transactions_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			amount INTEGER NOT NULL CHECK(amount > 0),
			type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
			category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
			date TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			original_amount INTEGER NOT NULL DEFAULT 0,
			original_currency TEXT NOT NULL DEFAULT '',
			exchange_rate REAL NOT NULL DEFAULT 1.0,
			asset_id INTEGER NOT NULL DEFAULT 0,
			asset_units REAL NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO transactions_new (id, user_id, amount, type, category_id, date, note, original_amount, original_currency, exchange_rate, asset_id, asset_units, created_at)
		SELECT id, user_id, amount, type, category_id, date, note, original_amount, original_currency, exchange_rate, asset_id, asset_units, created_at FROM transactions;
		DROP TABLE transactions;
		ALTER TABLE transactions_new RENAME TO transactions;
		CREATE INDEX IF NOT EXISTS idx_transactions_date ON transactions(date);
		CREATE INDEX IF NOT EXISTS idx_transactions_type_date ON transactions(type, date);
		CREATE INDEX IF NOT EXISTS idx_transactions_category_id ON transactions(category_id);
		CREATE INDEX IF NOT EXISTS idx_transactions_user_date ON transactions(user_id, date);

		CREATE TABLE recurring_rules_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			amount INTEGER NOT NULL CHECK(amount > 0),
			type TEXT NOT NULL CHECK(type IN ('expense', 'income', 'transfer')),
			category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
			frequency TEXT NOT NULL CHECK(frequency IN ('weekly', 'monthly', 'yearly')),
			next_date TEXT NOT NULL,
			end_date TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			active INTEGER NOT NULL DEFAULT 1,
			asset_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO recurring_rules_new (id, user_id, amount, type, category_id, frequency, next_date, end_date, note, active, asset_id, created_at)
		SELECT id, user_id, amount, type, category_id, frequency, next_date, end_date, note, active, asset_id, created_at FROM recurring_rules;
		DROP TABLE recurring_rules;
		ALTER TABLE recurring_rules_new RENAME TO recurring_rules;
		CREATE INDEX IF NOT EXISTS idx_recurring_rules_due ON recurring_rules(active, next_date);
		CREATE INDEX IF NOT EXISTS idx_recurring_rules_category_id ON recurring_rules(category_id);
		CREATE INDEX IF NOT EXISTS idx_recurring_rules_user_due ON recurring_rules(user_id, active, next_date);
	`); err != nil {
		return fmt.Errorf("migrate transfer type checks: %w", err)
	}
	return tx.Commit()
}

func (s *Store) migrateAssetKindCash() error {
	var assetSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'assets'`).Scan(&assetSQL); err != nil {
		return nil
	}
	if strings.Contains(strings.ToLower(assetSQL), "'cash'") {
		return nil
	}

	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF;`); err != nil {
		return fmt.Errorf("disable fk for asset cash migration: %w", err)
	}
	defer func() {
		_, _ = s.db.Exec(`PRAGMA foreign_keys = ON;`)
	}()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin asset cash migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		CREATE TABLE assets_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL,
			kind TEXT NOT NULL CHECK(kind IN ('etf', 'crypto', 'manual', 'cash')),
			ticker TEXT NOT NULL DEFAULT '',
			currency TEXT NOT NULL DEFAULT 'CZK',
			color TEXT NOT NULL DEFAULT '#3b82f6',
			icon TEXT NOT NULL DEFAULT '📈',
			match_keywords TEXT NOT NULL DEFAULT '',
			initial_units REAL NOT NULL DEFAULT 0,
			initial_invested INTEGER NOT NULL DEFAULT 0,
			initial_date TEXT NOT NULL DEFAULT '',
			manual_value INTEGER NOT NULL DEFAULT 0,
			last_price REAL NOT NULL DEFAULT 0,
			last_price_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO assets_new (id, user_id, name, kind, ticker, currency, color, icon, match_keywords, initial_units, initial_invested, initial_date, manual_value, last_price, last_price_at, created_at)
		SELECT id, user_id, name, kind, ticker, currency, color, icon, match_keywords, initial_units, initial_invested, initial_date, manual_value, last_price, last_price_at, created_at FROM assets;
		DROP TABLE assets;
		ALTER TABLE assets_new RENAME TO assets;
		CREATE INDEX IF NOT EXISTS idx_assets_user_id ON assets(user_id);
	`); err != nil {
		return fmt.Errorf("migrate assets cash kind: %w", err)
	}
	return tx.Commit()
}

func (s *Store) migrateTagsUniqueConstraint() error {
	var createSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'tags'`).Scan(&createSQL); err != nil {
		return nil
	}
	// If the table already has UNIQUE(user_id, name), nothing to do.
	if strings.Contains(strings.ToLower(createSQL), "unique(user_id") {
		return nil
	}

	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF;`); err != nil {
		return fmt.Errorf("disable fk for tags migration: %w", err)
	}
	defer func() {
		_, _ = s.db.Exec(`PRAGMA foreign_keys = ON;`)
	}()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tags migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		CREATE TABLE tags_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL,
			UNIQUE(user_id, name)
		);
		INSERT INTO tags_new (id, user_id, name) SELECT id, user_id, name FROM tags;
		DROP TABLE tags;
		ALTER TABLE tags_new RENAME TO tags;
		CREATE INDEX IF NOT EXISTS idx_tags_user_id ON tags(user_id);
	`); err != nil {
		return fmt.Errorf("migrate tags unique constraint: %w", err)
	}
	return tx.Commit()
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
