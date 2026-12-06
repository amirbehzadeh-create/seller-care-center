package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// ScenarioSnapshot is a complete, already collected scenario result for the current local day.
type ScenarioSnapshot struct {
	Code     string
	Version  int
	AsOf     time.Time
	Receipt  string
	Complete bool
	Result   sources.Result
	Steps    []StepStat
}

var snapshotReceipt = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")

func (s ScenarioSnapshot) validate(sc *store.Scenario, def *scenarios.Definition, now time.Time) error {
	if !s.Complete || s.Result.Truncated || s.Code != sc.Code ||
		s.Version != sc.Version || !snapshotReceipt.MatchString(s.Receipt) {
		return fmt.Errorf("snapshot is incomplete or does not match the saved scenario version")
	}
	if s.AsOf.IsZero() || s.AsOf.After(now) ||
		s.AsOf.In(now.Location()).Format(time.DateOnly) != now.Format(time.DateOnly) {
		return fmt.Errorf("snapshot must belong to the current planning day")
	}
	if len(s.Result.Rows) > 500 || len(s.Steps) == 0 || len(s.Steps) != len(def.Steps) {
		return fmt.Errorf("snapshot row or step count is invalid")
	}
	cols := make(map[string]bool, len(s.Result.Columns))
	for _, c := range s.Result.Columns {
		k := strings.ToLower(strings.TrimSpace(c))
		if k == "" || cols[k] {
			return fmt.Errorf("snapshot has blank or duplicate columns")
		}
		cols[k] = true
	}
	if err := CheckColumns(s.Result.Columns, true); err != nil {
		return err
	}
	sellerCol := findCol(s.Result.Columns, colSeller)
	ids := make(map[int64]bool, len(s.Result.Rows))
	for _, row := range s.Result.Rows {
		if len(row) != len(s.Result.Columns) {
			return fmt.Errorf("snapshot row does not match the response columns")
		}
		id, err := strconv.ParseInt(strings.TrimSpace(row[sellerCol]), 10, 64)
		if err != nil || id <= 0 || ids[id] {
			return fmt.Errorf("snapshot requires a unique and valid seller per row")
		}
		ids[id] = true
	}
	for i, step := range s.Steps {
		if step.Name == "" || step.Kept < 0 || step.In < step.Kept ||
			(i > 0 && s.Steps[i-1].Kept != step.In) {
			return fmt.Errorf("snapshot stage counts do not reconcile")
		}
	}
	if s.Steps[len(s.Steps)-1].Kept != len(s.Result.Rows) {
		return fmt.Errorf("snapshot final stage count does not match its rows")
	}
	return nil
}
