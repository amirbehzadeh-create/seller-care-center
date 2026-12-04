package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---------- sellers ----------

type Seller struct {
	ID        int64
	Name      string
	OwnerName string
	Phone     string // primary number
	Segment   string
	UpdatedAt time.Time
	// Contact enrichment: "" (never fetched), "ok" or "not_found".
	ProfileStatus    string
	ProfileFetchedAt sql.NullTime
}

// UpsertSeller stores seller info; empty values never overwrite known ones.
func UpsertSeller(ctx context.Context, q querier, sl Seller) error {
	now := Now()
	_, err := q.ExecContext(ctx, `INSERT INTO sellers (seller_id, name, phone, segment, created_at, updated_at) VALUES (?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
		  name    = IF(VALUES(name)    <> '', VALUES(name),    name),
		  phone   = IF(VALUES(phone)   <> '', VALUES(phone),   phone),
		  segment = IF(VALUES(segment) <> '', VALUES(segment), segment),
		  updated_at = VALUES(updated_at)`,
		sl.ID, trunc(sl.Name, 255), trunc(sl.Phone, 64), trunc(sl.Segment, 16), now, now)
	return err
}

func (s *Store) Seller(ctx context.Context, id int64) (*Seller, error) {
	sl := &Seller{}
	err := s.DB.QueryRowContext(ctx, `SELECT seller_id, name, owner_name, phone, segment, updated_at, profile_status, profile_fetched_at
		FROM sellers WHERE seller_id=?`, id).
		Scan(&sl.ID, &sl.Name, &sl.OwnerName, &sl.Phone, &sl.Segment, &sl.UpdatedAt, &sl.ProfileStatus, &sl.ProfileFetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sl, err
}

// SellerRow is one line of the sellers list: every seller that ever entered the program, with a summary
// of what happened to them.
type SellerRow struct {
	Seller
	CreatedAt   time.Time
	Signals     int
	Calls       int
	LastCall    sql.NullTime
	CaseID      sql.NullInt64 // latest case, if any
	CaseStatus  string        // open | closed | "" (never had a case)
	CaseOutcome string
	Phones      int // distinct stored numbers (contact enrichment)
}

// ListSellers returns sellers newest first, optionally filtered by term (seller id prefix, business or owner
// name, or any of the seller's numbers), and the total number of matches for paging.
func (s *Store) ListSellers(ctx context.Context, term string, limit, offset int) ([]SellerRow, int, error) {
	term = strings.TrimSpace(term)
	where, args := "", []any{}
	if term != "" {
		where = `WHERE CAST(s.seller_id AS CHAR) LIKE ? OR s.name LIKE ? OR s.owner_name LIKE ? OR s.phone LIKE ?
			OR EXISTS (SELECT 1 FROM seller_phones p WHERE p.seller_id = s.seller_id AND p.number LIKE ?)`
		like := "%" + escapeLike(term) + "%"
		args = append(args, escapeLike(term)+"%", like, like, like, like)
	}
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sellers s `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT s.seller_id, s.name, s.owner_name, s.phone, s.segment, s.created_at, s.updated_at,
		  (SELECT COUNT(DISTINCT p.number) FROM seller_phones p WHERE p.seller_id = s.seller_id),
		  (SELECT COUNT(*) FROM signals g WHERE g.seller_id = s.seller_id),
		  (SELECT COUNT(*) FROM calls c WHERE c.seller_id = s.seller_id),
		  (SELECT MAX(c.called_at) FROM calls c WHERE c.seller_id = s.seller_id),
		  k.id, COALESCE(k.status, ''), COALESCE(k.outcome, '')
		FROM sellers s
		LEFT JOIN cases k ON k.id = (SELECT MAX(k2.id) FROM cases k2 WHERE k2.seller_id = s.seller_id)
		`+where+` ORDER BY s.created_at DESC, s.seller_id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []SellerRow
	for rows.Next() {
		var r SellerRow
		if err := rows.Scan(&r.ID, &r.Name, &r.OwnerName, &r.Phone, &r.Segment, &r.CreatedAt, &r.UpdatedAt, &r.Phones,
			&r.Signals, &r.Calls, &r.LastCall, &r.CaseID, &r.CaseStatus, &r.CaseOutcome); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// escapeLike makes % and _ in user input match literally in a LIKE pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SellerContact returns the last successful call and the last "unreachable" closure of a seller.
func SellerContact(ctx context.Context, q querier, sellerID int64) (lastSuccess, lastUnreachable *time.Time, err error) {
	var a, b sql.NullTime
	if err = q.QueryRowContext(ctx, `SELECT MAX(called_at) FROM calls WHERE seller_id=? AND result='success'`, sellerID).Scan(&a); err != nil {
		return
	}
	if err = q.QueryRowContext(ctx, `SELECT MAX(closed_at) FROM cases WHERE seller_id=? AND outcome IN ('unreachable','closed_after_fail')`, sellerID).Scan(&b); err != nil {
		return
	}
	if a.Valid {
		t := a.Time
		lastSuccess = &t
	}
	if b.Valid {
		t := b.Time
		lastUnreachable = &t
	}
	return
}

// ---------- signals ----------

// Signal statuses.
const (
	SigOpen       = "open"
	SigSuppressed = "suppressed"
	SigResolved   = "resolved"
	SigExpired    = "expired"
	SigClosed     = "closed" // closed together with its case (call done / case closed)
)

type Signal struct {
	ID            int64
	SellerID      int64
	ScenarioID    int64
	ScenarioCode  string
	ScenarioName  string
	Priority      int
	FirstSeenAt   time.Time
	LastSeenAt    time.Time
	Evidence      string
	Status        string
	WasSuppressed bool
	Note          string
	CaseID        sql.NullInt64
	ClosedAt      sql.NullTime
	LastReviewAt  sql.NullTime
}

const signalSelect = `SELECT s.id, s.seller_id, s.scenario_id, sc.code, sc.name, sc.priority, s.first_seen_at, s.last_seen_at, s.evidence,
	s.status, s.was_suppressed, s.note, s.case_id, s.closed_at, s.last_review_at
	FROM signals s JOIN scenarios sc ON sc.id = s.scenario_id `

func scanSignals(rows *sql.Rows) ([]Signal, error) {
	defer rows.Close()
	var out []Signal
	for rows.Next() {
		var x Signal
		if err := rows.Scan(&x.ID, &x.SellerID, &x.ScenarioID, &x.ScenarioCode, &x.ScenarioName, &x.Priority, &x.FirstSeenAt, &x.LastSeenAt,
			&x.Evidence, &x.Status, &x.WasSuppressed, &x.Note, &x.CaseID, &x.ClosedAt, &x.LastReviewAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func openKey(sellerID, scenarioID int64) string { return fmt.Sprintf("%d:%d", sellerID, scenarioID) }

// ActiveSignalForUpdate returns the open/suppressed signal of (seller, scenario), or nil.
func ActiveSignalForUpdate(ctx context.Context, tx *sql.Tx, sellerID, scenarioID int64) (*Signal, error) {
	rows, err := tx.QueryContext(ctx, signalSelect+`WHERE s.open_key = ? FOR UPDATE`, openKey(sellerID, scenarioID))
	if err != nil {
		return nil, err
	}
	list, err := scanSignals(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// InsertSignal creates an open or suppressed signal.
func InsertSignal(ctx context.Context, tx *sql.Tx, sellerID, scenarioID, runID int64, evidence, status, note string, caseID int64) (int64, error) {
	now := Now()
	res, err := tx.ExecContext(ctx, `INSERT INTO signals (seller_id, scenario_id, first_run_id, last_run_id, first_seen_at, last_seen_at, evidence,
		status, was_suppressed, note, case_id, open_key) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		sellerID, scenarioID, nullInt(runID), nullInt(runID), now, now, evidence, status, status == SigSuppressed, trunc(note, 500),
		nullInt(caseID), openKey(sellerID, scenarioID))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// TouchSignal records that the signal was seen again (new evidence) and sets its status.
func TouchSignal(ctx context.Context, tx *sql.Tx, id, runID int64, evidence, status, note string, caseID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE signals SET last_run_id=?, last_seen_at=?, evidence=?, status=?, note=?, case_id=?,
		was_suppressed = was_suppressed OR ? WHERE id=?`,
		nullInt(runID), Now(), evidence, status, trunc(note, 500), nullInt(caseID), status == SigSuppressed, id)
	return err
}

// CloseSignal ends a signal (resolved / expired / closed) and frees its open key. A signal that is
// already closed is left as it is (e.g. a slow review finishing after the case was closed by a call).
func CloseSignal(ctx context.Context, q querier, id int64, status, note string) error {
	_, err := q.ExecContext(ctx, `UPDATE signals SET status=?, note=?, closed_at=?, open_key=NULL WHERE id=? AND open_key IS NOT NULL`,
		status, trunc(note, 500), Now(), id)
	return err
}

// MarkSignalReviewed stores the time and outcome of a review that found the signal still valid
// (only while the signal is still active).
func MarkSignalReviewed(ctx context.Context, q querier, id int64, evidence, note string) error {
	if evidence == "" {
		_, err := q.ExecContext(ctx, `UPDATE signals SET last_review_at=?, note=? WHERE id=? AND open_key IS NOT NULL`, Now(), trunc(note, 500), id)
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE signals SET last_review_at=?, note=?, evidence=? WHERE id=? AND open_key IS NOT NULL`,
		Now(), trunc(note, 500), evidence, id)
	return err
}

