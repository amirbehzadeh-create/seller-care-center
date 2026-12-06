package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// IntakeToken is an API key of the daily intake (only its hash is stored).
type IntakeToken struct {
	ID         int64
	Name       string
	CreatedBy  string
	CreatedAt  time.Time
	LastUsedAt sql.NullTime
	RevokedAt  sql.NullTime
}

// CreateIntakeToken stores a new key's hash.
func (s *Store) CreateIntakeToken(ctx context.Context, name, hash string, userID int64) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO intake_tokens (name, token_hash, created_by, created_at) VALUES (?,?,?,?)`,
		name, hash, nullInt(userID), Now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// IntakeTokens lists every key, newest first.
func (s *Store) IntakeTokens(ctx context.Context) ([]IntakeToken, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id, t.name, COALESCE(u.display_name,''), t.created_at, t.last_used_at, t.revoked_at
		FROM intake_tokens t LEFT JOIN users u ON u.id=t.created_by ORDER BY t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IntakeToken
	for rows.Next() {
		var t IntakeToken
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedBy, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeIntakeToken disables a key.
func (s *Store) RevokeIntakeToken(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE intake_tokens SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, Now(), id)
	return err
}

// ActiveIntakeToken finds a key that is not revoked by its hash and records its use.
func (s *Store) ActiveIntakeToken(ctx context.Context, hash string) (*IntakeToken, error) {
	var t IntakeToken
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, created_at FROM intake_tokens WHERE token_hash=? AND revoked_at IS NULL`, hash).
		Scan(&t.ID, &t.Name, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE intake_tokens SET last_used_at=? WHERE id=?`, Now(), t.ID)
	return &t, nil
}
