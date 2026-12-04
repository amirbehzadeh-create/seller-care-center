package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// ---------- users & sessions ----------

// Roles.
const (
	RoleAdmin      = "admin"
	RoleSupervisor = "supervisor"
	RoleAgent      = "agent"
)

// ValidRole reports whether r is a known role.
func ValidRole(r string) bool { return r == RoleAdmin || r == RoleSupervisor || r == RoleAgent }

type User struct {
	ID           int64
	Username     string
	DisplayName  string
	Role         string
	PasswordHash string
	Active       bool
	CreatedAt    time.Time
}

const userCols = `id, username, display_name, role, password_hash, active, created_at`

func scanUser(r interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	if err := r.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.PasswordHash, &u.Active, &u.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return u, nil
}

func (s *Store) UserByUsername(ctx context.Context, name string) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, name))
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY active DESC, role, username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) CreateUser(ctx context.Context, u User) (int64, error) {
	if !ValidRole(u.Role) {
		return 0, fmt.Errorf("نقش نامعتبر: %s", u.Role)
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO users (username, display_name, role, password_hash, active, created_at) VALUES (?,?,?,?,1,?)`,
		u.Username, u.DisplayName, u.Role, u.PasswordHash, Now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateUser(ctx context.Context, id int64, displayName, role string, active bool) error {
	if !ValidRole(role) {
		return fmt.Errorf("نقش نامعتبر: %s", role)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET display_name=?, role=?, active=? WHERE id=?`, displayName, role, active, id)
	if err == nil && !active {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id)
	}
	return err
}

func (s *Store) SetPassword(ctx context.Context, id int64, hash string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, hash, id)
	if err == nil {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id)
	}
	return err
}

type Session struct {
	Token     string
	UserID    int64
	CSRF      string
	ExpiresAt time.Time
}

func (s *Store) CreateSession(ctx context.Context, ss Session) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions (token, user_id, csrf, expires_at, created_at) VALUES (?,?,?,?,?)`,
		ss.Token, ss.UserID, ss.CSRF, ss.ExpiresAt, Now())
	return err
}

func (s *Store) SessionUser(ctx context.Context, token string) (*Session, *User, error) {
	ss := &Session{}
	err := s.DB.QueryRowContext(ctx, `SELECT token, user_id, csrf, expires_at FROM sessions WHERE token = ?`, token).
		Scan(&ss.Token, &ss.UserID, &ss.CSRF, &ss.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if Now().After(ss.ExpiresAt) {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token=?`, token)
		return nil, nil, ErrNotFound
	}
	u, err := s.UserByID(ctx, ss.UserID)
	if err != nil {
		return nil, nil, err
	}
	if !u.Active {
		return nil, nil, ErrNotFound
	}
	return ss, u, nil
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token=?`, token)
	return err
}

func (s *Store) PurgeSessions(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, Now())
	return err
}

// ---------- settings ----------

func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT k, v FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

func (s *Store) SetSetting(ctx context.Context, k, v string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings (k, v) VALUES (?, ?) ON DUPLICATE KEY UPDATE v = VALUES(v)`, k, v)
	return err
}

