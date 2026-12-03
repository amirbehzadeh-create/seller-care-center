// Package planner holds the working calendar and the capacity-based call planner.
// Dates are calendar days represented as time.Time at UTC midnight.
package planner

import (
	"time"

	"htcrm/internal/jalali"
)

// DayCfg is the default configuration of one weekday.
type DayCfg struct {
	Working  bool
	Capacity int
}

// Calendar answers "how many calls can we make on day d".
// Template is indexed Saturday=0 ... Friday=6. Overrides (key YYYY-MM-DD) win over the template:
// an override of 0 closes a day (holiday); a positive override opens or resizes it.
type Calendar struct {
	Template  [7]DayCfg
	Overrides map[string]int
}

// DateKey formats a calendar day.
func DateKey(d time.Time) string { return d.Format("2006-01-02") }

// Day normalises t to its calendar day (keeps t's own Y/M/D).
func Day(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Capacity returns the call capacity of day d (0 = no calls that day).
func (c Calendar) Capacity(d time.Time) int {
	if v, ok := c.Overrides[DateKey(d)]; ok {
		if v < 0 {
			return 0
		}
		return v
	}
	cfg := c.Template[jalali.SatIndex(d)]
	if !cfg.Working || cfg.Capacity < 0 {
		return 0
	}
	return cfg.Capacity
}

// IsWorking reports whether calls can be planned on d.
func (c Calendar) IsWorking(d time.Time) bool { return c.Capacity(d) > 0 }

// maxScan bounds calendar scans so a misconfigured calendar (all days closed) cannot loop forever.
const maxScan = 370

// WorkingDays returns up to n working days starting at from (inclusive).
func (c Calendar) WorkingDays(from time.Time, n int) []time.Time {
	var out []time.Time
	d := Day(from)
	for i := 0; i < maxScan && len(out) < n; i++ {
		if c.IsWorking(d) {
			out = append(out, d)
		}
		d = d.AddDate(0, 0, 1)
	}
	return out
}

// AddWorkingDays returns the n-th working day strictly after from (n >= 1).
// ok is false when no such day exists within the scan window.
func (c Calendar) AddWorkingDays(from time.Time, n int) (time.Time, bool) {
	if n < 1 {
		n = 1
	}
	d := Day(from)
	found := 0
	for i := 0; i < maxScan; i++ {
		d = d.AddDate(0, 0, 1)
		if c.IsWorking(d) {
			found++
			if found == n {
				return d, true
			}
		}
	}
	return time.Time{}, false
}
