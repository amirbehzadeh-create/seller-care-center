# CLAUDE.md — Seller Care Center (htcrm)

Seller Care Center: internal call-planning CRM for the Digikala Ads "Human Touch" program: admin-defined scenario queries build call lists of sellers,
calls are planned against daily capacity, agents record outcomes, supervisors watch a dashboard.
Owner: Amir (Senior PM, Digikala Ads). UI language: Persian, RTL. Reply to the user in the language of their message.

**Product rules and confirmed decisions: `docs/PRODUCT.md` (source of truth — read it before changing behaviour).**

## Stack and constraints
- Go 1.24, MySQL 8 (app DB), server-rendered `html/template`, no JS framework (one small `static/app.js`).
- Only external dependency: `github.com/go-sql-driver/mysql`. Keep it that way unless there is a strong reason.
- Passwords: PBKDF2-SHA256 from the standard library (`crypto/pbkdf2`). Time zone data embedded (`time/tzdata`).
- Strict CSP (`default-src 'self'`): **no inline styles or scripts** in templates.
- All DATETIME stored in UTC; DATE columns are Asia/Tehran calendar days. Use `engine.Today()` / `planner.Day()`;
  convert stored UTC times to Tehran before taking their calendar day (see `engine.local`).
- Money from sources is in Rial; display conversion is a UI concern.
- `go.sum` is not committed yet: run `make tidy` (or `go mod tidy`) once and commit it.

## Commands
```
make up                 # docker compose: MySQL 8.4 + app on http://127.0.0.1:8080
make admin              # create first admin
make demo               # demo source (ht_demo_source) + scenarios DEMO-08/10/03
make test-integration   # go vet + all tests incl. MySQL integration test, inside Docker
go test ./...           # unit tests (integration test skips without HT_TEST_DSN)
HT_TEST_DSN='ht:ht_local@tcp(127.0.0.1:3306)/ht_test' go test ./internal/engine -run Integration -v
```
The integration test DROPS all tables in the DSN's database; it refuses to run unless the DB name contains "test".

## Layout
- `internal/planner` — calendar + capacity planner (pure, deterministic, well tested). Order: pinned → scenario priority
  → (within priority) overdue by original day → case age. Never exceeds a day's capacity. Capacity counts cases, not attempts.
- `internal/policy` — cooldown after success / failed closure; follow-up after a failed call (auto, later_today, next_day, pick_date, close).
- `internal/sqlguard` — single SELECT/WITH validation and `:name` parameter binding.
- `internal/sources` — protected execution on source DBs: per-source semaphore (1 query at a time), min interval,
  recheck token bucket, timeout + MAX_EXECUTION_TIME, read-only tx (kind `mysql`), row cap (over cap = run rejected, nothing imported),
  DSN only from env vars `HT_SRC_*`, client-side param interpolation (ClickHouse MySQL port compatible, kind `mysql_compat`).
- `internal/engine` — RunScenario (rows → signals/cases/tasks), Review (recheck button), RecordCall, Reschedule, Replan, Maintenance.
- `internal/store` — all SQL; embedded migrations in `internal/store/migrations` (append new numbered files, never edit applied ones).
- `internal/scheduler` — minute ticker: daily maintenance after 00:05 Tehran, scheduled scenario runs (sequential, max 3 failures/day).
- `internal/web` — handlers + templates; `render_test.go` renders every page with sample data (add new pages there).
- `cmd/htcrm` — CLI: serve | migrate | user create | run -scenario CODE | replan | demo-setup.

## Core invariants (do not break)
1. One open case per seller (`cases.open_key = seller_id`), one pending task per case (`call_tasks.pending_key = case_id`),
   one open/suppressed signal per (seller, scenario) (`signals.open_key`).
2. Every reason is recorded as a signal, including suppressed ones (with a human-readable note why no call is created).
3. Lock order in transactions: case first, then signals.
4. Candidate query output must contain `seller_id` and `phone`.
5. A successful call requires a summary (≥ 15 runes) and at least one outcome tag; it closes the case and starts the success cooldown.
6. After any change that affects planning (capacity, priorities, settings, calls, runs, reviews), call `engine.Replan`.
7. Partial data is never imported (truncated or failed runs import nothing).

## Status (Dec 2026)
- Built and unit-tested in a sandbox without MySQL. **The MySQL layer has not been executed yet**: first task is
  `make up` + `make test-integration` and fixing whatever SQL issues appear.
- Not built yet: daily email of the list, xlsx export (CSV with BOM exists), per-agent assignment, SSO/LDAP, holdout group.
- Real scenario queries (CALL-08/10/03, from the data team's report) are to be entered later through the admin panel;
  they must be rewritten to `:param` style and return `phone`. Known bugs in those source queries are listed in docs/PRODUCT.md.

## Working agreements
- Clearly report any contradiction with docs/PRODUCT.md or any bug you find before working around it.
- Keep user-facing text Persian and plain; keep code/identifiers English.
- Add/adjust tests with every behaviour change (planner/policy/engine have pure tests; DB flows go in `integration_test.go`).