type staleSignal struct {
	ID     int64
	CaseID sql.NullInt64
}

// ActiveSignalsNotSeen lists open/suppressed signals of a scenario that the given run did not return.
func ActiveSignalsNotSeen(ctx context.Context, tx *sql.Tx, scenarioID, runID int64) ([]staleSignal, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, case_id FROM signals WHERE scenario_id=? AND open_key IS NOT NULL
		AND (last_run_id IS NULL OR last_run_id <> ?) FOR UPDATE`, scenarioID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []staleSignal
	for rows.Next() {
		var x staleSignal
		if err := rows.Scan(&x.ID, &x.CaseID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ActiveSignalsOlderThan lists open/suppressed signals of a scenario last seen before cutoff: the
// deadline restarts each time a run finds the seller again (rule confirmed 2026-12-04), so a reason
// that is still true never expires while its case waits; the case keeps its own creation time.
func (s *Store) ActiveSignalsOlderThan(ctx context.Context, scenarioID int64, cutoff time.Time) ([]staleSignal, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, case_id FROM signals WHERE scenario_id=? AND open_key IS NOT NULL AND last_seen_at < ?`,
		scenarioID, cutoff.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []staleSignal
	for rows.Next() {
		var x staleSignal
		if err := rows.Scan(&x.ID, &x.CaseID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// OpenSignalCodes returns the scenario codes of a case's open signals (priority order).
func OpenSignalCodes(ctx context.Context, q querier, caseID int64) (string, error) {
	var codes sql.NullString
	err := q.QueryRowContext(ctx, `SELECT GROUP_CONCAT(sc.code ORDER BY sc.priority SEPARATOR ',') FROM signals s
		JOIN scenarios sc ON sc.id=s.scenario_id WHERE s.case_id=? AND s.status='open'`, caseID).Scan(&codes)
	return codes.String, err
}

// SetTaskNotBefore stores a "not before" day on a pending task.
func SetTaskNotBefore(ctx context.Context, q querier, taskID int64, day time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE call_tasks SET not_before=? WHERE id=? AND status='pending'`, nullDate(day), taskID)
	return err
}

func (s *Store) SignalsOfCase(ctx context.Context, caseID int64, onlyOpen bool) ([]Signal, error) {
	q := signalSelect + `WHERE s.case_id = ?`
	if onlyOpen {
		q += ` AND s.status = 'open'`
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY sc.priority, s.first_seen_at`, caseID)
	if err != nil {
		return nil, err
	}
	return scanSignals(rows)
}

func (s *Store) SignalsOfSeller(ctx context.Context, sellerID int64, limit int) ([]Signal, error) {
	rows, err := s.DB.QueryContext(ctx, signalSelect+`WHERE s.seller_id = ? ORDER BY s.first_seen_at DESC LIMIT ?`, sellerID, limit)
	if err != nil {
		return nil, err
	}
	return scanSignals(rows)
}

// LatestSignal returns the most recent reason of one scenario for one seller, any status, or ErrNotFound.
func (s *Store) LatestSignal(ctx context.Context, sellerID, scenarioID int64) (*Signal, error) {
	rows, err := s.DB.QueryContext(ctx, signalSelect+`WHERE s.seller_id = ? AND s.scenario_id = ? ORDER BY s.id DESC LIMIT 1`, sellerID, scenarioID)
	if err != nil {
		return nil, err
	}
	list, err := scanSignals(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (s *Store) SignalByID(ctx context.Context, id int64) (*Signal, error) {
	rows, err := s.DB.QueryContext(ctx, signalSelect+`WHERE s.id = ?`, id)
	if err != nil {
		return nil, err
	}
	list, err := scanSignals(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// SuppressedSignals lists signals currently blocked by cooldown.
func (s *Store) SuppressedSignals(ctx context.Context, limit int) ([]Signal, error) {
	rows, err := s.DB.QueryContext(ctx, signalSelect+`WHERE s.status='suppressed' ORDER BY s.last_seen_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return scanSignals(rows)
}

// ---------- cases ----------

// Case outcomes.
const (
	OutSuccess     = "success"
	OutUnreachable = "unreachable"
	OutClosedFail  = "closed_after_fail"
	OutResolved    = "resolved"  // condition no longer true (run or review)
	OutExpired     = "expired"   // signal TTL passed
	OutCancelled   = "cancelled" // closed manually
)

type Case struct {
	ID                int64
	SellerID          int64
	Status            string
	Outcome           string
	PrimaryScenarioID sql.NullInt64
	Priority          int
	CreatedAt         time.Time
	ClosedAt          sql.NullTime
	CloseNote         string
	ClaimedBy         sql.NullInt64
	ClaimedUntil      sql.NullTime
}

const caseCols = `id, seller_id, status, outcome, primary_scenario_id, priority, created_at, closed_at, close_note, claimed_by, claimed_until`

func scanCase(r interface{ Scan(...any) error }) (*Case, error) {
	c := &Case{}
	err := r.Scan(&c.ID, &c.SellerID, &c.Status, &c.Outcome, &c.PrimaryScenarioID, &c.Priority, &c.CreatedAt, &c.ClosedAt, &c.CloseNote,
		&c.ClaimedBy, &c.ClaimedUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

func OpenCaseForUpdate(ctx context.Context, tx *sql.Tx, sellerID int64) (*Case, error) {
	c, err := scanCase(tx.QueryRowContext(ctx, `SELECT `+caseCols+` FROM cases WHERE open_key=? FOR UPDATE`, sellerID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return c, err
}

func CaseForUpdate(ctx context.Context, tx *sql.Tx, id int64) (*Case, error) {
	return scanCase(tx.QueryRowContext(ctx, `SELECT `+caseCols+` FROM cases WHERE id=? FOR UPDATE`, id))
}

func (s *Store) Case(ctx context.Context, id int64) (*Case, error) {
	return scanCase(s.DB.QueryRowContext(ctx, `SELECT `+caseCols+` FROM cases WHERE id=?`, id))
}

func (s *Store) CasesOfSeller(ctx context.Context, sellerID int64) ([]Case, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+caseCols+` FROM cases WHERE seller_id=? ORDER BY created_at DESC LIMIT 100`, sellerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Case
	for rows.Next() {
		c, err := scanCase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// CreateCase opens a case for a seller with its first pending call task (planned later by the planner).
func CreateCase(ctx context.Context, tx *sql.Tx, sellerID int64) (int64, error) {
	now := Now()
	res, err := tx.ExecContext(ctx, `INSERT INTO cases (seller_id, status, created_at, open_key) VALUES (?, 'open', ?, ?)`, sellerID, now, sellerID)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if _, err := InsertTask(ctx, tx, id, 1, false, time.Time{}, time.Time{}); err != nil {
		return 0, err
	}
	return id, nil
}

// recomputeCasePrimary sets the case's primary scenario to its highest-priority open signal.
func recomputeCasePrimary(ctx context.Context, tx *sql.Tx, caseID int64) error {
	var scID sql.NullInt64
	var prio sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT s.scenario_id, sc.priority FROM signals s JOIN scenarios sc ON sc.id = s.scenario_id
		WHERE s.case_id=? AND s.status='open' ORDER BY sc.priority, s.first_seen_at, s.id LIMIT 1`, caseID).Scan(&scID, &prio)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE cases SET primary_scenario_id=?, priority=? WHERE id=?`, scID, prio, caseID)
	return err
}

// RecomputeCasePrimary is the exported form used by the engine.
func RecomputeCasePrimary(ctx context.Context, tx *sql.Tx, caseID int64) error {
	return recomputeCasePrimary(ctx, tx, caseID)
}

// CloseCase closes a case, cancels its pending task and closes its open signals.
func CloseCase(ctx context.Context, tx *sql.Tx, caseID int64, outcome, note string, userID int64) error {
	now := Now()
	if _, err := tx.ExecContext(ctx, `UPDATE cases SET status='closed', outcome=?, close_note=?, closed_at=?, closed_by=?, open_key=NULL,
		claimed_by=NULL, claimed_until=NULL WHERE id=? AND status='open'`, outcome, trunc(note, 500), now, nullInt(userID), caseID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE call_tasks SET status='cancelled', pending_key=NULL, done_at=? WHERE case_id=? AND status='pending'`, now, caseID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE signals SET status='closed', note=?, closed_at=?, open_key=NULL WHERE case_id=? AND status='open'`,
		trunc("پرونده بسته شد: "+note, 500), now, caseID)
	return err
}

// CloseCaseIfEmpty closes the case when it has no open signal left. Returns true when closed.
func CloseCaseIfEmpty(ctx context.Context, tx *sql.Tx, caseID int64, outcome, note string, userID int64) (bool, error) {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE case_id=? AND status='open'`, caseID).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, recomputeCasePrimary(ctx, tx, caseID)
	}
	return true, CloseCase(ctx, tx, caseID, outcome, note, userID)
}

// ClaimCase marks a case as being worked on by userID. If another user holds a valid claim,
// it returns that user's display name and does not change the claim.
func (s *Store) ClaimCase(ctx context.Context, caseID, userID int64, minutes int) (string, error) {
	var holder sql.NullInt64
	var until sql.NullTime
	var name sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT c.claimed_by, c.claimed_until, u.display_name FROM cases c LEFT JOIN users u ON u.id = c.claimed_by WHERE c.id=?`, caseID).
		Scan(&holder, &until, &name)
	if err != nil {
		return "", err
	}
	if holder.Valid && holder.Int64 != userID && until.Valid && until.Time.After(Now()) {
		return name.String, nil
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE cases SET claimed_by=?, claimed_until=? WHERE id=? AND status='open'`,
		userID, Now().Add(time.Duration(minutes)*time.Minute), caseID)
	return "", err
}

// ---------- tasks ----------

type Task struct {
	ID           int64
	CaseID       int64
	AttemptNo    int
	Status       string
	PlannedDate  time.Time
	Pinned       bool
	NotBefore    time.Time
	Overdue      bool
	OverdueSince time.Time
	OverdueCount int
	CreatedAt    time.Time
	DoneAt       sql.NullTime
}

const taskCols = `id, case_id, attempt_no, status, planned_date, pinned, not_before, overdue, overdue_since, overdue_count, created_at, done_at`

func scanTask(r interface{ Scan(...any) error }) (*Task, error) {
	t := &Task{}
	var pd, nb, os sql.NullTime
	err := r.Scan(&t.ID, &t.CaseID, &t.AttemptNo, &t.Status, &pd, &t.Pinned, &nb, &t.Overdue, &os, &t.OverdueCount, &t.CreatedAt, &t.DoneAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	t.PlannedDate, t.NotBefore, t.OverdueSince = dayOf(pd), dayOf(nb), dayOf(os)
	return t, err
}

func InsertTask(ctx context.Context, tx *sql.Tx, caseID int64, attempt int, pinned bool, pinDate, notBefore time.Time) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO call_tasks (case_id, attempt_no, status, planned_date, first_planned_date, pinned, not_before, created_at, pending_key)
		VALUES (?,?, 'pending', ?, ?, ?, ?, ?, ?)`, caseID, attempt, nullDate(pinDate), nullDate(pinDate), pinned, nullDate(notBefore), Now(), caseID)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func PendingTaskForUpdate(ctx context.Context, tx *sql.Tx, caseID int64) (*Task, error) {
	return scanTask(tx.QueryRowContext(ctx, `SELECT `+taskCols+` FROM call_tasks WHERE pending_key=? FOR UPDATE`, caseID))
}

func (s *Store) PendingTask(ctx context.Context, caseID int64) (*Task, error) {
	return scanTask(s.DB.QueryRowContext(ctx, `SELECT `+taskCols+` FROM call_tasks WHERE pending_key=?`, caseID))
}

func MarkTaskDone(ctx context.Context, tx *sql.Tx, taskID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE call_tasks SET status='done', pending_key=NULL, done_at=? WHERE id=?`, Now(), taskID)
	return err
}

// RepinTask moves a pending task to a fixed day (manual reschedule).
func RepinTask(ctx context.Context, tx *sql.Tx, taskID int64, day time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE call_tasks SET pinned=1, planned_date=?, first_planned_date=COALESCE(first_planned_date, ?), not_before=NULL
		WHERE id=? AND status='pending'`, DateStr(day), DateStr(day), taskID)
	return err
}

// Rollover marks every pending task whose planned day has passed as overdue and returns it to the queue.
// Its original due time is the first day it was ever planned for, even if a replan moved it later.
func Rollover(ctx context.Context, q querier, today time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `UPDATE call_tasks SET overdue=1, overdue_since=COALESCE(overdue_since, first_planned_date, planned_date),
		overdue_count=overdue_count+1, pinned=0, planned_date=NULL
		WHERE status='pending' AND planned_date IS NOT NULL AND planned_date < ?`, DateStr(today))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PlanRow is a pending task with the case data the planner needs.
type PlanRow struct {
	TaskID       int64
	Priority     int
	CaseCreated  time.Time
	Overdue      bool
	OverdueSince time.Time
	Pinned       bool
	PlannedDate  time.Time
	NotBefore    time.Time
}

func PlanRows(ctx context.Context, q querier) ([]PlanRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT t.id, c.priority, c.created_at, t.overdue, t.overdue_since, t.pinned, t.planned_date, t.not_before
		FROM call_tasks t JOIN cases c ON c.id = t.case_id WHERE t.status='pending' AND c.status='open'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanRow
	for rows.Next() {
		var r PlanRow
		var os, pd, nb sql.NullTime
		if err := rows.Scan(&r.TaskID, &r.Priority, &r.CaseCreated, &r.Overdue, &os, &r.Pinned, &pd, &nb); err != nil {
			return nil, err
		}
		r.OverdueSince, r.PlannedDate, r.NotBefore = dayOf(os), dayOf(pd), dayOf(nb)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetTaskPlan writes the planner's decision for one task.
func SetTaskPlan(ctx context.Context, q querier, taskID int64, day time.Time, pinned bool) error {
	_, err := q.ExecContext(ctx, `UPDATE call_tasks SET planned_date=?, first_planned_date=COALESCE(first_planned_date, ?), pinned=?
		WHERE id=? AND status='pending'`, nullDate(day), nullDate(day), pinned, taskID)
	return err
}

// PinnedCount counts pending tasks pinned to a day.
func PinnedCount(ctx context.Context, q querier, day time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM call_tasks WHERE status='pending' AND pinned=1 AND planned_date=?`, DateStr(day)).Scan(&n)
	return n, err
}

// CasesHandledOnDay counts distinct cases actually called on a day, whatever the outcome.
// Capacity is per seller/case, not per attempt: a case called twice in a day counts once, and a case
// whose call failed and got a next task still used that day's capacity (rule confirmed 2026-12-04).
// A pending task of such a case planned for the same day costs nothing more (see CalledOnDay).
func CasesHandledOnDay(ctx context.Context, q querier, day time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(DISTINCT c.case_id) FROM calls c WHERE c.call_day=?`, DateStr(day)).Scan(&n)
	return n, err
}

// TasksCalledOnDay returns the pending tasks whose case was already called on the day.
func TasksCalledOnDay(ctx context.Context, q querier, day time.Time) (map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT t.id FROM call_tasks t WHERE t.status='pending'
		AND EXISTS (SELECT 1 FROM calls c WHERE c.case_id=t.case_id AND c.call_day=?)`, DateStr(day))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// CallsOnDay counts call attempts made on a calendar day.
func CallsOnDay(ctx context.Context, q querier, day time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls WHERE call_day=?`, DateStr(day)).Scan(&n)
	return n, err
}

// QueueItem is a row of a day's call list.
type QueueItem struct {
	TaskID       int64
	CaseID       int64
	SellerID     int64
	SellerName   string
	Phone        string
	Segment      string
	Reasons      string // codes, ordered by priority
	ReasonNames  string
	Priority     int
	AttemptNo    int
	Pinned       bool
	Overdue      bool
	OverdueSince time.Time
	OverdueCount int
	ClaimedBy    string
	PlannedDate  time.Time
	CaseCreated  time.Time
}

const queueSelect = `SELECT t.id, c.id, c.seller_id, COALESCE(sl.name,''), COALESCE(sl.phone,''), COALESCE(sl.segment,''),
	COALESCE((SELECT GROUP_CONCAT(sc.code ORDER BY sc.priority SEPARATOR ', ') FROM signals s JOIN scenarios sc ON sc.id=s.scenario_id
	          WHERE s.case_id=c.id AND s.status='open'),''),
	COALESCE((SELECT GROUP_CONCAT(sc.name ORDER BY sc.priority SEPARATOR '، ') FROM signals s JOIN scenarios sc ON sc.id=s.scenario_id
	          WHERE s.case_id=c.id AND s.status='open'),''),
	c.priority, t.attempt_no, t.pinned, t.overdue, t.overdue_since, t.overdue_count,
	CASE WHEN c.claimed_until > ? THEN COALESCE(u.display_name,'') ELSE '' END, t.planned_date, c.created_at
	FROM call_tasks t JOIN cases c ON c.id=t.case_id
	LEFT JOIN sellers sl ON sl.seller_id=c.seller_id
	LEFT JOIN users u ON u.id=c.claimed_by `

func scanQueue(rows *sql.Rows) ([]QueueItem, error) {
	defer rows.Close()
	var out []QueueItem
	for rows.Next() {
		var q QueueItem
		var os, pd sql.NullTime
		if err := rows.Scan(&q.TaskID, &q.CaseID, &q.SellerID, &q.SellerName, &q.Phone, &q.Segment, &q.Reasons, &q.ReasonNames, &q.Priority,
			&q.AttemptNo, &q.Pinned, &q.Overdue, &os, &q.OverdueCount, &q.ClaimedBy, &pd, &q.CaseCreated); err != nil {
			return nil, err
		}
		q.OverdueSince, q.PlannedDate = dayOf(os), dayOf(pd)
		out = append(out, q)
	}
	return out, rows.Err()
}

// DayQueue lists pending tasks planned for a day, in calling order.
func (s *Store) DayQueue(ctx context.Context, day time.Time) ([]QueueItem, error) {
	rows, err := s.DB.QueryContext(ctx, queueSelect+`WHERE t.status='pending' AND t.planned_date=?
		ORDER BY c.priority, t.overdue DESC, t.overdue_since, t.pinned DESC, c.created_at, t.id`, Now(), DateStr(day))
	if err != nil {
		return nil, err
	}
	return scanQueue(rows)
}

// Backlog lists pending tasks without a planned day.
func (s *Store) Backlog(ctx context.Context, limit int) ([]QueueItem, error) {
	rows, err := s.DB.QueryContext(ctx, queueSelect+`WHERE t.status='pending' AND t.planned_date IS NULL AND c.status='open'
		ORDER BY c.priority, t.overdue DESC, t.overdue_since, c.created_at LIMIT ?`, Now(), limit)
	if err != nil {
		return nil, err
	}
	return scanQueue(rows)
}

// PlannedCounts returns pending tasks per planned day in [from, to].
func (s *Store) PlannedCounts(ctx context.Context, from, to time.Time) (map[string]int, map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT planned_date, COUNT(*), SUM(pinned) FROM call_tasks
		WHERE status='pending' AND planned_date BETWEEN ? AND ? GROUP BY planned_date`, DateStr(from), DateStr(to))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	all, pinned := map[string]int{}, map[string]int{}
	for rows.Next() {
		var d sql.NullTime
		var n, p int
		if err := rows.Scan(&d, &n, &p); err != nil {
			return nil, nil, err
		}
		all[DateStr(dayOf(d))] = n
		pinned[DateStr(dayOf(d))] = p
	}
	return all, pinned, rows.Err()
}

