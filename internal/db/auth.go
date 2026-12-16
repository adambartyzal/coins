package db

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type userIDContextKey struct{}

// WithUserID returns a derived context carrying the authenticated user's ID.
func WithUserID(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, userIDContextKey{}, userID)
}

// UserIDFromContext returns the user ID stored in ctx, or 0 if unset.
func UserIDFromContext(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	if id, ok := ctx.Value(userIDContextKey{}).(int64); ok {
		return id
	}
	return 0
}

const (
	pbkdf2Iterations = 210000
	pbkdf2KeyLen     = 32
	pbkdf2SaltLen    = 16
)

func hashPassword(password string) (string, error) {
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", fmt.Errorf("derive key: %w", err)
	}
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdf2Iterations, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil {
		return false
	}
	actual, err := pbkdf2.Key(sha256.New, password, salt, iters, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// CountUsers returns the total number of registered users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

// CreateUser registers a new user account.
// If legacy unowned data (user_id = 0) exists (e.g. upgrading a single-user DB),
// it is automatically claimed by this user; otherwise default starter categories
// and tags are seeded for the new account.
func (s *Store) CreateUser(ctx context.Context, email, password string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	hash, err := hashPassword(password)
	if err != nil {
		return User{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, fmt.Errorf("begin create user tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO users (email, password_hash) VALUES (?, ?)`,
		email, hash,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return User{}, ErrDuplicateEmail
		}
		return User{}, fmt.Errorf("insert user: %w", err)
	}
	userID, err := res.LastInsertId()
	if err != nil {
		return User{}, fmt.Errorf("get user id: %w", err)
	}

	// Check if there is legacy unowned data (user_id = 0) to claim.
	var legacyCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM categories WHERE user_id = 0`).Scan(&legacyCount); err != nil {
		return User{}, fmt.Errorf("check legacy data: %w", err)
	}

	if legacyCount > 0 {
		for _, q := range []string{
			`UPDATE categories SET user_id = ? WHERE user_id = 0`,
			`UPDATE tags SET user_id = ? WHERE user_id = 0`,
			`UPDATE transactions SET user_id = ? WHERE user_id = 0`,
			`UPDATE recurring_rules SET user_id = ? WHERE user_id = 0`,
		} {
			if _, err := tx.ExecContext(ctx, q, userID); err != nil {
				return User{}, fmt.Errorf("claim legacy data: %w", err)
			}
		}
		// Copy legacy display currency setting if present.
		var curCode string
		if err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'currency'`).Scan(&curCode); err == nil && curCode != "" {
			_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO user_settings (user_id, key, value) VALUES (?, 'currency', ?)`, userID, curCode)
		}
	} else {
		if err := seedStarterDataForUserTx(ctx, tx, userID); err != nil {
			return User{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return User{}, fmt.Errorf("commit create user tx: %w", err)
	}

	return User{
		ID:        userID,
		Email:     email,
		CreatedAt: time.Now(),
	}, nil
}

// AuthenticateUser verifies email + password and returns the user.
func (s *Store) AuthenticateUser(ctx context.Context, email, password string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var u User
	var hash string
	var createdAtRaw string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, email, password_hash, created_at FROM users WHERE email = ?`,
		email,
	).Scan(&u.ID, &u.Email, &hash, &createdAtRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, fmt.Errorf("lookup user: %w", err)
	}
	if !verifyPassword(password, hash) {
		return User{}, ErrInvalidCredentials
	}
	u.CreatedAt = parseSQLiteTime(createdAtRaw)
	return u, nil
}

// CreateSession generates a cryptographically random session token for userID.
func (s *Store) CreateSession(ctx context.Context, userID int64, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	token := hex.EncodeToString(raw)
	expiresAt := time.Now().UTC().Add(ttl).Format("2006-01-02 15:04:05")

	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO sessions (token, user_id, expires_at) VALUES (?, ?, ?)`,
		token, userID, expiresAt,
	); err != nil {
		return "", fmt.Errorf("insert session: %w", err)
	}
	return token, nil
}

// GetUserBySession returns the authenticated user for a valid, non-expired session token.
func (s *Store) GetUserBySession(ctx context.Context, token string) (User, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return User{}, ErrNotFound
	}

	var u User
	var expiresRaw, createdRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.created_at, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token = ?
	`, token).Scan(&u.ID, &u.Email, &createdRaw, &expiresRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("lookup session: %w", err)
	}

	expiresAt := parseSQLiteTime(expiresRaw)
	if !expiresAt.IsZero() && time.Now().UTC().After(expiresAt) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
		return User{}, ErrNotFound
	}

	u.CreatedAt = parseSQLiteTime(createdRaw)
	return u, nil
}

// DeleteSession invalidates a session token.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
	return err
}

func seedStarterDataForUserTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	starterCategories := []seedCategory{
		{name: "Groceries", catType: TypeExpense, color: "#2ecc71", icon: "🛒", monthlyBudget: 0},
		{name: "Dining Out", catType: TypeExpense, color: "#e67e22", icon: "🍔", monthlyBudget: 0},
		{name: "Housing & Rent", catType: TypeExpense, color: "#3498db", icon: "🏠", monthlyBudget: 0},
		{name: "Transport", catType: TypeExpense, color: "#9b59b6", icon: "🚇", monthlyBudget: 0},
		{name: "Utilities", catType: TypeExpense, color: "#1abc9c", icon: "💡", monthlyBudget: 0},
		{name: "Entertainment", catType: TypeExpense, color: "#e74c3c", icon: "🎬", monthlyBudget: 0},
		{name: "Shopping", catType: TypeExpense, color: "#f39c12", icon: "🛍️", monthlyBudget: 0},
		{name: "Health", catType: TypeExpense, color: "#e84393", icon: "💊", monthlyBudget: 0},
		{name: "Salary", catType: TypeIncome, color: "#27ae60", icon: "💼", monthlyBudget: 0},
		{name: "Freelance", catType: TypeIncome, color: "#16a085", icon: "💻", monthlyBudget: 0},
		{name: "Transfer", catType: TypeTransfer, color: "#64748b", icon: "🔄", monthlyBudget: 0},
	}
	for _, c := range starterCategories {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO categories (user_id, name, type, color, icon, monthly_budget) VALUES (?, ?, ?, ?, ?, ?)`,
			userID, c.name, c.catType, c.color, c.icon, c.monthlyBudget,
		); err != nil {
			return fmt.Errorf("seed starter category %q: %w", c.name, err)
		}
	}

	starterTags := []string{"recurring", "essential", "work", "weekend", "online", "subscription"}
	for _, name := range starterTags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tags (user_id, name) VALUES (?, ?)`, userID, name); err != nil {
			return fmt.Errorf("seed starter tag %q: %w", name, err)
		}
	}
	return nil
}
