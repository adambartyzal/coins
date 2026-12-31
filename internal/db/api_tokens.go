package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	settingShortcutCategoryID = "shortcut_category_id"
	settingShortcutTagID      = "shortcut_tag_id"
)

func hashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateAPIToken generates a new random API token for the authenticated user,
// stores only its SHA-256 hash, and returns the raw token once alongside metadata.
func (s *Store) CreateAPIToken(ctx context.Context, name string) (string, APIToken, error) {
	uid := UserIDFromContext(ctx)
	if uid <= 0 {
		return "", APIToken{}, ErrInvalidCredentials
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "iOS Shortcut"
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", APIToken{}, fmt.Errorf("generate api token: %w", err)
	}
	rawToken := "coins_" + hex.EncodeToString(buf)
	prefix := rawToken[:14] + "..."
	tokenHash := hashAPIToken(rawToken)

	res, err := s.db.ExecContext(
		ctx,
		`INSERT INTO api_tokens (user_id, name, token_hash, token_prefix) VALUES (?, ?, ?, ?)`,
		uid, name, tokenHash, prefix,
	)
	if err != nil {
		return "", APIToken{}, fmt.Errorf("insert api token: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", APIToken{}, fmt.Errorf("api token last insert id: %w", err)
	}

	return rawToken, APIToken{
		ID:          id,
		UserID:      uid,
		Name:        name,
		TokenPrefix: prefix,
		CreatedAt:   time.Now(),
	}, nil
}

// AuthenticateAPIToken validates a raw bearer token and returns its owning user.
func (s *Store) AuthenticateAPIToken(ctx context.Context, rawToken string) (User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return User{}, ErrInvalidCredentials
	}
	tokenHash := hashAPIToken(rawToken)

	var tokenID int64
	var u User
	err := s.db.QueryRowContext(
		ctx,
		`SELECT t.id, u.id, u.email, u.created_at
		 FROM api_tokens t
		 JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = ?`,
		tokenHash,
	).Scan(&tokenID, &u.ID, &u.Email, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, fmt.Errorf("authenticate api token: %w", err)
	}

	_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = CURRENT_TIMESTAMP WHERE id = ?`, tokenID)
	return u, nil
}

// ListAPITokens returns all API tokens owned by the authenticated user.
func (s *Store) ListAPITokens(ctx context.Context) ([]APIToken, error) {
	uid := UserIDFromContext(ctx)
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, user_id, name, token_prefix, last_used_at, created_at
		 FROM api_tokens
		 WHERE user_id = ?
		 ORDER BY created_at DESC, id DESC`,
		uid,
	)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer rows.Close()

	var tokens []APIToken
	for rows.Next() {
		var t APIToken
		var lastUsed sql.NullTime
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenPrefix, &lastUsed, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan api token: %w", err)
		}
		if lastUsed.Valid {
			tm := lastUsed.Time
			t.LastUsedAt = &tm
		}
		tokens = append(tokens, t)
	}
	return tokens, rows.Err()
}

// DeleteAPIToken revokes an API token belonging to the authenticated user.
func (s *Store) DeleteAPIToken(ctx context.Context, id int64) error {
	uid := UserIDFromContext(ctx)
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return fmt.Errorf("delete api token %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete api token rows affected: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// GetShortcutSettings returns the user's configured default category and tag for iOS Shortcuts.
func (s *Store) GetShortcutSettings(ctx context.Context) (ShortcutSettings, error) {
	uid := UserIDFromContext(ctx)
	var cfg ShortcutSettings

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT key, value FROM user_settings WHERE user_id = ? AND key IN (?, ?)`,
		uid, settingShortcutCategoryID, settingShortcutTagID,
	)
	if err != nil {
		return cfg, fmt.Errorf("get shortcut settings: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return cfg, fmt.Errorf("scan shortcut setting: %w", err)
		}
		id, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		switch k {
		case settingShortcutCategoryID:
			cfg.DefaultCategoryID = id
		case settingShortcutTagID:
			cfg.DefaultTagID = id
		}
	}
	return cfg, rows.Err()
}

// SaveShortcutSettings persists the user's default category and tag for iOS Shortcuts.
func (s *Store) SaveShortcutSettings(ctx context.Context, cfg ShortcutSettings) error {
	uid := UserIDFromContext(ctx)
	pairs := []struct {
		key string
		val int64
	}{
		{settingShortcutCategoryID, cfg.DefaultCategoryID},
		{settingShortcutTagID, cfg.DefaultTagID},
	}
	for _, p := range pairs {
		if p.val <= 0 {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM user_settings WHERE user_id = ? AND key = ?`, uid, p.key); err != nil {
				return fmt.Errorf("clear shortcut setting %s: %w", p.key, err)
			}
			continue
		}
		if _, err := s.db.ExecContext(
			ctx,
			`INSERT INTO user_settings (user_id, key, value) VALUES (?, ?, ?)
			 ON CONFLICT(user_id, key) DO UPDATE SET value = excluded.value`,
			uid, p.key, strconv.FormatInt(p.val, 10),
		); err != nil {
			return fmt.Errorf("save shortcut setting %s: %w", p.key, err)
		}
	}
	return nil
}

// FindLastCategoryForMerchant finds the category of the user's most recent transaction
// matching the given merchant note (case-insensitive) and type.
func (s *Store) FindLastCategoryForMerchant(ctx context.Context, merchant, txType string) (int64, bool, error) {
	merchant = strings.TrimSpace(merchant)
	if merchant == "" {
		return 0, false, nil
	}
	uid := UserIDFromContext(ctx)
	var catID int64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT category_id
		 FROM transactions
		 WHERE user_id = ? AND type = ? AND LOWER(TRIM(note)) = LOWER(?)
		 ORDER BY date DESC, id DESC
		 LIMIT 1`,
		uid, txType, merchant,
	).Scan(&catID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("find last category for merchant: %w", err)
	}
	return catID, true, nil
}
