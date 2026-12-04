// Package scheduler triggers scheduled scenario runs and daily maintenance.
// Runs are executed one after another (never in parallel) to protect the source databases.
package scheduler

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/engine"
	"htcrm/internal/jalali"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// Scheduler checks once a minute what is due.
type Scheduler struct {
	E *engine.Engine
}

// Start runs the loop until ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	s.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context) {
	release, err := s.E.St.Lock(ctx, "ht_scheduler", 0)
	if err != nil {
		return // another instance is ticking
	}
	defer release()
	now := s.E.NowLocal()

	// Daily maintenance (rollover, TTL, planning) once per day after 00:05.
	if now.Hour() > 0 || now.Minute() >= 5 {
		set, err := s.E.St.Settings(ctx)
		if err == nil && set["last_maintenance_day"] != now.Format("2006-01-02") {
			if err := s.E.Maintenance(ctx); err != nil {
				s.E.Log.Error("maintenance", "err", err)
			} else {
				_ = s.E.St.SetSetting(ctx, "last_maintenance_day", now.Format("2006-01-02"))
				s.E.Log.Info("maintenance done")
			}
		}
	}

	scs, err := s.E.St.Scenarios(ctx)
	if err != nil {
		s.E.Log.Error("scheduler scenarios", "err", err)
		return
	}
	for _, sc := range scs {
		if ctx.Err() != nil {
			return
		}
		due, why := s.isDue(ctx, &sc, now)
		if !due {
			if why != "" {
				s.E.Log.Debug("scenario not due", "scenario", sc.Code, "why", why)
			}
			continue
		}
		s.E.Log.Info("scheduled run", "scenario", sc.Code)
		if _, err := s.E.RunScenario(ctx, sc.ID, "schedule", 0); err != nil {
			s.E.Log.Warn("scheduled run failed", "scenario", sc.Code, "err", err)
		}
	}
}

// DueToday reports whether a scenario's schedule includes the calendar day of now.
func DueToday(kind string, scheduleDay int, now time.Time) bool {
	switch kind {
	case "daily":
		return true
	case "monthly_jalali":
		_, _, d := jalali.FromTime(now)
		if d == scheduleDay {
			return true
		}
		// Month shorter than scheduleDay (e.g. day 31 in a 30-day month): run on its last day.
		_, m1, _ := jalali.FromTime(now)
		_, m2, _ := jalali.FromTime(now.AddDate(0, 0, 1))
		return m1 != m2 && d < scheduleDay
	}
	return false
}

// ParseHHMM parses "HH:MM".
func ParseHHMM(s string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("ساعت %q نامعتبر است (نمونه: 10:30)", s)
	}
	h, e1 := strconv.Atoi(parts[0])
	m, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("ساعت %q نامعتبر است (نمونه: 10:30)", s)
	}
	return h, m, nil
}

const maxScheduledFailuresPerDay = 3

// SlotStart is today's scheduled run time (h:m on now's calendar day, in now's location).
func SlotStart(now time.Time, h, m int) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
}

