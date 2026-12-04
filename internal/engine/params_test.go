package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"htcrm/internal/scenarios"
	"htcrm/internal/sqlguard"
	"htcrm/internal/store"
)

func TestRecheckParamsUseTehranDays(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &Engine{TZ: tz}
	p, err := e.Params(&store.Scenario{}, time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	// 21:00 UTC on Dec 5 is already Dec 6 in Tehran (00:30).
	e.AddRecheckParams(p, 42, time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 5, 21, 0, 0, 0, time.UTC))
	for k, want := range map[string]any{"seller_id": int64(42), "first_detected_day": "2026-11-05", "detected_day": "2026-12-06", "list_day": "2026-12-20"} {
		if p[k] != want {
			t.Errorf("%s = %v, want %v", k, p[k], want)
		}
	}
	for _, name := range []string{"detected_day", "first_detected_day", "seller_id"} {
		if _, err := e.Params(&store.Scenario{ParamsJSON: `{"` + name + `": "x"}`}, time.Now()); err == nil {
			t.Errorf("scenario parameter %s should be refused as reserved", name)
		}
	}
}

// The contact query in docs/queries passes the guard and needs only the parameters the panel fills.
// (Scenario queries are tested in internal/scenarios.)
func TestDocQueriesValidate(t *testing.T) {
	files, _ := filepath.Glob("../../docs/queries/*.sql")
	if len(files) == 0 {
		t.Skip("no queries")
	}
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &Engine{TZ: tz}
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := sqlguard.Validate(string(body)); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		p, err := e.Params(&store.Scenario{}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		p["seller_ids"] = []int64{1, 2}
		if _, _, err := sqlguard.Bind(string(body), p); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// A scenario defined in code supplies its default thresholds; saved settings win.
func TestParamsUseDefinitionDefaults(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &Engine{TZ: tz, Defs: scenarios.Default(false)}
	p, err := e.Params(&store.Scenario{Code: "CALL-10", ParamsJSON: `{"min_balance": 5000000}`}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p["quiet_days"] != int64(7) || p["min_balance"] != int64(5000000) {
		t.Errorf("params = %v", p)
	}
}
