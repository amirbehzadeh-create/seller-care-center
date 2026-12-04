package planner

import (
	"testing"
	"time"
)

func day(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC) }

// Sat..Wed working with capacity c, Thu/Fri closed.
func weekCal(c int) Calendar {
	var cal Calendar
	for i := 0; i < 5; i++ {
		cal.Template[i] = DayCfg{Working: true, Capacity: c}
	}
	cal.Overrides = map[string]int{}
	return cal
}

// 2026-12-05 = Saturday.
var sat = day(2026, 12, 5)

func countPerDay(r Result) map[string]int {
	m := map[string]int{}
	for _, d := range r.Planned {
		m[DateKey(d)]++
	}
	return m
}

func TestNeverExceedsCapacity(t *testing.T) {
	cal := weekCal(3)
	var tasks []Task
	for i := 1; i <= 20; i++ {
		tasks = append(tasks, Task{ID: int64(i), Priority: 1, CaseCreated: sat.Add(time.Duration(i) * time.Minute)})
	}
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: tasks})
	for k, n := range countPerDay(r) {
		if n > 3 {
			t.Fatalf("day %s has %d > 3", k, n)
		}
	}
	if len(r.Planned) != 15 || len(r.Backlog) != 5 {
		t.Fatalf("planned=%d backlog=%d", len(r.Planned), len(r.Backlog))
	}
}

func TestSkipsThursdayFriday(t *testing.T) {
	cal := weekCal(1)
	// Wednesday 2026-12-09; next working day must be Saturday 12-12.
	wed := day(2026, 12, 9)
	r := Plan(Input{Today: wed, Cal: cal, Horizon: 3, Tasks: []Task{{ID: 1}, {ID: 2}}})
	if !r.Planned[1].Equal(wed) || !r.Planned[2].Equal(day(2026, 12, 12)) {
		t.Fatalf("got %v", r.Planned)
	}
}

func TestPriorityBeforeOverdue(t *testing.T) {
	cal := weekCal(2)
	tasks := []Task{
		{ID: 1, Priority: 1, CaseCreated: sat},
		{ID: 2, Priority: 3, CaseCreated: sat, Overdue: true, OverdueSince: day(2026, 12, 2)},
		{ID: 3, Priority: 2, CaseCreated: sat},
		{ID: 4, Priority: 1, CaseCreated: sat.Add(time.Hour)},
		{ID: 5, Priority: 1, CaseCreated: sat.Add(2 * time.Hour), Overdue: true, OverdueSince: day(2026, 12, 3)},
	}
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 3, Tasks: tasks})
	// Priority 1 first; within priority 1 the overdue task (5) comes before newer non-overdue ones.
	if !r.Planned[5].Equal(sat) || !r.Planned[1].Equal(sat) {
		t.Fatalf("priority-1 overdue + oldest priority-1 should be today: %v", r.Planned)
	}
	if !r.Planned[4].Equal(day(2026, 12, 6)) || !r.Planned[3].Equal(day(2026, 12, 6)) {
		t.Fatalf("next: remaining priority 1, then priority 2: %v", r.Planned)
	}
	if !r.Planned[2].Equal(day(2026, 12, 7)) {
		t.Fatalf("overdue low priority waits for higher priorities: %v", r.Planned)
	}
}

func TestUsedTodayConsumesCapacity(t *testing.T) {
	cal := weekCal(3)
	r := Plan(Input{Today: sat, Cal: cal, UsedToday: 3, Horizon: 2, Tasks: []Task{{ID: 1}}})
	if r.Planned[1].Equal(sat) {
		t.Fatal("today is full, task must go to next day")
	}
}

// A case already called today (and counted in UsedToday) can be retried today at no extra cost.
func TestCalledTodayRetryIsFree(t *testing.T) {
	cal := weekCal(2)
	tasks := []Task{{ID: 1, CalledToday: true}, {ID: 2, CaseCreated: sat}, {ID: 3, CaseCreated: sat.Add(time.Hour)}}
	r := Plan(Input{Today: sat, Cal: cal, UsedToday: 1, Horizon: 3, Tasks: tasks})
	if !r.Planned[1].Equal(sat) || !r.Planned[2].Equal(sat) || r.Planned[3].Equal(sat) {
		t.Fatalf("plan = %v", r.Planned)
	}
}

