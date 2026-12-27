package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/subpathdev/morgentraining/internal/auth"
	"github.com/subpathdev/morgentraining/internal/training"
)

// ---- accounts ----

func (r *repo) PersonByAccount(ctx context.Context, a training.Account) (training.Person, error) {
	var row personRow
	err := r.q.QueryRowContext(ctx, "SELECT key, name, language FROM person WHERE account = ?", a.String()).Scan(&row.Key, &row.Name, &row.Language)
	if err != nil {
		return training.Person{}, notFound(err, "person of the account")
	}
	return row.toDomain(), nil
}

func (r *repo) AccountOf(ctx context.Context, personKey string) (training.Account, error) {
	var s sql.NullString
	err := r.q.QueryRowContext(ctx, "SELECT account FROM person WHERE key = ?", personKey).Scan(&s)
	if err != nil {
		return training.Account{}, notFound(err, "person "+personKey)
	}
	if !s.Valid {
		return training.Account{}, nil
	}
	return training.ParseAccount(s.String)
}

func (r *repo) HasPeopleWithoutAccount(ctx context.Context) (bool, error) {
	return r.exists(ctx, "SELECT 1 FROM person WHERE account IS NULL")
}

func (r *repo) LinkAccount(ctx context.Context, personKey string, a training.Account) error {
	res, err := r.q.ExecContext(ctx, "UPDATE person SET account = ? WHERE key = ?", a.String(), personKey)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, fmt.Errorf("person %s: %w", personKey, training.ErrNotFound))
	}
	return nil
}

// ---- web sessions ----

// SaveSession stores a login and drops the ones that have expired.
func (d *db) SaveSession(ctx context.Context, tokenHash string, a training.Account, now, expires time.Time) error {
	if _, err := d.sql.ExecContext(ctx, "DELETE FROM session WHERE expires_at <= ?", sessionTime(now)); err != nil {
		return err
	}
	_, err := d.sql.ExecContext(ctx, "INSERT INTO session (token_hash, account, expires_at) VALUES (?, ?, ?)",
		tokenHash, a.String(), sessionTime(expires))
	return err
}

func (d *db) Session(ctx context.Context, tokenHash string, now time.Time) (training.Account, error) {
	var s string
	err := d.sql.QueryRowContext(ctx, "SELECT account FROM session WHERE token_hash = ? AND expires_at > ?", tokenHash, sessionTime(now)).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return training.Account{}, auth.ErrNoSession
	}
	if err != nil {
		return training.Account{}, err
	}
	return training.ParseAccount(s)
}

func (d *db) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := d.sql.ExecContext(ctx, "DELETE FROM session WHERE token_hash = ?", tokenHash)
	return err
}

// sessionTime is fixed width, so times compare as strings.
func sessionTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
