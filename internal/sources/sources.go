// Package sources runs admin-defined read queries against external databases without overloading them.
//
// Protection layers, in order:
//  1. source must be active (kill switch per source),
//  2. single SELECT/WITH statement (sqlguard),
//  3. one query at a time per source (in-process semaphore, waits at most the source timeout),
//  4. minimum interval between list-building runs per source,
//  5. rate limit for per-seller rechecks (token bucket),
//  6. hard timeout: client context + server-side MAX_EXECUTION_TIME (mysql kind),
//  7. read-only transaction (mysql kind) — the DB user should also be read-only,
//  8. row cap: more rows than max_rows aborts the read and the run is not imported,
//  9. one pooled connection per source.
package sources

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"htcrm/internal/sqlguard"
	"htcrm/internal/store"
)

// Purpose of a query; it decides which limits apply.
const (
	PurposeRun     = "run"     // list building (min interval applies)
	PurposeTest    = "test"    // admin dry run (short min interval)
	PurposeRecheck = "recheck" // single-seller review (rate limited)
	// PurposeContacts reads seller profiles for the sellers a run found, in batches right after it.
	// No min interval between batches (they are one logical read) and it does not reset the
	// source's run timer; the one-query-at-a-time rule, timeout and row cap still apply.
	PurposeContacts = "contacts"
	// PurposeStep is a later step of a multi-step scenario (a filter on the sellers the first step
	// found, usually on another server). Like contacts: no min interval, no run-timer reset.
	PurposeStep = "step"
)

// Result of a query.
type Result struct {
	Columns   []string
	Rows      [][]string
	Truncated bool
	Duration  time.Duration
}

// Executor owns connection pools and limits per source.
type Executor struct {
	mu      sync.Mutex
	pools   map[int64]*pool
	store   *store.Store
	getenv  func(string) string
	testGap time.Duration
	connMu  sync.Mutex // one connector query at a time
}

type pool struct {
	db     *sql.DB
	dsnEnv string
	sem    chan struct{}
	tokens float64
	last   time.Time
}

// New creates an executor.
func New(st *store.Store) *Executor {
	return &Executor{pools: map[int64]*pool{}, store: st, getenv: os.Getenv, testGap: 10 * time.Second}
}

// EnvNamePattern restricts which environment variables may hold source DSNs.
var EnvNamePattern = regexp.MustCompile(`^HT_SRC_[A-Z0-9_]+$`)

func (e *Executor) poolFor(src *store.DataSource) (*pool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p, ok := e.pools[src.ID]; ok && p.dsnEnv == src.DSNEnv {
		return p, nil
	} else if ok {
		p.db.Close()
		delete(e.pools, src.ID)
	}
	if !EnvNamePattern.MatchString(src.DSNEnv) {
		return nil, fmt.Errorf("نام متغیر محیطی %q مجاز نیست؛ باید با HT_SRC_ شروع شود", src.DSNEnv)
	}
	dsn := e.getenv(src.DSNEnv)
	if dsn == "" {
		return nil, fmt.Errorf("متغیر محیطی %s روی سرور تعریف نشده است", src.DSNEnv)
	}
	db, err := sql.Open("mysql", sourceDSN(dsn))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(2 * time.Minute)
	p := &pool{db: db, dsnEnv: src.DSNEnv, sem: make(chan struct{}, 1), tokens: float64(max(src.RecheckPerMinute, 1)), last: time.Now()}
	e.pools[src.ID] = p
	return p, nil
}

// sourceDSN adds safe defaults: short connect timeout, UTF-8 and client-side parameter interpolation.
func sourceDSN(dsn string) string {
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
	add("timeout", "10s")
	add("charset", "utf8mb4")
	// Client-side parameter interpolation: no server-side prepared statements, which
	// ClickHouse's MySQL interface does not support, and one round trip per query.
	add("interpolateParams", "true")
	return dsn
}

// Close releases all pools.
func (e *Executor) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, p := range e.pools {
		p.db.Close()
		delete(e.pools, id)
	}
}

// takeToken implements a simple per-source token bucket for rechecks.
func (e *Executor) takeToken(p *pool, perMinute int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if perMinute < 1 {
		perMinute = 1
	}
	now := time.Now()
	p.tokens += now.Sub(p.last).Minutes() * float64(perMinute)
	if p.tokens > float64(perMinute) {
		p.tokens = float64(perMinute)
	}
	p.last = now
	if p.tokens < 1 {
		return false
	}
	p.tokens--
	return true
}

