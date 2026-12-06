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
