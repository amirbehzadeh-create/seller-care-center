package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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

// Every ready-made query in docs/queries must pass the guard and need only built-in parameters.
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
		// A "-- params: {...}" line in the file holds the scenario parameters to paste into the panel.
		sc := &store.Scenario{}
		if m := regexp.MustCompile(`(?m)^-- params: (\{.*\})\s*$`).FindStringSubmatch(string(body)); m != nil {
			sc.ParamsJSON = m[1]
		}
		p, err := e.Params(sc, time.Now())
		if err != nil {
			t.Errorf("%s: params: %v", f, err)
			continue
		}
		if strings.Contains(filepath.Base(f), "recheck") {
			e.AddRecheckParams(p, 1, time.Now(), time.Now())
		}
		if filepath.Base(f) == "contacts.sql" {
			p["seller_ids"] = []int64{1, 2}
		}
		if _, _, err := sqlguard.Bind(string(body), p); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
