package engine

import (
	"context"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// A three-step scenario: candidates, a "keep unless" step (missing = keep) and a "must be returned"
// step. Also checks the definition sync and the readable summary.
func TestIntegrationMultiStep(t *testing.T) {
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
	// Sellers 1..5 are quiet. 2 stopped by wallet (dropped by step 2); 3 has no status rows (kept);
	// 4 has too little balance and 5 no wallet row at all (both dropped by step 3).
	mustExec(t, st.DB, `CREATE TABLE ms_quiet (seller_id BIGINT, seller_name VARCHAR(32), phone VARCHAR(16), last_spend_day DATE, spend_30d BIGINT)`)
	mustExec(t, st.DB, `INSERT INTO ms_quiet VALUES (1,'a','0911','2026-11-20',300000000),(2,'b','0912','2026-11-20',1),(3,'c','0913','2026-11-21',1),(4,'d','0914','2026-11-21',1),(5,'e','0915','2026-11-21',1)`)
	mustExec(t, st.DB, `CREATE TABLE ms_status (seller_id BIGINT, reason VARCHAR(40))`)
	mustExec(t, st.DB, `INSERT INTO ms_status VALUES (1,'paused_by_seller'),(2,'paused_wallet_exhausted'),(4,'x'),(5,'x')`)
	mustExec(t, st.DB, `CREATE TABLE ms_wallet (seller_id BIGINT, balance BIGINT)`)
	mustExec(t, st.DB, `INSERT INTO ms_wallet VALUES (1,50000000),(2,50000000),(3,9000000),(4,100)`)

	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "it", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	def := itDef("IT-M", `SELECT seller_id, seller_name, phone, last_spend_day, spend_30d FROM ms_quiet`,
		`SELECT seller_id, balance AS usable_search FROM ms_wallet WHERE seller_id = :seller_id AND balance > :min_balance`,
		scenarios.Step{Name: "stop reason", Role: "it", Missing: scenarios.MissingKeep,
			Query: `SELECT seller_id, MAX(reason = 'paused_wallet_exhausted') AS stopped_by_wallet, GROUP_CONCAT(reason) AS stop_reasons
				FROM ms_status WHERE seller_id IN (:seller_ids) GROUP BY seller_id`,
			Keep: func(v scenarios.Values) bool { return v["stopped_by_wallet"] != "1" }},
		scenarios.Step{Name: "balance", Role: "it",
			Query: `SELECT seller_id, balance AS usable_search FROM ms_wallet WHERE seller_id IN (:seller_ids) AND balance > :min_balance`},
	)
	def.Params = []scenarios.Param{{Key: "min_balance", Label: "min", Default: 2000000}}
	def.Summary = scenarios.Call10().Summary
	e.Defs = scenarios.NewRegistry(def)
	if err := e.SetRoleSource(ctx, "it", srcID); err != nil {
		t.Fatal(err)
	}

	// Sync creates the row (inactive, default params, query snapshot); a second sync changes nothing.
	if err := e.SyncDefinitions(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.SyncDefinitions(ctx); err != nil {
		t.Fatal(err)
	}
	scs, _ := st.Scenarios(ctx)
	if len(scs) != 1 || scs[0].Active || scs[0].Version != 1 || !strings.Contains(scs[0].CandidateSQL, "-- step 3 (it): balance") || scs[0].ParamsJSON != `{"min_balance":2000000}` {
		t.Fatalf("synced scenario = %+v", scs)
	}
	sc := scs[0]

	// Dry run returns the merged rows without importing.
	res, stats, err := e.DryRun(ctx, &sc, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := sellersOf(res); got != "1,3" {
		t.Fatalf("dry run sellers = %s (%s)", got, StepNotes(stats))
	}
	if n := StepNotes(stats); !strings.Contains(n, "4 از 5") || !strings.Contains(n, "2 از 4") {
		t.Errorf("step notes = %s", n)
	}
	if strings.Join(res.Columns, ",") != "seller_id,seller_name,phone,last_spend_day,spend_30d,stopped_by_wallet,stop_reasons,usable_search" {
		t.Fatalf("columns = %v", res.Columns)
	}

	run, err := e.RunScenario(ctx, sc.ID, "manual", 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.SellersCount != 2 || run.CasesNew != 2 || !strings.Contains(run.Error.String, "از 5 ماند") {
		t.Fatalf("run = %+v", run)
	}
	// Seller 3 was kept without status rows: empty stop columns, balance from step 3.
	sg, err := st.LatestSignal(ctx, 3, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := e.Summarize("IT-M", ParseEvidence(sg.Evidence))
	text := ""
	for _, l := range lines {
		text += l.Label + ": " + l.Value + "\n"
	}
	for _, want := range []string{"۳۰ آبان", "۹۰۰ هزار تومان", "تغییر وضعیتی ثبت نشده"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary lacks %q:\n%s", want, text)
		}
	}

	// A raised threshold (admin setting) applies to the next run and the recheck.
	sc.ParamsJSON = `{"min_balance": 100000000}`
	mustExec(t, st.DB, `UPDATE data_sources SET last_run_at = NULL`) // skip the source's min interval
	if res, _, err := e.DryRun(ctx, &sc, false, 0); err != nil || len(res.Rows) != 0 {
		t.Fatalf("raised threshold: rows=%v err=%v", res, err)
	}
	mustExec(t, st.DB, `UPDATE data_sources SET last_run_at = NULL`)
	if res, _, err := e.DryRun(ctx, &sc, true, 1); err != nil || len(res.Rows) != 0 {
		t.Fatalf("raised threshold recheck: rows=%v err=%v", res, err)
	}

	// A scenario row without a code definition cannot run.
	other := store.Scenario{Code: "OLD-1", Name: "old", ScheduleKind: "manual", ScheduleTime: "10:00", ScheduleDay: 15, ParamsJSON: "{}"}
	oid, err := st.SaveScenario(ctx, other, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunScenario(ctx, oid, "manual", 0); err == nil || !strings.Contains(err.Error(), "در کد تعریف نشده") {
		t.Fatalf("undefined scenario ran: %v", err)
	}
}

func sellersOf(res *sources.Result) string {
	var ids []string
	for _, r := range res.Rows {
		ids = append(ids, r[0])
	}
	return strings.Join(ids, ",")
}