// InAllowedHours reports whether hour h (Tehran) is inside a window like "6-10" (from 06:00 to 10:00).
// Empty window means always allowed. Windows may wrap midnight ("22-4").
func InAllowedHours(window string, h int) (bool, error) {
	window = strings.TrimSpace(window)
	if window == "" {
		return true, nil
	}
	parts := strings.Split(window, "-")
	if len(parts) != 2 {
		return false, fmt.Errorf("بازهٔ ساعت %q نامعتبر است (نمونه: 6-10)", window)
	}
	a, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	b, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || a < 0 || a > 23 || b < 0 || b > 24 {
		return false, fmt.Errorf("بازهٔ ساعت %q نامعتبر است (نمونه: 6-10)", window)
	}
	if a == b {
		return true, nil
	}
	if a < b {
		return h >= a && h < b, nil
	}
	return h >= a || h < b, nil
}

// ErrBusy means the source is protected right now (rate limit, interval or concurrency); try later.
var ErrBusy = errors.New("source busy")

// Query runs one read query on a source with all protections.
func (e *Executor) Query(ctx context.Context, src *store.DataSource, query string, params map[string]any, purpose string) (*Result, error) {
	if src == nil {
		return nil, errors.New("منبع داده برای این سناریو انتخاب نشده است")
	}
	if !src.Active {
		return nil, fmt.Errorf("منبع داده %s غیرفعال است", src.Name)
	}
	if err := sqlguard.Validate(query); err != nil {
		return nil, err
	}
	if src.Kind == KindConnector {
		return e.queryConnector(ctx, src, query, params)
	}
	bound, args, err := sqlguard.Bind(query, params)
	if err != nil {
		return nil, err
	}
	p, err := e.poolFor(src)
	if err != nil {
		return nil, err
	}

	switch purpose {
	case PurposeRun, PurposeTest:
		gap := time.Duration(src.MinIntervalSec) * time.Second
		if purpose == PurposeTest {
			gap = e.testGap
		}
		if fresh, err := e.store.Source(ctx, src.ID); err == nil && fresh.LastRunAt.Valid {
			if wait := gap - time.Since(fresh.LastRunAt.Time); wait > 0 {
				return nil, fmt.Errorf("%w: برای محافظت از سرور، اجرای بعدی روی منبع %s تا %d ثانیهٔ دیگر مجاز است", ErrBusy, src.Name, int(wait.Seconds())+1)
			}
		}
	case PurposeRecheck:
		if !e.takeToken(p, src.RecheckPerMinute) {
			return nil, fmt.Errorf("%w: سقف بازبینی در دقیقه برای منبع %s پر شده است؛ کمی بعد دوباره امتحان کنید", ErrBusy, src.Name)
		}
	}

	timeout := time.Duration(src.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	// Wait for our turn on this source, but never longer than the timeout.
	waitCtx, cancelWait := context.WithTimeout(ctx, timeout)
	select {
	case p.sem <- struct{}{}:
		cancelWait()
	case <-waitCtx.Done():
		cancelWait()
		return nil, fmt.Errorf("%w: منبع %s مشغول اجرای کوئری دیگری است", ErrBusy, src.Name)
	}
	defer func() { <-p.sem }()

	if purpose != PurposeRecheck && purpose != PurposeContacts && purpose != PurposeStep {
		_ = e.store.TouchSource(ctx, src.ID)
	}

	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	res, err := runQuery(qctx, p.db, src, bound, args)
	if res != nil {
		res.Duration = time.Since(start)
	}
	if errors.Is(qctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("زمان اجرای کوئری از %d ثانیه بیشتر شد و متوقف شد", int(timeout.Seconds()))
	}
	return res, err
}

func runQuery(ctx context.Context, db *sql.DB, src *store.DataSource, query string, args []any) (*Result, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("اتصال به منبع %s ناموفق بود: %w", src.Name, err)
	}
	defer conn.Close()

	var q interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	} = conn
	if src.Kind == "mysql" {
		ms := src.TimeoutSec * 1000
		if ms <= 0 {
			ms = 60000
		}
		// Server-side limit (MySQL 5.7.8+). Ignored where unsupported.
		_, _ = conn.ExecContext(ctx, fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME=%d", ms))
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, fmt.Errorf("شروع تراکنش فقط‌خواندنی ناموفق بود: %w", err)
		}
		defer tx.Rollback()
		q = tx
	}

	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("خطای اجرای کوئری: %w", err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	res := &Result{Columns: cols}
	raw := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	limit := src.MaxRows
	if limit <= 0 {
		limit = 20000
	}
	for rows.Next() {
		if len(res.Rows) >= limit {
			res.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		rec := make([]string, len(cols))
		for i, b := range raw {
			if b == nil {
				rec[i] = ""
			} else {
				rec[i] = string(b)
			}
		}
		res.Rows = append(res.Rows, rec)
	}
	if !res.Truncated {
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return res, nil
}