func (s *Scheduler) isDue(ctx context.Context, sc *store.Scenario, now time.Time) (bool, string) {
	if !sc.Active || sc.ScheduleKind == "manual" {
		return false, ""
	}
	if !DueToday(sc.ScheduleKind, sc.ScheduleDay, now) {
		return false, ""
	}
	h, m, err := ParseHHMM(sc.ScheduleTime)
	if err != nil {
		return false, err.Error()
	}
	if now.Hour()*60+now.Minute() < h*60+m {
		return false, ""
	}
	def, err := s.E.Def(sc)
	if err != nil {
		return false, err.Error()
	}
	// Every step's source must be mapped and active, and inside its allowed hours. A missing or
	// inactive source is a configuration error: it is let through once a day so the run fails at
	// once (before any query) and the admin sees it in the run history, instead of a silent skip.
	srcs, cfgErr := s.E.StepSources(ctx, def)
	if cfgErr == nil {
		for _, src := range srcs {
			if ok, _ := sources.InAllowedHours(src.AllowedHours, now.Hour()); !ok {
				return false, "outside allowed hours of " + src.Name
			}
		}
	}
	// A successful run started at or after today's scheduled time already gave fresh data, even if an
	// admin started it by hand: do not query the source again. A manual run before that time does not count.
	done, err := s.E.St.DoneRunsSince(ctx, sc.ID, SlotStart(now, h, m))
	if err != nil {
		return false, err.Error()
	}
	if done > 0 {
		return false, ""
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	okRuns, failed, lastFail, err := s.E.St.ScheduledRunsSince(ctx, sc.ID, midnight)
	if err != nil {
		return false, err.Error()
	}
	if okRuns > 0 {
		return false, ""
	}
	if cfgErr != nil {
		if failed > 0 {
			return false, "source configuration error already reported today"
		}
		return true, ""
	}
	// The first step's source is still inside its minimum interval (e.g. another scenario just ran
	// on it): wait for a later tick without recording a failure.
	if wait := MinIntervalLeft(srcs[0], time.Now()); wait > 0 {
		return false, "source busy for " + wait.String()
	}
	if failed >= maxScheduledFailuresPerDay {
		return false, "too many failures today"
	}
	if lastFail.Valid && time.Since(lastFail.Time) < 30*time.Minute {
		return false, "waiting after failure"
	}
	return true, ""
}

// MinIntervalLeft is how long a source must still rest before a list-building run may use it.
func MinIntervalLeft(src *store.DataSource, now time.Time) time.Duration {
	if src == nil || !src.LastRunAt.Valid {
		return 0
	}
	wait := time.Duration(src.MinIntervalSec)*time.Second - now.Sub(src.LastRunAt.Time)
	if wait < 0 {
		return 0
	}
	return wait
}

// Missed is a monthly run that has not succeeded since its scheduled time.
type Missed struct {
	ScenarioID int64
	Code, Name string
	Slot       time.Time // the scheduled run time that was missed
}

// missedGrace is how long after the scheduled time a monthly run may still be retrying
// (3 attempts, 30 minutes apart) before it is reported as missed.
const missedGrace = 3 * time.Hour

// MonthlySlot returns the scheduled time of a monthly_jalali scenario in the Jalali month of t:
// day scheduleDay at h:m, or the month's last day when the month is shorter.
func MonthlySlot(t time.Time, scheduleDay, h, m int) time.Time {
	jy, jm, _ := jalali.FromTime(t)
	ny, nm := jy, jm+1
	if nm > 12 {
		ny, nm = jy+1, 1
	}
	last := jalali.ToTime(ny, nm, 1).AddDate(0, 0, -1)
	_, _, lastDay := jalali.FromTime(last)
	d := scheduleDay
	if d > lastDay {
		d = lastDay
	}
	g := jalali.ToTime(jy, jm, d)
	return time.Date(g.Year(), g.Month(), g.Day(), h, m, 0, 0, t.Location())
}

// MissedMonthly lists active monthly scenarios with no successful run since their last scheduled
// time (more than missedGrace ago). There is no automatic catch-up: the admin decides to run it
// by hand (decision 2026-12-04); the panel shows a warning until a run succeeds.
func MissedMonthly(ctx context.Context, st *store.Store, now time.Time) ([]Missed, error) {
	scs, err := st.Scenarios(ctx)
	if err != nil {
		return nil, err
	}
	var out []Missed
	for _, sc := range scs {
		if !sc.Active || sc.ScheduleKind != "monthly_jalali" {
			continue
		}
		h, m, err := ParseHHMM(sc.ScheduleTime)
		if err != nil {
			continue
		}
		slot := MonthlySlot(now, sc.ScheduleDay, h, m)
		if slot.After(now) {
			// This month's run is still ahead: check last month's.
			_, _, d := jalali.FromTime(now)
			slot = MonthlySlot(now.AddDate(0, 0, -d), sc.ScheduleDay, h, m)
		}
		if now.Sub(slot) < missedGrace {
			continue
		}
		done, err := st.DoneRunsSince(ctx, sc.ID, slot)
		if err != nil {
			return nil, err
		}
		if done == 0 {
			out = append(out, Missed{ScenarioID: sc.ID, Code: sc.Code, Name: sc.Name, Slot: slot})
		}
	}
	return out, nil
}
