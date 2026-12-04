package engine

import (
	"context"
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

// Rules confirmed by Amir on 2026-12-04:
//   - capacity: a seller counts against the day the call actually happened, whatever its outcome;
//   - a reason's deadline restarts each time a run finds the seller again (the case keeps its time);
//   - a late task's original time is the first day it was ever planned for.
func TestIntegrationCapacityDeadlineOriginalDay(t *testing.T) {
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
	mustExec(t, st.DB, `CREATE TABLE rl_rows (seller_id BIGINT, phone VARCHAR(16))`)
	mustExec(t, st.DB, `INSERT INTO rl_rows VALUES (1,'0911'),(2,'0912'),(3,'0913')`)
	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "it", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	e.Defs = scenarios.NewRegistry(itDef("RL-A", `SELECT seller_id, phone FROM rl_rows`, ""))
	if err := e.SetRoleSource(ctx, "it", srcID); err != nil {
		t.Fatal(err)
	}
	id, err := st.SaveScenario(ctx, store.Scenario{Code: "RL-A", Name: "RL-A", Priority: 10, Active: true, ParamsJSON: "{}", ScheduleKind: "manual",
		ScheduleTime: "10:00", ScheduleDay: 15, SignalTTLDays: 30}, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}
	today := e.Today()
	for i := 0; i <= 14; i++ {
		if err := st.SetCapacityOverride(ctx, today.AddDate(0, 0, i), 2, "it", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.RunScenario(ctx, id, "manual", 0); err != nil {
		t.Fatal(err)
	}
	plannedToday := func() int {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM call_tasks WHERE status='pending' AND planned_date=?`, store.DateStr(today)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := plannedToday(); n != 2 {
		t.Fatalf("planned today before calls = %d, want 2", n)
	}

	// 1) A failed call whose next task goes to another day still used today's capacity: today keeps
	//    one more seller, not two.
	first := caseOf(t, st, 1)
	if err := e.RecordCall(ctx, CallInput{CaseID: first, AgentID: 1, Result: "failed", FailReason: "no_answer", Step: policy.StepAuto}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Replan(ctx); err != nil {
		t.Fatal(err)
	}
	used, _ := store.CasesHandledOnDay(ctx, st.DB, today)
	if n := plannedToday(); used != 1 || used+n > 2 {
		t.Fatalf("after a failed call: handled=%d planned today=%d, capacity 2", used, n)
	}
	// A retry of the same case later today costs nothing more.
	mustExec(t, st.DB, `UPDATE call_tasks SET not_before=NULL WHERE case_id=? AND status='pending'`, first)
	if _, err := e.Replan(ctx); err != nil {
		t.Fatal(err)
	}
	var firstDay string
	if err := st.DB.QueryRow(`SELECT COALESCE(DATE_FORMAT(planned_date,'%Y-%m-%d'),'') FROM call_tasks WHERE case_id=? AND status='pending'`, first).Scan(&firstDay); err != nil {
		t.Fatal(err)
	}
	if n := plannedToday(); firstDay != store.DateStr(today) || n != 2 {
		t.Fatalf("free same-day retry: first case on %q, planned today=%d", firstDay, n)
	}

	// 2) The deadline counts from the last time a run found the seller, not the first.
	mustExec(t, st.DB, `UPDATE signals SET first_seen_at = ?`, time.Now().UTC().AddDate(0, 0, -40))
	if err := e.Maintenance(ctx); err != nil {
		t.Fatal(err)
	}
	var open int
	st.DB.QueryRow(`SELECT COUNT(*) FROM signals WHERE open_key IS NOT NULL`).Scan(&open)
	if open != 3 {
		t.Fatalf("signals seen today expired: open=%d", open)
	}
	mustExec(t, st.DB, `UPDATE signals SET last_seen_at = ? WHERE seller_id = 3`, time.Now().UTC().AddDate(0, 0, -31))
	if err := e.Maintenance(ctx); err != nil {
		t.Fatal(err)
	}
	st.DB.QueryRow(`SELECT COUNT(*) FROM signals WHERE open_key IS NOT NULL`).Scan(&open)
	if open != 2 {
		t.Fatalf("signal not seen for 31 days should expire: open=%d", open)
	}

	// 3) A task first planned three days ago, moved by a replan to yesterday and missed, is late since
	//    its first day.
	c2 := caseOf(t, st, 2)
	mustExec(t, st.DB, `UPDATE call_tasks SET first_planned_date=?, planned_date=?, overdue=0, overdue_since=NULL WHERE case_id=? AND status='pending'`,
		store.DateStr(today.AddDate(0, 0, -3)), store.DateStr(today.AddDate(0, 0, -1)), c2)
	if _, err := store.Rollover(ctx, st.DB, today); err != nil {
		t.Fatal(err)
	}
	var since string
	if err := st.DB.QueryRow(`SELECT DATE_FORMAT(overdue_since,'%Y-%m-%d') FROM call_tasks WHERE case_id=? AND status='pending'`, c2).Scan(&since); err != nil {
		t.Fatal(err)
	}
	if since != store.DateStr(today.AddDate(0, 0, -3)) {
		t.Fatalf("overdue_since = %s, want the first planned day", since)
	}
}
