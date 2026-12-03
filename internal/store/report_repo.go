package store

import (
	"context"
	"database/sql"
	"time"
)

// TodayStats is the head of the dashboard.
type TodayStats struct {
	PlannedToday int
	CallsToday   int
	SuccessToday int
	FailedToday  int
	Overdue      int
	Backlog      int
	OpenCases    int
	Suppressed   int
}

func (s *Store) TodayStats(ctx context.Context, today time.Time) (TodayStats, error) {
	var t TodayStats
	d := DateStr(today)
	err := s.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM call_tasks WHERE status='pending' AND planned_date=?),
		(SELECT COUNT(*) FROM calls WHERE call_day=?),
		(SELECT COUNT(*) FROM calls WHERE call_day=? AND result='success'),
		(SELECT COUNT(*) FROM calls WHERE call_day=? AND result='failed'),
		(SELECT COUNT(*) FROM call_tasks WHERE status='pending' AND overdue=1),
		(SELECT COUNT(*) FROM call_tasks WHERE status='pending' AND planned_date IS NULL),
		(SELECT COUNT(*) FROM cases WHERE status='open'),
		(SELECT COUNT(*) FROM signals WHERE status='suppressed')`, d, d, d, d).
		Scan(&t.PlannedToday, &t.CallsToday, &t.SuccessToday, &t.FailedToday, &t.Overdue, &t.Backlog, &t.OpenCases, &t.Suppressed)
	return t, err
}

// ScenarioFunnel counts what happened to the signals of each scenario first seen in a date range,
// plus the calls made on cases whose primary reason was that scenario.
type ScenarioFunnel struct {
	Code          string
	Name          string
	Signals       int
	WasSuppressed int
	Open          int
	Suppressed    int
	Resolved      int
	Expired       int
	Closed        int
	Calls         int
	Success       int
}

func (s *Store) ScenarioFunnels(ctx context.Context, from, to time.Time) ([]ScenarioFunnel, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT sc.code, sc.name,
		COUNT(s.id), COALESCE(SUM(s.was_suppressed),0),
		COALESCE(SUM(s.status='open'),0), COALESCE(SUM(s.status='suppressed'),0), COALESCE(SUM(s.status='resolved'),0),
		COALESCE(SUM(s.status='expired'),0), COALESCE(SUM(s.status='closed'),0),
		(SELECT COUNT(*) FROM calls c JOIN cases cs ON cs.id=c.case_id WHERE cs.primary_scenario_id=sc.id AND c.call_day BETWEEN ? AND ?),
		(SELECT COUNT(*) FROM calls c JOIN cases cs ON cs.id=c.case_id WHERE cs.primary_scenario_id=sc.id AND c.call_day BETWEEN ? AND ? AND c.result='success')
		FROM scenarios sc LEFT JOIN signals s ON s.scenario_id=sc.id AND s.first_seen_at >= ? AND s.first_seen_at < ?
		GROUP BY sc.id, sc.code, sc.name, sc.priority ORDER BY sc.priority`,
		DateStr(from), DateStr(to), DateStr(from), DateStr(to), from.UTC(), to.AddDate(0, 0, 1).UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScenarioFunnel
	for rows.Next() {
		var f ScenarioFunnel
		if err := rows.Scan(&f.Code, &f.Name, &f.Signals, &f.WasSuppressed, &f.Open, &f.Suppressed, &f.Resolved, &f.Expired, &f.Closed, &f.Calls, &f.Success); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// LabelCount is a generic (label, count) pair.
type LabelCount struct {
	Label string
	Count int
}

func (s *Store) FailReasonCounts(ctx context.Context, from, to time.Time) ([]LabelCount, error) {
	return s.labelCounts(ctx, `SELECT COALESCE(f.label, c.fail_reason), COUNT(*) FROM calls c LEFT JOIN fail_reasons f ON f.code=c.fail_reason
		WHERE c.result='failed' AND c.call_day BETWEEN ? AND ? GROUP BY 1 ORDER BY 2 DESC`, DateStr(from), DateStr(to))
}

func (s *Store) CaseOutcomeCounts(ctx context.Context, from, to time.Time) ([]LabelCount, error) {
	return s.labelCounts(ctx, `SELECT outcome, COUNT(*) FROM cases WHERE status='closed' AND closed_at >= ? AND closed_at < ? GROUP BY 1 ORDER BY 2 DESC`,
		from.UTC(), to.AddDate(0, 0, 1).UTC())
}

func (s *Store) labelCounts(ctx context.Context, q string, args ...any) ([]LabelCount, error) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LabelCount
	for rows.Next() {
		var l LabelCount
		if err := rows.Scan(&l.Label, &l.Count); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// TagsInRange returns the raw comma-separated tag strings of calls in range (counted in Go).
func (s *Store) TagsInRange(ctx context.Context, from, to time.Time) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT tags FROM calls WHERE tags <> '' AND call_day BETWEEN ? AND ?`, DateStr(from), DateStr(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type AgentStat struct {
	Name    string
	Calls   int
	Success int
}

func (s *Store) AgentStats(ctx context.Context, from, to time.Time) ([]AgentStat, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT COALESCE(u.display_name, CONCAT('#', c.agent_id)), COUNT(*), COALESCE(SUM(c.result='success'),0)
		FROM calls c LEFT JOIN users u ON u.id=c.agent_id WHERE c.call_day BETWEEN ? AND ? GROUP BY c.agent_id, u.display_name ORDER BY 2 DESC`,
		DateStr(from), DateStr(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentStat
	for rows.Next() {
		var a AgentStat
		if err := rows.Scan(&a.Name, &a.Calls, &a.Success); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type DayStat struct {
	Day     time.Time
	Success int
	Failed  int
}

func (s *Store) DailyCalls(ctx context.Context, from, to time.Time) ([]DayStat, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT call_day, COALESCE(SUM(result='success'),0), COALESCE(SUM(result='failed'),0)
		FROM calls WHERE call_day BETWEEN ? AND ? GROUP BY call_day ORDER BY call_day`, DateStr(from), DateStr(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayStat
	for rows.Next() {
		var d DayStat
		var day sql.NullTime
		if err := rows.Scan(&day, &d.Success, &d.Failed); err != nil {
			return nil, err
		}
		d.Day = dayOf(day)
		out = append(out, d)
	}
	return out, rows.Err()
}

// ExportRows streams rows of a fixed export query to fn (header first).
func (s *Store) ExportRows(ctx context.Context, kind string, from, to time.Time, fn func([]string) error) error {
	var q string
	var args []any
	switch kind {
	case "calls":
		q = `SELECT c.id, c.call_day, c.called_at, c.seller_id, COALESCE(sl.name,''), COALESCE(sl.phone,''), COALESCE(sl.segment,''),
			c.reasons, c.result, COALESCE(f.label, c.fail_reason), c.tags, c.notes, c.next_step, COALESCE(c.next_date,''), COALESCE(u.display_name,''), c.case_id
			FROM calls c LEFT JOIN sellers sl ON sl.seller_id=c.seller_id LEFT JOIN users u ON u.id=c.agent_id
			LEFT JOIN fail_reasons f ON f.code=c.fail_reason WHERE c.call_day BETWEEN ? AND ? ORDER BY c.called_at`
		args = []any{DateStr(from), DateStr(to)}
		if err := fn([]string{"call_id", "call_day", "called_at_utc", "seller_id", "seller_name", "phone", "segment", "reasons", "result",
			"fail_reason", "tags", "notes", "next_step", "next_date", "agent", "case_id"}); err != nil {
			return err
		}
	case "signals":
		q = `SELECT s.id, sc.code, s.seller_id, COALESCE(sl.name,''), COALESCE(sl.phone,''), s.status, s.was_suppressed, s.note,
			s.first_seen_at, s.last_seen_at, COALESCE(s.closed_at,''), COALESCE(s.case_id,''), s.evidence
			FROM signals s JOIN scenarios sc ON sc.id=s.scenario_id LEFT JOIN sellers sl ON sl.seller_id=s.seller_id
			WHERE s.first_seen_at >= ? AND s.first_seen_at < ? ORDER BY s.id`
		args = []any{from.UTC(), to.AddDate(0, 0, 1).UTC()}
		if err := fn([]string{"signal_id", "scenario", "seller_id", "seller_name", "phone", "status", "was_suppressed", "note",
			"first_seen_utc", "last_seen_utc", "closed_at_utc", "case_id", "evidence_json"}); err != nil {
			return err
		}
	case "cases":
		q = `SELECT c.id, c.seller_id, COALESCE(sl.name,''), COALESCE(sl.phone,''), COALESCE(sc.code,''), c.status, c.outcome, c.close_note,
			c.created_at, COALESCE(c.closed_at,''), (SELECT COUNT(*) FROM calls k WHERE k.case_id=c.id)
			FROM cases c LEFT JOIN sellers sl ON sl.seller_id=c.seller_id LEFT JOIN scenarios sc ON sc.id=c.primary_scenario_id
			WHERE c.created_at >= ? AND c.created_at < ? ORDER BY c.id`
		args = []any{from.UTC(), to.AddDate(0, 0, 1).UTC()}
		if err := fn([]string{"case_id", "seller_id", "seller_name", "phone", "primary_scenario", "status", "outcome", "close_note",
			"created_at_utc", "closed_at_utc", "calls"}); err != nil {
			return err
		}
	default:
		return ErrNotFound
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	raw := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		rec := make([]string, len(cols))
		for i, b := range raw {
			rec[i] = string(b)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return rows.Err()
}