// SettingInt reads an integer setting with a default.
func (s *Store) SettingInt(ctx context.Context, k string, def int) int {
	var v string
	if err := s.DB.QueryRowContext(ctx, `SELECT v FROM settings WHERE k=?`, k).Scan(&v); err != nil {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// ---------- data sources ----------

type DataSource struct {
	ID               int64
	Name             string
	Kind             string // mysql | mysql_compat
	DSNEnv           string
	TimeoutSec       int
	MaxRows          int
	MinIntervalSec   int
	RecheckPerMinute int
	AllowedHours     string // "" = any time, "6-10" = from 06:00 until 10:00 (Tehran) for scheduled runs
	Active           bool
	Note             string
	LastRunAt        sql.NullTime
}

const sourceCols = `id, name, kind, dsn_env, timeout_sec, max_rows, min_interval_sec, recheck_per_minute, allowed_hours, active, note, last_run_at`

func scanSource(r interface{ Scan(...any) error }) (*DataSource, error) {
	d := &DataSource{}
	err := r.Scan(&d.ID, &d.Name, &d.Kind, &d.DSNEnv, &d.TimeoutSec, &d.MaxRows, &d.MinIntervalSec, &d.RecheckPerMinute,
		&d.AllowedHours, &d.Active, &d.Note, &d.LastRunAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) Sources(ctx context.Context) ([]DataSource, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+sourceCols+` FROM data_sources ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DataSource
	for rows.Next() {
		d, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) Source(ctx context.Context, id int64) (*DataSource, error) {
	return scanSource(s.DB.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM data_sources WHERE id=?`, id))
}

func (s *Store) SaveSource(ctx context.Context, d DataSource) (int64, error) {
	if d.ID == 0 {
		res, err := s.DB.ExecContext(ctx, `INSERT INTO data_sources (name, kind, dsn_env, timeout_sec, max_rows, min_interval_sec, recheck_per_minute, allowed_hours, active, note)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, d.Name, d.Kind, d.DSNEnv, d.TimeoutSec, d.MaxRows, d.MinIntervalSec, d.RecheckPerMinute, d.AllowedHours, d.Active, d.Note)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE data_sources SET name=?, kind=?, dsn_env=?, timeout_sec=?, max_rows=?, min_interval_sec=?, recheck_per_minute=?, allowed_hours=?, active=?, note=? WHERE id=?`,
		d.Name, d.Kind, d.DSNEnv, d.TimeoutSec, d.MaxRows, d.MinIntervalSec, d.RecheckPerMinute, d.AllowedHours, d.Active, d.Note, d.ID)
	return d.ID, err
}

func (s *Store) TouchSource(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE data_sources SET last_run_at=? WHERE id=?`, Now(), id)
	return err
}

// ---------- scenarios ----------

type Scenario struct {
	ID                 int64
	Code               string
	Name               string
	Description        string
	Priority           int
	Active             bool
	SourceID           sql.NullInt64
	CandidateSQL       string
	RecheckSQL         string
	ParamsJSON         string
	ScheduleKind       string // manual | daily | monthly_jalali
	ScheduleTime       string // HH:MM Tehran
	ScheduleDay        int    // Jalali day of month for monthly_jalali
	CallScript         string
	SignalTTLDays      int
	AutoResolveMissing bool
	Version            int
	UpdatedAt          time.Time
	UpdatedBy          sql.NullInt64
}

const scenarioCols = `id, code, name, description, priority, active, source_id, candidate_sql, recheck_sql, params_json, schedule_kind,
	schedule_time, schedule_day, call_script, signal_ttl_days, auto_resolve_missing, version, updated_at, updated_by`

func scanScenario(r interface{ Scan(...any) error }) (*Scenario, error) {
	x := &Scenario{}
	err := r.Scan(&x.ID, &x.Code, &x.Name, &x.Description, &x.Priority, &x.Active, &x.SourceID, &x.CandidateSQL, &x.RecheckSQL,
		&x.ParamsJSON, &x.ScheduleKind, &x.ScheduleTime, &x.ScheduleDay, &x.CallScript, &x.SignalTTLDays, &x.AutoResolveMissing,
		&x.Version, &x.UpdatedAt, &x.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) Scenarios(ctx context.Context) ([]Scenario, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scenarioCols+` FROM scenarios ORDER BY active DESC, priority, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scenario
	for rows.Next() {
		x, err := scanScenario(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

func (s *Store) Scenario(ctx context.Context, id int64) (*Scenario, error) {
	return scanScenario(s.DB.QueryRowContext(ctx, `SELECT `+scenarioCols+` FROM scenarios WHERE id=?`, id))
}

// SaveScenario inserts or updates a scenario, bumps its version and stores a revision snapshot.
func (s *Store) SaveScenario(ctx context.Context, x Scenario, userID int64, snapshot string) (int64, error) {
	var id int64
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		now := Now()
		if x.ID == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO scenarios (code, name, description, priority, active, source_id, candidate_sql, recheck_sql, params_json,
				schedule_kind, schedule_time, schedule_day, call_script, signal_ttl_days, auto_resolve_missing, version, updated_at, updated_by)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?,?)`,
				x.Code, x.Name, x.Description, x.Priority, x.Active, x.SourceID, x.CandidateSQL, x.RecheckSQL, x.ParamsJSON,
				x.ScheduleKind, x.ScheduleTime, x.ScheduleDay, x.CallScript, x.SignalTTLDays, x.AutoResolveMissing, now, nullInt(userID))
			if err != nil {
				return err
			}
			id, _ = res.LastInsertId()
			x.Version = 1
		} else {
			id = x.ID
			if err := tx.QueryRowContext(ctx, `SELECT version FROM scenarios WHERE id=? FOR UPDATE`, id).Scan(&x.Version); err != nil {
				return err
			}
			x.Version++
			if _, err := tx.ExecContext(ctx, `UPDATE scenarios SET code=?, name=?, description=?, priority=?, active=?, source_id=?, candidate_sql=?, recheck_sql=?,
				params_json=?, schedule_kind=?, schedule_time=?, schedule_day=?, call_script=?, signal_ttl_days=?, auto_resolve_missing=?, version=?, updated_at=?, updated_by=?
				WHERE id=?`,
				x.Code, x.Name, x.Description, x.Priority, x.Active, x.SourceID, x.CandidateSQL, x.RecheckSQL, x.ParamsJSON,
				x.ScheduleKind, x.ScheduleTime, x.ScheduleDay, x.CallScript, x.SignalTTLDays, x.AutoResolveMissing, x.Version, now, nullInt(userID), id); err != nil {
				return err
			}
			// The new priority can change the main reason of any open case that has a reason of this
			// scenario (not only cases where it is already the main one): re-derive them all.
			rows, err := tx.QueryContext(ctx, `SELECT DISTINCT c.id FROM cases c JOIN signals s ON s.case_id = c.id
				WHERE c.status='open' AND s.scenario_id=? AND s.status='open'`, id)
			if err != nil {
				return err
			}
			var ids []int64
			for rows.Next() {
				var cid int64
				if err := rows.Scan(&cid); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, cid)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, cid := range ids {
				if err := recomputeCasePrimary(ctx, tx, cid); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO scenario_revisions (scenario_id, version, snapshot, changed_by, changed_at) VALUES (?,?,?,?,?)`,
			id, x.Version, snapshot, nullInt(userID), now)
		return err
	})
	return id, err
}

// SetScenarioPriorities updates priorities in one go (from the priority ordering screen).
func (s *Store) SetScenarioPriorities(ctx context.Context, prio map[int64]int) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		for id, p := range prio {
			if _, err := tx.ExecContext(ctx, `UPDATE scenarios SET priority=? WHERE id=?`, p, id); err != nil {
				return err
			}
		}
		// Re-derive primary scenario of open cases (priority order may have changed).
		rows, err := tx.QueryContext(ctx, `SELECT id FROM cases WHERE status='open'`)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if err := recomputeCasePrimary(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

type Revision struct {
	Version   int
	Snapshot  string
	ChangedBy string
	ChangedAt time.Time
}

func (s *Store) ScenarioRevisions(ctx context.Context, id int64) ([]Revision, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.version, r.snapshot, COALESCE(u.display_name,''), r.changed_at
		FROM scenario_revisions r LEFT JOIN users u ON u.id = r.changed_by WHERE r.scenario_id=? ORDER BY r.version DESC LIMIT 50`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Revision
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.Version, &r.Snapshot, &r.ChangedBy, &r.ChangedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- fail reasons & outcome tags ----------

type FailReason struct {
	Code          string
	Label         string
	CloseCase     bool
	RetryDays     int
	CountsAttempt bool
	Active        bool
	Sort          int
}

func (s *Store) FailReasons(ctx context.Context, onlyActive bool) ([]FailReason, error) {
	q := `SELECT code, label, close_case, retry_days, counts_attempt, active, sort FROM fail_reasons`
	if onlyActive {
		q += ` WHERE active=1`
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY sort, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FailReason
	for rows.Next() {
		var f FailReason
		if err := rows.Scan(&f.Code, &f.Label, &f.CloseCase, &f.RetryDays, &f.CountsAttempt, &f.Active, &f.Sort); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) SaveFailReason(ctx context.Context, f FailReason) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO fail_reasons (code, label, close_case, retry_days, counts_attempt, active, sort) VALUES (?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE label=VALUES(label), close_case=VALUES(close_case), retry_days=VALUES(retry_days),
		counts_attempt=VALUES(counts_attempt), active=VALUES(active), sort=VALUES(sort)`,
		f.Code, f.Label, f.CloseCase, f.RetryDays, f.CountsAttempt, f.Active, f.Sort)
	return err
}

type OutcomeTag struct {
	Code   string
	Label  string
	Active bool
	Sort   int
}

func (s *Store) OutcomeTags(ctx context.Context, onlyActive bool) ([]OutcomeTag, error) {
	q := `SELECT code, label, active, sort FROM outcome_tags`
	if onlyActive {
		q += ` WHERE active=1`
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY sort, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutcomeTag
	for rows.Next() {
		var t OutcomeTag
		if err := rows.Scan(&t.Code, &t.Label, &t.Active, &t.Sort); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SaveOutcomeTag(ctx context.Context, t OutcomeTag) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO outcome_tags (code, label, active, sort) VALUES (?,?,?,?)
		ON DUPLICATE KEY UPDATE label=VALUES(label), active=VALUES(active), sort=VALUES(sort)`, t.Code, t.Label, t.Active, t.Sort)
	return err
}

// ---------- capacity ----------

type CapacityDay struct {
	Weekday  int
	Working  bool
	Capacity int
}

type CapacityOverride struct {
	Day      time.Time
	Capacity int
	Note     string
}

func (s *Store) CapacityTemplate(ctx context.Context) ([7]CapacityDay, error) {
	var out [7]CapacityDay
	for i := range out {
		out[i].Weekday = i
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT weekday, working, capacity FROM capacity_template`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var d CapacityDay
		if err := rows.Scan(&d.Weekday, &d.Working, &d.Capacity); err != nil {
			return out, err
		}
		if d.Weekday >= 0 && d.Weekday < 7 {
			out[d.Weekday] = d
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveCapacityTemplate(ctx context.Context, days [7]CapacityDay) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		for i, d := range days {
			if _, err := tx.ExecContext(ctx, `INSERT INTO capacity_template (weekday, working, capacity) VALUES (?,?,?)
				ON DUPLICATE KEY UPDATE working=VALUES(working), capacity=VALUES(capacity)`, i, d.Working, d.Capacity); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) CapacityOverrides(ctx context.Context, from time.Time) ([]CapacityOverride, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT day, capacity, note FROM capacity_overrides WHERE day >= ? ORDER BY day`, DateStr(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CapacityOverride
	for rows.Next() {
		var o CapacityOverride
		var d sql.NullTime
		if err := rows.Scan(&d, &o.Capacity, &o.Note); err != nil {
			return nil, err
		}
		o.Day = dayOf(d)
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) SetCapacityOverride(ctx context.Context, day time.Time, capacity int, note string, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO capacity_overrides (day, capacity, note, updated_by, updated_at) VALUES (?,?,?,?,?)
		ON DUPLICATE KEY UPDATE capacity=VALUES(capacity), note=VALUES(note), updated_by=VALUES(updated_by), updated_at=VALUES(updated_at)`,
		DateStr(day), capacity, note, nullInt(userID), Now())
	return err
}

func (s *Store) DeleteCapacityOverride(ctx context.Context, day time.Time) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM capacity_overrides WHERE day=?`, DateStr(day))
	return err
}