func TestPinnedRespectedAndOverflowUnpinned(t *testing.T) {
	cal := weekCal(1)
	mon := day(2026, 12, 7)
	tasks := []Task{
		{ID: 1, Pinned: true, PinnedDate: mon, CaseCreated: sat},
		{ID: 2, Pinned: true, PinnedDate: mon, CaseCreated: sat.Add(time.Hour)},
		{ID: 3, Priority: 1},
	}
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: tasks})
	if !r.Planned[1].Equal(mon) {
		t.Fatalf("pin lost: %v", r.Planned)
	}
	if len(r.Unpinned) != 1 || r.Unpinned[0] != 2 {
		t.Fatalf("expected task 2 unpinned, got %v", r.Unpinned)
	}
	// unpinned task keeps NotBefore = its pinned date, so it lands on/after Monday, never before.
	if r.Planned[2].Before(mon) {
		t.Fatalf("unpinned task moved earlier than its pinned day: %v", r.Planned[2])
	}
	if !r.Planned[3].Equal(sat) {
		t.Fatalf("normal task should take Saturday: %v", r.Planned[3])
	}
}

func TestNotBefore(t *testing.T) {
	cal := weekCal(5)
	tue := day(2026, 12, 8)
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: []Task{{ID: 1, NotBefore: tue}}})
	if !r.Planned[1].Equal(tue) {
		t.Fatalf("got %v", r.Planned[1])
	}
}

func TestCapacityChangeReplans(t *testing.T) {
	cal := weekCal(4)
	var tasks []Task
	for i := 1; i <= 8; i++ {
		tasks = append(tasks, Task{ID: int64(i), CaseCreated: sat.Add(time.Duration(i) * time.Minute)})
	}
	r1 := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: tasks})
	if countPerDay(r1)[DateKey(sat)] != 4 {
		t.Fatal("expected 4 on Saturday")
	}
	cal.Overrides[DateKey(sat)] = 2
	r2 := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: tasks})
	c := countPerDay(r2)
	if c[DateKey(sat)] != 2 || c[DateKey(day(2026, 12, 6))] != 4 || c[DateKey(day(2026, 12, 7))] != 2 {
		t.Fatalf("replan after capacity change wrong: %v", c)
	}
}

func TestHolidayOverride(t *testing.T) {
	cal := weekCal(2)
	cal.Overrides[DateKey(sat)] = 0
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 1, Tasks: []Task{{ID: 1}}})
	if !r.Planned[1].Equal(day(2026, 12, 6)) {
		t.Fatalf("holiday not skipped: %v", r.Planned[1])
	}
}

func TestAllClosedCalendarDoesNotLoop(t *testing.T) {
	var cal Calendar
	r := Plan(Input{Today: sat, Cal: cal, Horizon: 5, Tasks: []Task{{ID: 1}}})
	if len(r.Backlog) != 1 {
		t.Fatal("task should be backlog when no working days")
	}
	if _, ok := cal.AddWorkingDays(sat, 1); ok {
		t.Fatal("no working day expected")
	}
}

func TestDeterministic(t *testing.T) {
	cal := weekCal(2)
	tasks := []Task{{ID: 5}, {ID: 3}, {ID: 9}, {ID: 1}}
	a := Plan(Input{Today: sat, Cal: cal, Horizon: 3, Tasks: tasks})
	b := Plan(Input{Today: sat, Cal: cal, Horizon: 3, Tasks: []Task{{ID: 1}, {ID: 9}, {ID: 3}, {ID: 5}}})
	for id, d := range a.Planned {
		if !b.Planned[id].Equal(d) {
			t.Fatalf("non-deterministic for %d", id)
		}
	}
}

func TestAddWorkingDays(t *testing.T) {
	cal := weekCal(1)
	wed := day(2026, 12, 9)
	d, _ := cal.AddWorkingDays(wed, 1)
	if !d.Equal(day(2026, 12, 12)) {
		t.Fatalf("got %s", DateKey(d))
	}
	d, _ = cal.AddWorkingDays(wed, 2)
	if !d.Equal(day(2026, 12, 13)) {
		t.Fatalf("got %s", DateKey(d))
	}
}
