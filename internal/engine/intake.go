package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"htcrm/internal/jalali"
	"htcrm/internal/store"
)

// ScheduleExternal is the schedule kind of a scenario whose data arrives through the daily intake
// (laptop collector or admin upload): the server scheduler never runs it and the recheck button is off.
const ScheduleExternal = "external"

// ScheduleExternalMonthly is the same, but the collector sends it only on the scenario's Jalali
// schedule day (e.g. the monthly spend drop on the 15th).
const ScheduleExternalMonthly = "external_monthly"

// IsExternal reports whether a schedule kind means "data arrives through the daily intake".
func IsExternal(kind string) bool { return kind == ScheduleExternal || kind == ScheduleExternalMonthly }

// IntakeDueToday reports whether an external scenario expects input on now's day.
func IntakeDueToday(kind string, scheduleDay int, now time.Time) bool {
	switch kind {
	case ScheduleExternal:
		return true
	case ScheduleExternalMonthly:
		_, m1, d := jalali.FromTime(now)
		if d == scheduleDay {
			return true
		}
		// Month shorter than scheduleDay: its last day.
		_, m2, _ := jalali.FromTime(now.AddDate(0, 0, 1))
		return m1 != m2 && d < scheduleDay
	}
	return false
}

// LastIntakeDue returns the start of the most recent day, today included, on which an external
// scenario expected input (today for daily ones).
func LastIntakeDue(kind string, scheduleDay int, now time.Time) (time.Time, bool) {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for i := 0; i <= 62; i++ {
		d := day.AddDate(0, 0, -i)
		if IntakeDueToday(kind, scheduleDay, d.Add(12*time.Hour)) {
			return d, true
		}
	}
	return time.Time{}, false
}

// intakeDue is one scenario's intake expectation for today. A monthly scenario whose day passed
// without a successful input stays due (catch-up) until one arrives, so a missed month is never
// silently lost.
type intakeDue struct {
	Due          bool      // the collector should send it today
	DueDay       time.Time // the schedule day it is for
	Overdue      bool      // the schedule day has passed and nothing arrived since
	ArrivedToday bool
	Last         *store.Run // latest intake run
}

func (e *Engine) intakeDueOf(ctx context.Context, sc *store.Scenario, now time.Time) (intakeDue, error) {
	var d intakeDue
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	due, ok := LastIntakeDue(sc.ScheduleKind, sc.ScheduleDay, now)
	if !ok {
		return d, nil
	}
	d.DueDay = due
	runs, err := e.St.Runs(ctx, sc.ID, 50)
	if err != nil {
		return d, err
	}
	arrivedSince := false
	for i := range runs {
		r := &runs[i]
		if r.TriggerKind != TriggerIngest {
			continue
		}
		if d.Last == nil {
			d.Last = r
		}
		if r.Status == "success" {
			if !r.StartedAt.Before(dayStart) {
				d.ArrivedToday = true
			}
			if !r.StartedAt.Before(due) {
				arrivedSince = true
			}
		}
	}
	switch {
	case due.Equal(dayStart):
		d.Due = true
	case !arrivedSince:
		d.Due, d.Overdue = true, true
	case d.ArrivedToday:
		// A catch-up arrived today: keep it on today's list so a forced resend still works.
		d.Due = true
	}
	return d, nil
}

// IntakeConfig is what the laptop collector needs from the server before it runs: the server is the
// source of truth for which scenarios to collect, their thresholds and their query versions.
type IntakeConfig struct {
	Day       string           `json:"day"`
	Scenarios []IntakeScenario `json:"scenarios"`
	Contacts  IntakeContacts   `json:"contacts"`
}

// IntakeScenario is one scenario to collect.
type IntakeScenario struct {
	Code    string         `json:"code"`
	Name    string         `json:"name"`
	Params  map[string]any `json:"params"`
	StepSHA []string       `json:"step_sha"`
	Roles   []string       `json:"roles"`
}

// IntakeContacts is the seller contacts query the collector runs for every snapshot's sellers.
type IntakeContacts struct {
	SQL  string `json:"sql"`
	SHA  string `json:"sha"`
	Role string `json:"role"`
}

// ContactsRole is the source role of the seller contacts database (Marketplace MySQL).
const ContactsRole = "marketplace_mysql"

