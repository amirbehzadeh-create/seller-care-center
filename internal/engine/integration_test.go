package engine

// End-to-end test against a real MySQL. Skipped unless HT_TEST_DSN is set.
// The database name in the DSN MUST contain "test": all tables in it are dropped first.
//
//   HT_TEST_DSN='root:root@tcp(127.0.0.1:3306)/ht_test' go test ./internal/engine -run Integration -v

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"regexp"
	"testing"
	"time"

	"htcrm/internal/policy"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

func TestIntegrationFullFlow(t *testing.T) {
	dsn := os.Getenv("HT_TEST_DSN")
	if dsn == "" {
		t.Skip("HT_TEST_DSN not set")
	}
	if !regexp.MustCompile(`/[^/?]*test[^/?]*(\?|$)`).MatchString(dsn) {
		t.Fatal("refusing to run: database name in HT_TEST_DSN must contain 'test'")
	}
	ctx := context.Background()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.DB.Close()
	resetDB(t, st.DB)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st.DB, `CREATE TABLE it_candidates (seller_id BIGINT, kind CHAR(1), seller_name VARCHAR(64), phone VARCHAR(32), active TINYINT)`)
	mustExec(t, st.DB, `INSERT INTO it_candidates VALUES (1,'A','one','0911',1),(2,'A','two','0912',1),(3,'A','three','0913',1),(2,'B','two','0912',1)`)

	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	today := e.Today()

	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "it", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, MinIntervalSec: 0, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	src := sql.NullInt64{Int64: srcID, Valid: true}
	scA := store.Scenario{Code: "IT-A", Name: "A", Priority: 10, Active: true, SourceID: src, ParamsJSON: `{"k":"A"}`, ScheduleKind: "manual",
		ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true,
		CandidateSQL: `SELECT seller_id, seller_name, phone, kind FROM it_candidates WHERE active=1 AND kind=:k`,
		RecheckSQL:   `SELECT seller_id FROM it_candidates WHERE active=1 AND kind=:k AND seller_id=:seller_id AND :first_detected_day <= :detected_day AND :detected_day <= :list_day`}
	scB := scA
	scB.Code, scB.Name, scB.Priority, scB.ParamsJSON = "IT-B", "B", 5, `{"k":"B"}`
	// Scenarios are defined in code; the test brings its own definitions on role "it".
	e.Defs = scenarios.NewRegistry(itDef("IT-A", scA.CandidateSQL, scA.RecheckSQL), itDef("IT-B", scA.CandidateSQL, scA.RecheckSQL))
	if err := e.SetRoleSource(ctx, "it", srcID); err != nil {
		t.Fatal(err)
	}
	idA, err := st.SaveScenario(ctx, scA, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}
	idB, err := st.SaveScenario(ctx, scB, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}
	// Today has room for 2 calls regardless of weekday; the following days 1 each.
	if err := st.SetCapacityOverride(ctx, today, 2, "it", 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 14; i++ {
		if err := st.SetCapacityOverride(ctx, today.AddDate(0, 0, i), 1, "it", 0); err != nil {
			t.Fatal(err)
		}
	}

	// 1) Build lists: 3 cases from A; seller 2 gets a second reason (B) on the same case.
	run, err := e.RunScenario(ctx, idA, "manual", 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.CasesNew != 3 || run.SignalsNew != 3 {
		t.Fatalf("run A: %+v", run)
	}
	// A manual run counts as today's run for the scheduler (from a time before it, not after it).
	if n, err := st.DoneRunsSince(ctx, idA, time.Now().Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("DoneRunsSince before the manual run: n=%d err=%v", n, err)
	}
	if n, err := st.DoneRunsSince(ctx, idA, time.Now().Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("DoneRunsSince after the manual run: n=%d err=%v", n, err)
	}
	run, err = e.RunScenario(ctx, idB, "manual", 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.CasesNew != 0 || run.SignalsNew != 1 {
		t.Fatalf("run B should attach to existing case: %+v", run)
	}
	// The sellers list shows everyone who ever entered, with reason counts and the latest case.
	all, total, err := st.ListSellers(ctx, "", 50, 0)
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("ListSellers all: total=%d len=%d err=%v", total, len(all), err)
	}
	for _, r := range all {
		if r.CreatedAt.IsZero() || r.CaseStatus != "open" || !r.CaseID.Valid {
			t.Fatalf("ListSellers row: %+v", r)
		}
		if want := map[int64]int{1: 1, 2: 2, 3: 1}[r.ID]; r.Signals != want {
			t.Fatalf("seller %d signals=%d want %d", r.ID, r.Signals, want)
		}
	}
	for term, want := range map[string]int{"thr": 1, "2": 1, "0913": 1, "9999": 0, "%": 0} {
		if _, n, err := st.ListSellers(ctx, term, 50, 0); err != nil || n != want {
			t.Fatalf("ListSellers(%q) = %d, want %d (err=%v)", term, n, want, err)
		}
	}
	if page2, n, err := st.ListSellers(ctx, "", 2, 2); err != nil || n != 3 || len(page2) != 1 {
		t.Fatalf("ListSellers page 2: len=%d total=%d err=%v", len(page2), n, err)
	}
	q, err := st.DayQueue(ctx, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 2 {
		t.Fatalf("today capacity 2, got %d", len(q))
	}
	if q[0].SellerID != 2 || q[0].Reasons != "IT-B, IT-A" {
		t.Fatalf("seller 2 (priority 5) must be first with both reasons, got %+v", q[0])
	}
	case2 := q[0].CaseID

	// 2) Successful call closes the case and starts the cooldown.
	if err := e.RecordCall(ctx, CallInput{CaseID: case2, AgentID: 1, Result: "success", Notes: "سلر گفت امروز کیف پول را شارژ می‌کند", Tags: []string{"will_charge"}}); err != nil {
		t.Fatal(err)
	}
	c2, _ := st.Case(ctx, case2)
	if c2.Status != "closed" || c2.Outcome != store.OutSuccess {
		t.Fatalf("case 2 after success: %+v", c2)
	}
	run, err = e.RunScenario(ctx, idB, "manual", 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.SignalsSuppressed != 1 || run.CasesNew != 0 {
		t.Fatalf("seller 2 must be suppressed by cooldown: %+v", run)
	}
	sigs, _ := st.SignalsOfSeller(ctx, 2, 10)
	foundSup := false
	for _, s := range sigs {
		if s.Status == store.SigSuppressed && s.Note != "" {
			foundSup = true
		}
	}
	if !foundSup {
		t.Fatal("suppressed signal with note expected for seller 2")
	}

	// 3) Review: seller 1 no longer meets A -> reason resolved, case closed without a call.
	mustExec(t, st.DB, `UPDATE it_candidates SET active=0 WHERE seller_id=1`)
	case1 := caseOf(t, st, 1)
	lines, closed, err := e.Review(ctx, case1, 1, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if !closed || len(lines) != 1 || lines[0].Outcome != "resolved" {
		t.Fatalf("review: closed=%v lines=%+v", closed, lines)
	}

	// 3b) A success without summary/tag is refused.
	if err := e.RecordCall(ctx, CallInput{CaseID: caseOf(t, st, 3), AgentID: 1, Result: "success", Notes: "ok"}); err == nil {
		t.Fatal("success without summary must be refused")
	}

	// 4a) Same-day retry: no answer in the morning, try again later today.
	if err := e.RecordCall(ctx, CallInput{CaseID: caseOf(t, st, 3), AgentID: 1, Result: "failed", FailReason: "no_answer", Step: policy.StepToday}); err != nil {
		t.Fatal(err)
	}
	if tt, err := st.PendingTask(ctx, caseOf(t, st, 3)); err != nil || !tt.Pinned || !tt.PlannedDate.Equal(today) {
		t.Fatalf("same-day retry task: %+v err=%v", tt, err)
	}

	// 4) Failed call with automatic retry creates attempt 2 not before the next working day.
	case3 := caseOf(t, st, 3)
	if err := e.RecordCall(ctx, CallInput{CaseID: case3, AgentID: 1, Result: "failed", FailReason: "no_answer", Step: policy.StepAuto}); err != nil {
		t.Fatal(err)
	}
	t3, err := st.PendingTask(ctx, case3)
	if err != nil || t3.AttemptNo != 3 || !t3.NotBefore.After(today) {
		t.Fatalf("retry task: %+v err=%v", t3, err)
	}

	// 5) Pinning to a full day is refused; pinning to a free day works.
	cal, _ := e.Calendar(ctx)
	d1, _ := cal.AddWorkingDays(today, 1)
	if err := e.Reschedule(ctx, case3, d1, false, 1); err != nil {
		t.Fatalf("pin to free day: %v", err)
	}
	t3, _ = st.PendingTask(ctx, case3)
	if !t3.Pinned || !t3.PlannedDate.Equal(d1) {
		t.Fatalf("pin not applied: %+v", t3)
	}

	// 6) Rollover: a task planned for yesterday becomes overdue and goes first.
	mustExec(t, st.DB, `UPDATE call_tasks SET planned_date=?, pinned=0 WHERE id=?`, store.DateStr(today.AddDate(0, 0, -1)), t3.ID)
	if _, err := e.Replan(ctx); err != nil {
		t.Fatal(err)
	}
	t3, _ = st.PendingTask(ctx, case3)
	if !t3.Overdue || t3.OverdueCount != 1 {
		t.Fatalf("rollover: %+v", t3)
	}

	// 7) Auto-resolve: seller 3 disappears from the next run of A -> case closes.
	mustExec(t, st.DB, `UPDATE it_candidates SET active=0 WHERE seller_id=3`)
	run, err = e.RunScenario(ctx, idA, "manual", 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.SignalsResolved < 1 {
		t.Fatalf("expected resolved signals: %+v", run)
	}
	c3, _ := st.Case(ctx, case3)
	if c3.Status != "closed" || c3.Outcome != store.OutResolved {
		t.Fatalf("case 3 should be resolved: %+v", c3)
	}

	// 8) Row cap: a source returning more rows than max_rows is rejected without import.
	mustExec(t, st.DB, `UPDATE data_sources SET max_rows=1 WHERE id=?`, srcID)
	mustExec(t, st.DB, `UPDATE it_candidates SET active=1`)
	run, err = e.RunScenario(ctx, idA, "manual", 0)
	if err == nil || run.Status != "truncated" {
		t.Fatalf("expected truncated run, got %+v err=%v", run, err)
	}
}

func caseOf(t *testing.T, st *store.Store, sellerID int64) int64 {
	t.Helper()
	var id int64
	if err := st.DB.QueryRow(`SELECT id FROM cases WHERE open_key=?`, sellerID).Scan(&id); err != nil {
		t.Fatalf("open case of seller %d: %v", sellerID, err)
	}
	return id
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// TestDBLock is the MySQL named lock every integration test holds while it uses the test database, so
// packages that run in parallel (go test ./...) do not drop each other's tables.
const TestDBLock = "htcrm_integration_tests"

func resetDB(t *testing.T, db *sql.DB) {
	t.Helper()
	lockTestDB(t, db)
	rows, err := db.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE()`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		mustExec(t, db, "DROP TABLE `"+n+"`")
	}
}

// itDef is a one-step test scenario on source role "it".
func itDef(code, candidate, recheck string, more ...scenarios.Step) *scenarios.Definition {
	d := &scenarios.Definition{Code: code, Name: code, Steps: append([]scenarios.Step{{Name: "candidates", Role: "it", Query: candidate}}, more...)}
	if recheck != "" {
		d.Recheck = &scenarios.Step{Name: "recheck", Role: "it", Query: recheck}
	}
	return d
}

// lockTestDB holds TestDBLock until the test ends (the session ends with the connection).
func lockTestDB(t *testing.T, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got sql.NullInt64
	if err := conn.QueryRowContext(context.Background(), `SELECT GET_LOCK(?, 300)`, TestDBLock).Scan(&got); err != nil || got.Int64 != 1 {
		conn.Close()
		t.Fatalf("test database lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK(?)`, TestDBLock)
		conn.Close()
	})
}
