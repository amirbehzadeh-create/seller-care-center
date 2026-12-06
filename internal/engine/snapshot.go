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
	// StepSHA is the sha256 of each step's SQL text the collector ran. When set, it must match the
	// server's definition (a laptop and a server on different query versions are refused).
	StepSHA []string `json:",omitempty"`
	// Profiles are the raw rows of the seller contacts query for the snapshot's sellers. When set,
	// rows need no phone column and the profiles are saved like a live contacts lookup.
	Profiles *sources.Result `json:",omitempty"`
}

// MaxSnapshotRows bounds a snapshot's final rows (the same cap as a source's default row limit).
const MaxSnapshotRows = 20000

// StepHashes returns the sha256 (hex) of each step's SQL text.
func StepHashes(def *scenarios.Definition) []string {
	out := make([]string, len(def.Steps))
	for i, st := range def.Steps {
		out[i] = SHA256Hex(st.SQL())
	}
	return out
}

func (s ScenarioSnapshot) versionMatches(sc *store.Scenario, def *scenarios.Definition) bool {
	if len(s.StepSHA) == 0 {
		return s.Version == sc.Version
	}
	want := StepHashes(def)
	if len(want) != len(s.StepSHA) {
		return false
	}
	for i := range want {
		if want[i] != s.StepSHA[i] {
			return false
		}
	}
	return true
}

var snapshotReceipt = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")

func (s ScenarioSnapshot) validate(sc *store.Scenario, def *scenarios.Definition, now time.Time) error {
	if !s.Complete || s.Result.Truncated || s.Code != sc.Code ||
		!s.versionMatches(sc, def) || !snapshotReceipt.MatchString(s.Receipt) {
		return fmt.Errorf("snapshot is incomplete or does not match the saved scenario version")
	}
	if s.AsOf.IsZero() || s.AsOf.After(now.Add(2*time.Minute)) ||
		s.AsOf.In(now.Location()).Format(time.DateOnly) != now.Format(time.DateOnly) {
		return fmt.Errorf("snapshot must belong to the current planning day")
	}
	if len(s.Result.Rows) > MaxSnapshotRows || len(s.Steps) == 0 || len(s.Steps) != len(def.Steps) {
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
	if err := CheckColumns(s.Result.Columns, s.Profiles == nil); err != nil {
		return err
	}
	if s.Profiles != nil {
		if s.Profiles.Truncated || len(s.Profiles.Rows) > 10*MaxSnapshotRows {
			return fmt.Errorf("snapshot profiles are incomplete or too large")
		}
		for _, row := range s.Profiles.Rows {
			if len(row) != len(s.Profiles.Columns) {
				return fmt.Errorf("snapshot profile row does not match its columns")
			}
		}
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
