package collector_test

// End to end: laptop collector -> stand-in connector program -> server intake API -> app database.
// Against a real MySQL; skipped unless HT_TEST_DSN is set (database name must contain "test").

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"htcrm/internal/collector"
	"htcrm/internal/engine"
	"htcrm/internal/jalali"
	"htcrm/internal/sources"
	"htcrm/internal/store"
	"htcrm/internal/web"
)

// fakeConnector answers like seller_care_daily.py: by alias and query text, with fixed rows.
const fakeConnector = `import json, sys
req = json.load(sys.stdin)
a, q = req["alias"], req["sql"]
def ok(cols, rows): print(json.dumps({"status": "ok", "columns": cols, "rows": rows, "truncated": False, "receipt": "r"}))
if a == "down":
    print(json.dumps({"status": "error", "phase": "connect", "code": "CONNECT_FAILED_OSError"})); sys.exit(2)
if a == "ch":
    ok(["seller_id", "segment", "last_spend_day", "quiet_full_days", "spend_30d"], [["1", "MS", "2026-11-20", "9", "5000000"], ["2", "HS", "2026-11-21", "8", "7000000"]])
elif a == "shared":
    ok(["seller_id", "stop_reasons"], [["1", "paused_wallet_exhausted"]])
elif "marketplace_seller_contacts" in q:
    ok(["seller_id", "business_name", "first_name", "last_name", "register_phone", "old_register_phone", "contact_id", "contact_role",
        "contact_title", "contact_first_name", "contact_last_name", "mobile_phone", "phone", "internal_phone", "contact_active",
        "is_restricted_number", "is_default_contact"],
       [["1", "Shop One", "Ali", "A", "09120000001", "", "11", "account_owner", "", "Reza", "R", "09350000001", "", "", "1", "0", "1"]])
else:
    assert sorted(req["params"]["seller_ids"]) == [1, 2], req["params"]
    assert req["params"]["min_balance"] == 2000000, req["params"]
    ok(["seller_id", "usable_search", "cash", "gift_open_general", "cheque_payer"], [["1", "2500000", "2000000", "500000", "0"]])
`

