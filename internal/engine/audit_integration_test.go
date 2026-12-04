package engine

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"htcrm/internal/policy"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// Guards added after the 2026-12-04 review: sources checked before step 1, a busy source is not a
// failed scheduled attempt, an empty list does not resolve everything, a scenario's priority change
// re-derives every affected case, labels and fail reasons must be active, a closed reason stays closed.
func TestIntegrationRunGuards(t *testing.T) {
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
	mustExec(t, st.DB, `CREATE TABLE it_rows (seller_id BIGINT, phone VARCHAR(16), kind CHAR(1), active TINYINT)`)
	mustExec(t, st.DB, `INSERT INTO it_rows VALUES (1,'0911','A',1),(2,'0912','A',1),(2,'0912','B',1)`)

	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "it", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	q := func(kind string) (string, string) {
		return `SELECT seller_id, phone FROM it_rows WHERE active=1 AND kind='` + kind + `'`,
			`SELECT seller_id FROM it_rows WHERE active=1 AND kind='` + kind + `' AND seller_id=:seller_id`
	}
	ca, ra := q("A")
	cb, rb := q("B")
	e.Defs = scenarios.NewRegistry(itDef("AF-A", ca, ra), itDef("AF-B", cb, rb),
		itDef("AF-C", ca, "", scenarios.Step{Name: "second", Role: "missing_role", Query: `SELECT seller_id FROM it_rows WHERE seller_id IN (:seller_ids)`}))
	if err := e.SetRoleSource(ctx, "it", srcID); err != nil {
		t.Fatal(err)
	}
	save := func(code string, prio int) int64 {
		id, err := st.SaveScenario(ctx, store.Scenario{Code: code, Name: code, Priority: prio, Active: true, ParamsJSON: "{}", ScheduleKind: "manual",
			ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true}, 0, "{}")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	idA, idB, idC := save("AF-A", 10), save("AF-B", 20), save("AF-C", 30)
	_ = idC
	today := e.Today()
	for i := 0; i <= 14; i++ {
		if err := st.SetCapacityOverride(ctx, today.AddDate(0, 0, i), 5, "it", 0); err != nil {
			t.Fatal(err)
		}
	}
	fresh := func() { mustExec(t, st.DB, `UPDATE data_sources SET last_run_at = NULL`) }

	// A step whose role has no source stops the run before step 1 queries anything.
	run, err := e.RunScenario(ctx, idC, "manual", 0)
	if err == nil || run.Status != "failed" || !strings.Contains(err.Error(), "مرحلهٔ 2") {
		t.Fatalf("unmapped step 2: run=%+v err=%v", run, err)
	}
	if src, _ := st.Source(ctx, srcID); src.LastRunAt.Valid {
		t.Fatal("step 1 ran although step 2 had no source")
	}

	// A busy source makes a scheduled run "busy", not a failed attempt; a manual run still fails.
	mustExec(t, st.DB, `UPDATE data_sources SET min_interval_sec=300, last_run_at=UTC_TIMESTAMP() WHERE id=?`, srcID)
	run, err = e.RunScenario(ctx, idA, "schedule", 0)
	if err == nil || run.Status != store.RunBusy {
		t.Fatalf("busy scheduled run: run=%+v err=%v", run, err)
	}
	if _, failed, _, err := st.ScheduledRunsSince(ctx, idA, time.Now().Add(-time.Hour)); err != nil || failed != 0 {
		t.Fatalf("busy run counted as failure: failed=%d err=%v", failed, err)
	}
	if run, err = e.RunScenario(ctx, idA, "manual", 0); err == nil || run.Status != "failed" {
		t.Fatalf("busy manual run: run=%+v err=%v", run, err)
	}
	mustExec(t, st.DB, `UPDATE data_sources SET min_interval_sec=0, last_run_at=NULL WHERE id=?`, srcID)

	if _, err := e.RunScenario(ctx, idA, "manual", 0); err != nil {
		t.Fatal(err)
	}
	fresh()
	if _, err := e.RunScenario(ctx, idB, "manual", 0); err != nil {
		t.Fatal(err)
	}
	case2 := caseOf(t, st, 2)
	primary := func(caseID int64) (int64, int) {
		var sc int64
		var prio int
		if err := st.DB.QueryRow(`SELECT primary_scenario_id, priority FROM cases WHERE id=?`, caseID).Scan(&sc, &prio); err != nil {
			t.Fatal(err)
		}
		return sc, prio
	}
	if sc, prio := primary(case2); sc != idA || prio != 10 {
		t.Fatalf("seller 2 main reason before: %d/%d", sc, prio)
	}

	// Raising B above A on B's own settings page makes B the main reason of seller 2's case.
	scB, _ := st.Scenario(ctx, idB)
	scB.Priority = 5
	if _, err := st.SaveScenario(ctx, *scB, 0, "{}"); err != nil {
		t.Fatal(err)
	}
	if sc, prio := primary(case2); sc != idB || prio != 5 {
		t.Fatalf("seller 2 main reason after priority change: %d/%d", sc, prio)
	}

	// A review that resolves B (the case stays open for A) brings A back as the main reason.
	mustExec(t, st.DB, `UPDATE it_rows SET active=0 WHERE kind='B'`)
	lines, closed, err := e.Review(ctx, case2, 1, "tester")
	if err != nil || closed || len(lines) != 2 {
		t.Fatalf("review: closed=%v lines=%+v err=%v", closed, lines, err)
	}
	if sc, prio := primary(case2); sc != idA || prio != 10 {
		t.Fatalf("seller 2 main reason after review: %d/%d", sc, prio)
	}

	// Labels and fail reasons must be active ones.
	ok := CallInput{CaseID: case2, AgentID: 1, Result: "success", Notes: "سلر گفت امروز کیف پول را شارژ می‌کند"}
	for _, tags := range [][]string{{""}, {"no_such_tag"}, {"will_charge", "no_such_tag"}} {
		in := ok
		in.Tags = tags
		if err := e.RecordCall(ctx, in); err == nil {
			t.Fatalf("success with tags %q accepted", tags)
		}
	}
	mustExec(t, st.DB, `UPDATE outcome_tags SET active=0 WHERE code='charged'`)
	in := ok
	in.Tags = []string{"charged"}
	if err := e.RecordCall(ctx, in); err == nil {
		t.Fatal("success with an inactive tag accepted")
	}
	mustExec(t, st.DB, `UPDATE fail_reasons SET active=0 WHERE code='no_answer'`)
	if err := e.RecordCall(ctx, CallInput{CaseID: case2, AgentID: 1, Result: "failed", FailReason: "no_answer", Step: policy.StepAuto}); err == nil {
		t.Fatal("failed call with an inactive fail reason accepted")
	}
	mustExec(t, st.DB, `UPDATE fail_reasons SET active=1 WHERE code='no_answer'`)

	// A reason closed by a successful call is not turned into "resolved" by a late review.
	var sigA int64
	if err := st.DB.QueryRow(`SELECT id FROM signals WHERE case_id=? AND scenario_id=?`, case2, idA).Scan(&sigA); err != nil {
		t.Fatal(err)
	}
	in.Tags = []string{"will_charge"}
	if err := e.RecordCall(ctx, in); err != nil {
		t.Fatal(err)
	}
	var before sql.NullTime
	if err := st.DB.QueryRow(`SELECT last_review_at FROM signals WHERE id=?`, sigA).Scan(&before); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // DATETIME has second precision
	if err := store.CloseSignal(ctx, st.DB, sigA, store.SigResolved, "late review"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSignalReviewed(ctx, st.DB, sigA, "", "late review"); err != nil {
		t.Fatal(err)
	}
	var status, note string
	var reviewed sql.NullTime
	if err := st.DB.QueryRow(`SELECT status, note, last_review_at FROM signals WHERE id=?`, sigA).Scan(&status, &note, &reviewed); err != nil {
		t.Fatal(err)
	}
	if status != store.SigClosed || note == "late review" || reviewed != before {
		t.Fatalf("closed signal changed: status=%s note=%q", status, note)
	}

	// An empty list while seller 1's reason is open does not resolve it; the run says why.
	mustExec(t, st.DB, `UPDATE it_rows SET active=0`)
	fresh()
	run, err = e.RunScenario(ctx, idA, "manual", 0)
	if err != nil || run.SignalsResolved != 0 || !strings.Contains(run.Error.String, "خروجی خالی بود") {
		t.Fatalf("empty run: run=%+v err=%v", run, err)
	}
	if c, _ := st.Case(ctx, caseOf(t, st, 1)); c.Status != "open" {
		t.Fatalf("seller 1 case closed by an empty list: %+v", c)
	}
	// A non-empty list still resolves sellers that left it.
	mustExec(t, st.DB, `INSERT INTO it_rows VALUES (9,'0919','A',1)`)
	fresh()
	run, err = e.RunScenario(ctx, idA, "manual", 0)
	if err != nil || run.SignalsResolved != 1 {
		t.Fatalf("partial run: run=%+v err=%v", run, err)
	}
}
