// Package store is the MySQL data access layer of the application database.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps the application database.
type Store struct {
	DB *sql.DB
}

// Open connects to MySQL. The DSN must use parseTime=true and loc=UTC (added when missing).
func Open(dsn string) (*Store, error) {
	dsn = NormalizeDSN(dsn)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("اتصال به دیتابیس برنامه ناموفق بود: %w", err)
	}
	return &Store{DB: db}, nil
}

// NormalizeDSN forces the options the store relies on.
func NormalizeDSN(dsn string) string {
	add := func(k, v string) {
		if strings.Contains(dsn, k+"=") {
			return
		}
		if strings.Contains(dsn, "?") {
			dsn += "&" + k + "=" + v
		} else {
			dsn += "?" + k + "=" + v
		}
	}
	add("parseTime", "true")
	add("loc", "UTC")
	add("charset", "utf8mb4")
	add("time_zone", "%27%2B00%3A00%27")
	return dsn
}

// Migrate applies embedded migrations in file-name order, once each.
func (s *Store) Migrate(ctx context.Context) ([]string, error) {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version VARCHAR(64) NOT NULL PRIMARY KEY, applied_at DATETIME NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var applied []string
	for _, name := range names {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, name).Scan(&n); err != nil {
			return applied, err
		}
		if n > 0 {
			continue
		}
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return applied, err
		}
		for i, stmt := range splitStatements(string(body)) {
			if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
				return applied, fmt.Errorf("migration %s statement %d: %w", name, i+1, err)
			}
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, name, Now()); err != nil {
			return applied, err
		}
		applied = append(applied, name)
	}
	return applied, nil
}

// splitStatements splits a migration file on ';' at end of line, dropping comment-only chunks.
func splitStatements(body string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if strings.HasSuffix(trim, ";") {
			stmt := strings.TrimSpace(cur.String())
			stmt = strings.TrimSuffix(stmt, ";")
			if stmt != "" {
				out = append(out, stmt)
			}
			cur.Reset()
		}
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}

// Now returns the current UTC time truncated to seconds (matches DATETIME precision).
func Now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// Tx runs fn in a transaction.
func (s *Store) Tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// DateStr formats a calendar day for DATE columns.
func DateStr(d time.Time) string { return d.Format("2006-01-02") }

// nullDate converts a zero time to NULL.
func nullDate(d time.Time) any {
	if d.IsZero() {
		return nil
	}
	return DateStr(d)
}

func nullInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// dayOf turns a scanned DATE (UTC midnight) into a calendar day value.
func dayOf(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	y, m, d := t.Time.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Audit writes an audit record; failures are ignored on purpose (audit must not break the action).
func (s *Store) Audit(ctx context.Context, q querier, userID int64, action, entity, entityID, detail string) {
	if q == nil {
		q = s.DB
	}
	_, _ = q.ExecContext(ctx, `INSERT INTO audit_log (user_id, action, entity, entity_id, detail, created_at) VALUES (?,?,?,?,?,?)`,
		nullInt(userID), action, entity, entityID, detail, Now())
}

// Lock takes a MySQL named lock on a dedicated connection. Call the returned release func when done.
// The name is scoped to the current database, so two app databases on one MySQL server (e.g. staging
// and production) never block each other.
func (s *Store) Lock(ctx context.Context, name string, wait time.Duration) (func(), error) {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(CONCAT(DATABASE(), '.', ?), ?)`, name, int(wait.Seconds())).Scan(&got); err != nil {
		conn.Close()
		return nil, err
	}
	if !got.Valid || got.Int64 != 1 {
		conn.Close()
		return nil, fmt.Errorf("قفل %s در دسترس نیست (عملیات دیگری در حال اجراست)", name)
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK(CONCAT(DATABASE(), '.', ?))`, name)
		conn.Close()
	}, nil
}