// SHA256Hex is the hex sha256 of a query text (how query versions are compared).
func SHA256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// BuildIntakeConfig lists the active external scenarios with their effective parameters for today.
func (e *Engine) BuildIntakeConfig(ctx context.Context) (*IntakeConfig, error) {
	now := e.NowLocal()
	scs, err := e.St.Scenarios(ctx)
	if err != nil {
		return nil, err
	}
	cfg := &IntakeConfig{Day: now.Format("2006-01-02")}
	for i := range scs {
		sc := &scs[i]
		if !sc.Active || !IsExternal(sc.ScheduleKind) {
			continue
		}
		if d, err := e.intakeDueOf(ctx, sc, now); err != nil {
			return nil, err
		} else if !d.Due {
			continue
		}
		def := e.Defs.Get(sc.Code)
		if def == nil {
			continue
		}
		p, err := e.Params(sc, now)
		if err != nil {
			return nil, err
		}
		is := IntakeScenario{Code: sc.Code, Name: sc.Name, Params: p, StepSHA: StepHashes(def)}
		for _, st := range def.Steps {
			is.Roles = append(is.Roles, st.Role)
		}
		cfg.Scenarios = append(cfg.Scenarios, is)
	}
	// The connector pins exact texts: send the default text byte for byte when the panel setting is
	// the default (a browser textarea saves it with CRLF line ends and the panel trims it), otherwise
	// the setting with LF line ends.
	q := DefaultContactSQL
	if set, err := e.St.Settings(ctx); err == nil {
		v := strings.ReplaceAll(set[SettingContactSQL], "\r\n", "\n")
		if strings.TrimSpace(v) != "" && strings.TrimSpace(v) != strings.TrimSpace(DefaultContactSQL) {
			q = v
		}
	}
	cfg.Contacts = IntakeContacts{SQL: q, SHA: SHA256Hex(q), Role: ContactsRole}
	return cfg, nil
}

// IntakeStatus is today's intake state of one external scenario.
type IntakeStatus struct {
	ScenarioID   int64
	Code, Name   string
	ScheduleTime string
	DueToday     bool      // input is expected today (daily; a monthly one on its day or while overdue)
	DueDay       time.Time // the schedule day the expected input is for
	Overdue      bool      // a monthly schedule day passed with no input since (the collector catches it up)
	Late         bool      // overdue, or grace time after the schedule time has passed and nothing arrived today
	LastAt       *time.Time
	LastStatus   string
	LastError    string
	LastSellers  int
	ArrivedToday bool
}

// IntakeStatuses reports every active external scenario's latest intake run and whether its input
// is late (graceMinutes after its schedule time, or a missed monthly day).
func (e *Engine) IntakeStatuses(ctx context.Context, graceMinutes int) ([]IntakeStatus, error) {
	now := e.NowLocal()
	scs, err := e.St.Scenarios(ctx)
	if err != nil {
		return nil, err
	}
	var out []IntakeStatus
	for i := range scs {
		sc := &scs[i]
		if !sc.Active || !IsExternal(sc.ScheduleKind) {
			continue
		}
		d, err := e.intakeDueOf(ctx, sc, now)
		if err != nil {
			return nil, err
		}
		st := IntakeStatus{ScenarioID: sc.ID, Code: sc.Code, Name: sc.Name, ScheduleTime: sc.ScheduleTime,
			DueToday: d.Due, DueDay: d.DueDay, Overdue: d.Overdue && !d.ArrivedToday, ArrivedToday: d.ArrivedToday}
		if r := d.Last; r != nil {
			t := r.StartedAt.In(e.TZ)
			st.LastAt, st.LastStatus, st.LastSellers = &t, r.Status, r.SellersCount
			if r.Error.Valid {
				st.LastError = r.Error.String
			}
		}
		if st.DueToday && !st.ArrivedToday {
			if st.Overdue {
				st.Late = true
			} else if h, m, ok := hhmm(sc.ScheduleTime); ok && now.Hour()*60+now.Minute() >= h*60+m+graceMinutes {
				st.Late = true
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func hhmm(s string) (int, int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	for _, c := range s[:2] + s[3:] {
		if c < '0' || c > '9' {
			return 0, 0, false
		}
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	return h, m, h < 24 && m < 60
}
