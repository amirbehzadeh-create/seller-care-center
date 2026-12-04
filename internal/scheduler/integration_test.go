package scheduler

// Against a real MySQL; skipped unless HT_TEST_DSN is set (database name must contain "test").
// Holds the same named lock as the engine integration tests, which share the database.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

func TestIntegrationIsDue(t *testing.T) {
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
	resetTestDB(t, st.DB)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`CREATE TABLE it_rows (seller_id BIGINT, phone VARCHAR(16))`)
	exec(`INSERT INTO it_rows VALUES (1,'0911')`)

	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := engine.New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Defs = scenarios.NewRegistry(&scenarios.Definition{Code: "SC-1", Name: "s", Steps: []scenarios.Step{
		{Name: "first", Role: "it", Query: `SELECT seller_id, phone FROM it_rows`},
		{Name: "second", Role: "it2", Query: `SELECT seller_id FROM it_rows WHERE seller_id IN (:seller_ids)`},
	}})
	src1, err := st.SaveSource(ctx, store.DataSource{Name: "one", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetRoleSource(ctx, "it", src1); err != nil {
		t.Fatal(err)
	}
	if err := e.SyncDefinitions(ctx); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE scenarios SET active=1, schedule_kind='daily', schedule_time='00:00' WHERE code='SC-1'`)
	scs, _ := st.Scenarios(ctx)
	sc := scs[0]
	s := &Scheduler{E: e}
	due := func() (bool, string) { return s.isDue(ctx, &sc, e.NowLocal()) }

	// Step 2 has no source: due once, the run fails at once (step 1 untouched) and is visible.
	if ok, why := due(); !ok {
		t.Fatalf("unmapped role must surface as a run, not a silent skip (%s)", why)
	}
	run, err := e.RunScenario(ctx, sc.ID, "schedule", 0)
	if err == nil || run.Status != "failed" || !strings.Contains(run.Error.String, "منبع") {
		t.Fatalf("run = %+v, err = %v", run, err)
	}
	if src, _ := st.Source(ctx, src1); src.LastRunAt.Valid {
		t.Fatal("step 1 queried although step 2 had no source")
	}
	if ok, why := due(); ok || !strings.Contains(why, "already reported") {
		t.Fatalf("second report on the same day: due=%v why=%q", ok, why)
	}

	// Step 2's source outside its allowed hours keeps the scenario waiting.
	h := e.NowLocal().Hour()
	src2, err := st.SaveSource(ctx, store.DataSource{Name: "two", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100,
		Active: true, AllowedHours: fmt.Sprintf("%d-%d", (h+1)%24, (h+2)%24)})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetRoleSource(ctx, "it2", src2); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM runs`)
	if ok, why := due(); ok || !strings.Contains(why, "allowed hours of two") {
		t.Fatalf("step 2 outside allowed hours: due=%v why=%q", ok, why)
	}

	// First step's source inside its minimum interval: wait silently (no failed run).
	exec(`UPDATE data_sources SET allowed_hours=''`)
	exec(`UPDATE data_sources SET min_interval_sec=300, last_run_at=UTC_TIMESTAMP() WHERE id=?`, src1)
	if ok, why := due(); ok || !strings.Contains(why, "source busy") {
		t.Fatalf("busy source: due=%v why=%q", ok, why)
	}
	exec(`UPDATE data_sources SET last_run_at=NULL`)
	if ok, why := due(); !ok {
		t.Fatalf("ready scenario not due: %s", why)
	}
}

const testDBLock = "htcrm_integration_tests" // same as engine.TestDBLock

func resetTestDB(t *testing.T, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got sql.NullInt64
	if err := conn.QueryRowContext(context.Background(), `SELECT GET_LOCK(?, 300)`, testDBLock).Scan(&got); err != nil || got.Int64 != 1 {
		conn.Close()
		t.Fatalf("test database lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK(?)`, testDBLock)
		conn.Close()
	})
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
		if _, err := db.Exec("DROP TABLE `" + n + "`"); err != nil {
			t.Fatal(err)
		}
	}
}

// A monthly scenario with no successful run since its slot (plus grace) is reported until one succeeds.
func TestIntegrationMissedMonthly(t *testing.T) {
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
	resetTestDB(t, st.DB)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tz, _ := time.LoadLocation("Asia/Tehran")
	id, err := st.SaveScenario(ctx, store.Scenario{Code: "MO-1", Name: "ماهانه", Priority: 10, Active: true, ParamsJSON: "{}",
		ScheduleKind: "monthly_jalali", ScheduleTime: "10:00", ScheduleDay: 15}, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}
	slot := time.Date(2026, 12, 6, 10, 0, 0, 0, tz) // 15 Azar 1405
	check := func(now time.Time, want int) {
		t.Helper()
		m, err := MissedMonthly(ctx, st, now)
		if err != nil || len(m) != want {
			t.Fatalf("MissedMonthly(%v) = %+v, %v; want %d", now, m, err, want)
		}
		if want == 1 && !m[0].Slot.Equal(slot) {
			t.Fatalf("slot = %v", m[0].Slot)
		}
	}
	check(slot.Add(time.Hour), 0)    // still within the retry window
	check(slot.Add(4*time.Hour), 1)  // missed
	check(slot.AddDate(0, 0, 20), 1) // next month, before its own day: last month's miss stays
	if _, err := st.DB.Exec(`INSERT INTO runs (scenario_id, scenario_version, trigger_kind, status, as_of, started_at)
		VALUES (?, 1, 'manual', 'success', ?, ?)`, id, slot.UTC(), slot.Add(26*time.Hour).UTC()); err != nil {
		t.Fatal(err)
	}
	check(slot.AddDate(0, 0, 2), 0) // a manual run after the slot clears it
}