func TestIntegrationCollectorToIntake(t *testing.T) {
	dsn := os.Getenv("HT_TEST_DSN")
	if dsn == "" {
		t.Skip("HT_TEST_DSN not set")
	}
	if !regexp.MustCompile(`/[^/?]*test[^/?]*(\?|$)`).MatchString(dsn) {
		t.Fatal("refusing to run: database name in HT_TEST_DSN must contain 'test'")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := engine.New(st, sources.New(st), tz, log)
	if err := eng.SyncDefinitions(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st.DB, `UPDATE scenarios SET active=1, schedule_kind='external', schedule_time='10:00' WHERE code='CALL-10'`)
	// The panel stores the contacts query trimmed and with CRLF line ends (browser textarea); the collector must still get the exact pinned text.
	if err := st.SetSetting(ctx, engine.SettingContactSQL, strings.ReplaceAll(strings.TrimSpace(engine.DefaultContactSQL), "\n", "\r\n")); err != nil {
		t.Fatal(err)
	}
	if cfg, err := eng.BuildIntakeConfig(ctx); err != nil || cfg.Contacts.SQL != engine.DefaultContactSQL {
		t.Fatalf("contacts query must be the exact default text: %v", err)
	}
	const key = "sci_0000000000000000000000000000000000000000000000000000000000000001"
	if _, err := st.CreateIntakeToken(ctx, "test laptop", engine.SHA256Hex(key), 0); err != nil {
		t.Fatal(err)
	}
	srv, err := web.New(eng, log, false)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	dir := t.TempDir()
	script := filepath.Join(dir, "fake_connector.py")
	if err := os.WriteFile(script, []byte(fakeConnector), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sources.EnvConnectorPython, py)
	t.Setenv(sources.EnvConnectorScript, script)
	cfg := &collector.Config{ServerURL: ts.URL, Token: key, OutDir: filepath.Join(dir, "out"), MaxRows: 20000, TimeoutSec: 60, TZ: tz, Log: log,
		Roles: map[string]string{"adservice_clickhouse": "ch", "shared_mysql": "shared", "marketplace_mysql": "mkt"}}

	// Wrong key: nothing is collected.
	bad := *cfg
	bad.Token = "sci_" + key[4:len(key)-1] + "2"
	if _, err := collector.Run(ctx, &bad); err == nil {
		t.Fatal("wrong key accepted")
	}

	out, err := collector.Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Code != "CALL-10" || out[0].Status != collector.StatusSent || out[0].Sellers != 1 {
		t.Fatalf("outcome %+v", out)
	}
	if info, err := os.Stat(out[0].File); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot file must be private: %v %v", info, err)
	}
	var open, case1 int
	st.DB.QueryRow(`SELECT COUNT(*) FROM signals WHERE seller_id=1 AND status='open'`).Scan(&open)
	st.DB.QueryRow(`SELECT COUNT(*) FROM cases WHERE seller_id=1 AND status='open'`).Scan(&case1)
	if open != 1 || case1 != 1 {
		t.Fatalf("seller 1: open signals %d, open cases %d", open, case1)
	}
	var other int
	st.DB.QueryRow(`SELECT COUNT(*) FROM signals WHERE seller_id=2`).Scan(&other)
	if other != 0 {
		t.Fatal("seller 2 (no balance row) must be dropped")
	}
	var phones int
	st.DB.QueryRow(`SELECT COUNT(*) FROM seller_phones WHERE seller_id=1`).Scan(&phones)
	if phones == 0 {
		t.Fatal("contact numbers from the laptop were not saved")
	}
	var trig string
	st.DB.QueryRow(`SELECT trigger_kind FROM runs ORDER BY id DESC LIMIT 1`).Scan(&trig)
	if trig != engine.TriggerIngest {
		t.Fatalf("trigger %q", trig)
	}
	var note string
	st.DB.QueryRow(`SELECT COALESCE(error,'') FROM runs ORDER BY id DESC LIMIT 1`).Scan(&note)
	if !strings.Contains(note, "اطلاعات تماس 1 سلر از ورودی روزانه گرفته شد") || strings.Contains(note, "بدون شمارهٔ تماس") {
		t.Fatalf("run note must report the pushed contacts: %q", note)
	}
	stats, err := eng.IntakeStatuses(ctx, 60)
	if err != nil || len(stats) != 1 || !stats[0].ArrivedToday {
		t.Fatalf("intake status %+v %v", stats, err)
	}

	// Same day again: final state is respected, nothing is queried again.
	out2, _ := collector.Run(ctx, cfg)
	var runs int
	st.DB.QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&runs)
	if out2[0].Status != collector.StatusSent || runs != 1 {
		t.Fatalf("second run should be skipped: %+v runs=%d", out2, runs)
	}

	// A snapshot from another query version is refused by the server.
	b, _ := os.ReadFile(out[0].File)
	var snap engine.ScenarioSnapshot
	json.Unmarshal(b, &snap)
	snap.StepSHA[0] = engine.SHA256Hex("other")
	b, _ = json.Marshal(snap)
	tampered := filepath.Join(dir, "tampered.json")
	os.WriteFile(tampered, b, 0o600)
	if err := collector.PushFile(ctx, cfg, "CALL-10", tampered); err == nil || collector.IsUnreachable(err) {
		t.Fatalf("other query version must be refused, got %v", err)
	}

	// A database that cannot be reached: retryable, and nothing is sent.
	down := *cfg
	down.Force = true
	down.Roles = map[string]string{"adservice_clickhouse": "down", "shared_mysql": "shared", "marketplace_mysql": "mkt"}
	out3, _ := collector.Run(ctx, &down)
	if out3[0].Status != collector.StatusNotSent || !collector.Retryable(out3) {
		t.Fatalf("unreachable database: %+v", out3)
	}

	// Server down after collecting: the file is kept and re-pushed later without querying again.
	gone := *cfg
	gone.Force = true
	gone.ServerURL = "http://127.0.0.1:1"
	if _, err := collector.Run(ctx, &gone); err == nil || !collector.IsUnreachable(err) {
		t.Fatalf("server down must be reported as unreachable: %v", err)
	}

	// A monthly intake whose day (yesterday) passed without input is asked for again (catch-up)
	// and shown as late, until an input arrives on or after that day.
	now := time.Now().In(tz)
	if engine.IntakeDueToday(engine.ScheduleExternalMonthly, jalaliDay(now.AddDate(0, 0, -1)), now) {
		t.Skip("today is also yesterday's schedule day (month end); catch-up part skipped")
	}
	mustExec(t, st.DB, `UPDATE scenarios SET active=1, schedule_kind='external_monthly', schedule_time='10:00', schedule_day=? WHERE code='CALL-08'`,
		jalaliDay(now.AddDate(0, 0, -1)))
	var sc08 int64
	st.DB.QueryRow(`SELECT id FROM scenarios WHERE code='CALL-08'`).Scan(&sc08)
	monthly := func() (bool, engine.IntakeStatus) {
		t.Helper()
		cfg, err := eng.BuildIntakeConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		asked := false
		for _, s := range cfg.Scenarios {
			asked = asked || s.Code == "CALL-08"
		}
		stats, err := eng.IntakeStatuses(ctx, 60)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range stats {
			if s.Code == "CALL-08" {
				return asked, s
			}
		}
		t.Fatal("CALL-08 missing from intake statuses")
		return false, engine.IntakeStatus{}
	}
	ingest := func(at time.Time) int64 {
		t.Helper()
		id, err := st.CreateRun(ctx, sc08, 1, engine.TriggerIngest, at, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.FinishRun(ctx, store.Run{ID: id, Status: "success"}); err != nil {
			t.Fatal(err)
		}
		mustExec(t, st.DB, `UPDATE runs SET started_at=? WHERE id=?`, at.UTC(), id)
		return id
	}
	if asked, s := monthly(); !asked || !s.Overdue || !s.Late || !s.DueToday {
		t.Fatalf("missed monthly day must be asked again and late: asked=%v %+v", asked, s)
	}
	ingest(now.AddDate(0, 0, -2)) // before the schedule day: does not count
	if asked, s := monthly(); !asked || !s.Overdue {
		t.Fatalf("an input from before the schedule day must not end the catch-up: asked=%v %+v", asked, s)
	}
	id := ingest(now)
	if asked, s := monthly(); !asked || s.Overdue || s.Late || !s.ArrivedToday {
		t.Fatalf("catch-up arrived today: asked=%v %+v", asked, s)
	}
	mustExec(t, st.DB, `UPDATE runs SET started_at=? WHERE id=?`, now.AddDate(0, 0, -1).UTC(), id)
	if asked, s := monthly(); asked || s.DueToday || s.Late {
		t.Fatalf("input on the schedule day: not asked again: asked=%v %+v", asked, s)
	}
}

func jalaliDay(t time.Time) int {
	_, _, d := jalali.FromTime(t)
	return d
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

const testDBLock = "htcrm_integration_tests"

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