func (s *Store) TasksOfCase(ctx context.Context, caseID int64) ([]Task, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+taskCols+` FROM call_tasks WHERE case_id=? ORDER BY id`, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// ---------- calls ----------

type Call struct {
	ID         int64
	CaseID     int64
	TaskID     int64
	SellerID   int64
	AgentID    int64
	AgentName  string
	CalledAt   time.Time
	CallDay    time.Time
	Result     string
	FailReason string
	FailLabel  string
	Tags       string
	Notes      string
	NextStep   string
	NextDate   time.Time
	Reasons    string
}

func InsertCall(ctx context.Context, tx *sql.Tx, c Call) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO calls (case_id, task_id, seller_id, agent_id, called_at, call_day, result, fail_reason, tags, notes, next_step, next_date, reasons)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.CaseID, c.TaskID, c.SellerID, c.AgentID, Now(), DateStr(c.CallDay), c.Result, c.FailReason, trunc(c.Tags, 500), c.Notes,
		c.NextStep, nullDate(c.NextDate), trunc(c.Reasons, 500))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CountedFailures counts failed calls of a case whose reason counts as an attempt (unknown reasons count).
func CountedFailures(ctx context.Context, q querier, caseID int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls c LEFT JOIN fail_reasons f ON f.code = c.fail_reason
		WHERE c.case_id=? AND c.result='failed' AND COALESCE(f.counts_attempt, 1) = 1`, caseID).Scan(&n)
	return n, err
}

func (s *Store) CallsOfSeller(ctx context.Context, sellerID int64, limit int) ([]Call, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT c.id, c.case_id, c.task_id, c.seller_id, c.agent_id, COALESCE(u.display_name,''), c.called_at, c.call_day,
		c.result, c.fail_reason, COALESCE(f.label,''), c.tags, c.notes, c.next_step, c.next_date, c.reasons
		FROM calls c LEFT JOIN users u ON u.id=c.agent_id LEFT JOIN fail_reasons f ON f.code=c.fail_reason
		WHERE c.seller_id=? ORDER BY c.called_at DESC LIMIT ?`, sellerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Call
	for rows.Next() {
		var c Call
		var cd, nd sql.NullTime
		if err := rows.Scan(&c.ID, &c.CaseID, &c.TaskID, &c.SellerID, &c.AgentID, &c.AgentName, &c.CalledAt, &cd, &c.Result, &c.FailReason,
			&c.FailLabel, &c.Tags, &c.Notes, &c.NextStep, &nd, &c.Reasons); err != nil {
			return nil, err
		}
		c.CallDay, c.NextDate = dayOf(cd), dayOf(nd)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---------- runs ----------

type Run struct {
	ID                int64
	ScenarioID        int64
	ScenarioCode      string
	ScenarioVersion   int
	TriggerKind       string
	Status            string
	AsOf              time.Time
	RowsReturned      int
	SellersCount      int
	SignalsNew        int
	SignalsUpdated    int
	SignalsSuppressed int
	SignalsResolved   int
	CasesNew          int
	Error             sql.NullString
	StartedAt         time.Time
	FinishedAt        sql.NullTime
	StartedBy         string
}

func (s *Store) CreateRun(ctx context.Context, scenarioID int64, version int, trigger string, asOf time.Time, userID int64) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO runs (scenario_id, scenario_version, trigger_kind, status, as_of, started_at, started_by)
		VALUES (?,?,?, 'running', ?, ?, ?)`, scenarioID, version, trigger, asOf.UTC(), Now(), nullInt(userID))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishRun(ctx context.Context, r Run) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE runs SET status=?, rows_returned=?, sellers_count=?, signals_new=?, signals_updated=?, signals_suppressed=?,
		signals_resolved=?, cases_new=?, error=?, finished_at=? WHERE id=?`,
		r.Status, r.RowsReturned, r.SellersCount, r.SignalsNew, r.SignalsUpdated, r.SignalsSuppressed, r.SignalsResolved, r.CasesNew,
		r.Error, Now(), r.ID)
	return err
}

