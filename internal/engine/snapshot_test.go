package engine

import (
	"testing"
	"time"

	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

func TestScenarioSnapshotRequiresCompleteUniqueRows(t *testing.T) {
	sc := &store.Scenario{Code: "CALL-10", Version: 2}
	def := scenarios.Call10()
	s := &ScenarioSnapshot{
		Code: sc.Code, Version: sc.Version, AsOf: time.Now(), Receipt: "832aba37-5c0d-4106-8116-4b36bff72806",
		Complete: true,
		Result:   sources.Result{Columns: []string{"seller_id", "phone", "segment"}, Rows: [][]string{{"11", "", "MS"}}},
		Steps:    []StepStat{{Name: "first", In: 3, Kept: 3}, {Name: "second", In: 3, Kept: 2}, {Name: "third", In: 2, Kept: 1}},
	}
	if err := s.validate(sc, def, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.Result.Truncated = true
	if err := s.validate(sc, def, time.Now()); err == nil {
		t.Fatal("truncated snapshot accepted")
	}
	s.Result.Truncated = false
	s.Result.Rows = append(s.Result.Rows, s.Result.Rows[0])
	s.Steps[2].Kept = 2
	if err := s.validate(sc, def, time.Now()); err == nil {
		t.Fatal("duplicate seller accepted")
	}
}

func TestIntakeDueToday(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	day15 := time.Date(2026, 12, 6, 10, 0, 0, 0, tz) // 15 Azar 1405
	day16 := day15.AddDate(0, 0, 1)
	if !IntakeDueToday(ScheduleExternal, 15, day16) {
		t.Fatal("daily external is due every day")
	}
	if !IntakeDueToday(ScheduleExternalMonthly, 15, day15) || IntakeDueToday(ScheduleExternalMonthly, 15, day16) {
		t.Fatal("monthly external is due only on its Jalali day")
	}
	if IntakeDueToday("monthly_jalali", 15, day15) || !IsExternal(ScheduleExternalMonthly) || IsExternal("daily") {
		t.Fatal("only external kinds are intake kinds")
	}
}

func TestLastIntakeDue(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	day15 := time.Date(2026, 12, 6, 10, 0, 0, 0, tz) // 15 Azar 1405
	start15 := time.Date(2026, 12, 6, 0, 0, 0, 0, tz)
	if d, ok := LastIntakeDue(ScheduleExternalMonthly, 15, day15); !ok || !d.Equal(start15) {
		t.Fatalf("on its day: %v %v", d, ok)
	}
	if d, ok := LastIntakeDue(ScheduleExternalMonthly, 15, day15.AddDate(0, 0, 9)); !ok || !d.Equal(start15) {
		t.Fatalf("nine days later the due day is still the 15th: %v", d)
	}
	if d, ok := LastIntakeDue(ScheduleExternalMonthly, 15, day15.AddDate(0, 0, -1)); !ok || !d.Equal(start15.AddDate(0, 0, -30)) {
		t.Fatalf("the day before: last month's 15th (15 Aban, 30 days earlier): %v", d)
	}
	if d, ok := LastIntakeDue(ScheduleExternal, 15, day15); !ok || !d.Equal(start15) {
		t.Fatalf("daily: today: %v", d)
	}
	if _, ok := LastIntakeDue("daily", 15, day15); ok {
		t.Fatal("server-run kinds have no intake day")
	}
}
