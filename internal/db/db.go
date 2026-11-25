package db

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database connection and exposes domain queries.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at dbPath, configures pragmas,
// runs automatic migrations, and seeds default data if the database is empty.
func Open(dbPath string) (*Store, error) {
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}

	// Single connection avoids SQLITE_BUSY lock contention and guarantees
	// per-connection PRAGMAs (such as foreign_keys) apply everywhere,
	// including for in-memory databases used in tests.
	sqlDB.SetMaxOpenConns(1)

	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite database: %w", err)
	}

	if _, err := sqlDB.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}

	if dbPath != ":memory:" {
		if _, err := sqlDB.Exec(`PRAGMA journal_mode = WAL;`); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("enable WAL mode: %w", err)
		}
		if _, err := sqlDB.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("set busy timeout: %w", err)
		}
	}

	store := &Store{db: sqlDB}

	if err := store.migrate(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	if err := store.seedIfEmpty(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("seed database: %w", err)
	}

	return store, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// DB returns the underlying *sql.DB for advanced usage or testing.
func (s *Store) DB() *sql.DB {
	return s.db
}