// RunBusy is the status of a scheduled run that found its source protecting itself (minimum interval,
// concurrency); it is neither a success nor a failed attempt, so the scheduler simply tries again.
const RunBusy = "busy"

// FailStaleRuns marks runs left in "running" state (e.g. after a crash) as failed.
func (s *Store) FailStaleRuns(ctx context.Context, olderThan time.Duration) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE runs SET status='failed', error='اجرا ناتمام ماند (توقف برنامه)', finished_at=? WHERE status='running' AND started_at < ?`,
		Now(), Now().Add(-olderThan))
	return err
}

func (s *Store) Runs(ctx context.Context, scenarioID int64, limit int) ([]Run, error) {
	q := `SELECT r.id, r.scenario_id, sc.code, r.scenario_version, r.trigger_kind, r.status, r.as_of, r.rows_returned, r.sellers_count, r.signals_new,
		r.signals_updated, r.signals_suppressed, r.signals_resolved, r.cases_new, r.error, r.started_at, r.finished_at, COALESCE(u.display_name,'')
		FROM runs r JOIN scenarios sc ON sc.id=r.scenario_id LEFT JOIN users u ON u.id=r.started_by`
	args := []any{}
	if scenarioID > 0 {
		q += ` WHERE r.scenario_id=?`
		args = append(args, scenarioID)
	}
	q += ` ORDER BY r.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.ScenarioID, &r.ScenarioCode, &r.ScenarioVersion, &r.TriggerKind, &r.Status, &r.AsOf, &r.RowsReturned,
			&r.SellersCount, &r.SignalsNew, &r.SignalsUpdated, &r.SignalsSuppressed, &r.SignalsResolved, &r.CasesNew, &r.Error,
			&r.StartedAt, &r.FinishedAt, &r.StartedBy); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DoneRunsSince counts successful or still running runs of a scenario since t, whatever started them
// (schedule, admin button or CLI).
func (s *Store) DoneRunsSince(ctx context.Context, scenarioID int64, since time.Time) (n int, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs
		WHERE scenario_id=? AND status IN ('success','running') AND started_at >= ?`, scenarioID, since.UTC()).Scan(&n)
	return
}

// ScheduledRunsSince returns (ok-or-running count, failed count, last failure time) of scheduled runs since t.
func (s *Store) ScheduledRunsSince(ctx context.Context, scenarioID int64, since time.Time) (okOrRunning, failed int, lastFail sql.NullTime, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(status IN ('success','running')),0), COALESCE(SUM(status IN ('failed','truncated')),0),
		MAX(CASE WHEN status IN ('failed','truncated') THEN started_at END)
		FROM runs WHERE scenario_id=? AND trigger_kind='schedule' AND started_at >= ?`, scenarioID, since.UTC()).Scan(&okOrRunning, &failed, &lastFail)
	return
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
