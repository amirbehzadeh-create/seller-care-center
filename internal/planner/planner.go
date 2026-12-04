package planner

import (
	"sort"
	"time"
)

// Task is a pending call attempt as the planner sees it.
type Task struct {
	ID           int64
	Priority     int       // lower number = called sooner (scenario priority of the case's primary reason)
	CaseCreated  time.Time // tie-breaker: older cases first
	Overdue      bool      // missed its planned day at least once
	OverdueSince time.Time // original planned day (first missed day)
	Pinned       bool      // user fixed a specific day
	PinnedDate   time.Time
	NotBefore    time.Time // zero = no constraint (used for "next day" / automatic retry)
	// CalledToday: the case was already called today and counted in Input.UsedToday, so placing
	// this task on today costs no extra capacity.
	CalledToday bool
}

// Input is everything one planning pass needs.
type Input struct {
	Today     time.Time
	Cal       Calendar
	UsedToday int // distinct cases already called today, whatever the outcome; they consume today's capacity
	Horizon   int // number of working days to plan ahead
	Tasks     []Task
}

// Result maps task IDs to planned days. Backlog tasks did not fit in the horizon.
// Unpinned lists pinned tasks that lost their pin because their day no longer had room
// (for example after capacity was reduced); they were planned like normal tasks.
type Result struct {
	Planned  map[int64]time.Time
	Backlog  []int64
	Unpinned []int64
	Days     []time.Time
}

// Plan assigns tasks to working days without ever exceeding a day's capacity.
//
// Order of filling:
//  1. pinned tasks on their own day (if the day still has room),
//  2. everything else by scenario priority; within one priority overdue tasks first
//     (oldest original day first), then older cases.
//
// A task with NotBefore is placed on the first day >= NotBefore with room.
// The function is deterministic: the same input always gives the same output.
func Plan(in Input) Result {
	res := Result{Planned: map[int64]time.Time{}}
	today := Day(in.Today)
	horizon := in.Horizon
	if horizon < 1 {
		horizon = 1
	}
	days := in.Cal.WorkingDays(today, horizon)
	res.Days = days
	remaining := make([]int, len(days))
	index := map[string]int{}
	for i, d := range days {
		remaining[i] = in.Cal.Capacity(d)
		if d.Equal(today) {
			remaining[i] -= in.UsedToday
			if remaining[i] < 0 {
				remaining[i] = 0
			}
		}
		index[DateKey(d)] = i
	}
	var last time.Time
	if len(days) > 0 {
		last = days[len(days)-1]
	}

	var pinned, normal []Task
	for _, t := range in.Tasks {
		if t.Pinned && !t.PinnedDate.IsZero() && !Day(t.PinnedDate).Before(today) {
			pinned = append(pinned, t)
		} else {
			t.Pinned = false
			normal = append(normal, t)
		}
	}

	sort.SliceStable(pinned, func(i, j int) bool {
		a, b := pinned[i], pinned[j]
		if !a.PinnedDate.Equal(b.PinnedDate) {
			return a.PinnedDate.Before(b.PinnedDate)
		}
		return less(a, b)
	})
	for _, t := range pinned {
		pd := Day(t.PinnedDate)
		if len(days) > 0 && pd.After(last) {
			// Beyond the planning window: keep the pin; it is checked when the day enters the window.
			res.Planned[t.ID] = pd
			continue
		}
		if i, ok := index[DateKey(pd)]; ok && (remaining[i] > 0 || free(t, pd, today)) {
			if !free(t, pd, today) {
				remaining[i]--
			}
			res.Planned[t.ID] = pd
			continue
		}
		res.Unpinned = append(res.Unpinned, t.ID)
		t.Pinned = false
		if t.NotBefore.Before(pd) {
			t.NotBefore = pd
		}
		normal = append(normal, t)
	}

	sort.SliceStable(normal, func(i, j int) bool { return less(normal[i], normal[j]) })
	for _, t := range normal {
		placed := false
		for i, d := range days {
			if remaining[i] == 0 && !free(t, d, today) {
				continue
			}
			if !t.NotBefore.IsZero() && d.Before(Day(t.NotBefore)) {
				continue
			}
			if !free(t, d, today) {
				remaining[i]--
			}
			res.Planned[t.ID] = d
			placed = true
			break
		}
		if !placed {
			res.Backlog = append(res.Backlog, t.ID)
		}
	}
	return res
}

// free reports whether placing t on day d costs no capacity (its case was already counted today).
func free(t Task, d, today time.Time) bool { return t.CalledToday && d.Equal(today) }

// less orders unpinned tasks: scenario priority first; within the same priority,
// overdue tasks (oldest original day first), then older cases.
func less(a, b Task) bool {
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	if a.Overdue != b.Overdue {
		return a.Overdue
	}
	if a.Overdue && !a.OverdueSince.Equal(b.OverdueSince) {
		return a.OverdueSince.Before(b.OverdueSince)
	}
	if !a.CaseCreated.Equal(b.CaseCreated) {
		return a.CaseCreated.Before(b.CaseCreated)
	}
	return a.ID < b.ID
}
