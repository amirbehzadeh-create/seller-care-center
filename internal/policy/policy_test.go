package policy

import (
	"testing"
	"time"

	"htcrm/internal/planner"
)

func day(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC) }

func cal() planner.Calendar {
	var c planner.Calendar
	for i := 0; i < 5; i++ {
		c.Template[i] = planner.DayCfg{Working: true, Capacity: 10}
	}
	c.Overrides = map[string]int{}
	return c
}

func TestSuppressionAfterSuccess(t *testing.T) {
	succ := day(2026, 12, 1)
	s := CheckSuppression(Contact{LastSuccess: &succ}, Cooldown{SuccessDays: 14}, day(2026, 12, 6))
	if !s.Suppressed || !s.Until.Equal(day(2026, 12, 15)) || s.Note == "" {
		t.Fatalf("got %+v", s)
	}
	s = CheckSuppression(Contact{LastSuccess: &succ}, Cooldown{SuccessDays: 14}, day(2026, 12, 15))
	if s.Suppressed {
		t.Fatal("cooldown should end on day 14")
	}
}

func TestSuppressionNoteWording(t *testing.T) {
	succ := day(2026, 12, 3) // 1405/09/12
	cd := Cooldown{SuccessDays: 14}
	cases := map[time.Time]string{
		day(2026, 12, 3): "تماس موفق در ۱۴۰۵/۰۹/۱۲ (امروز)؛ تا ۱۴۰۵/۰۹/۲۶ کال جدید ساخته نمی‌شود",
		day(2026, 12, 4): "تماس موفق در ۱۴۰۵/۰۹/۱۲ (دیروز)؛ تا ۱۴۰۵/۰۹/۲۶ کال جدید ساخته نمی‌شود",
		day(2026, 12, 8): "تماس موفق در ۱۴۰۵/۰۹/۱۲ (۵ روز پیش)؛ تا ۱۴۰۵/۰۹/۲۶ کال جدید ساخته نمی‌شود",
	}
	for today, want := range cases {
		if got := CheckSuppression(Contact{LastSuccess: &succ}, cd, today).Note; got != want {
			t.Errorf("%s:\n got  %s\n want %s", today.Format("2006-01-02"), got, want)
		}
	}
}

func TestSuppressionTakesLongest(t *testing.T) {
	succ := day(2026, 12, 1)
	unr := day(2026, 12, 5)
	s := CheckSuppression(Contact{LastSuccess: &succ, LastUnreachable: &unr}, Cooldown{SuccessDays: 3, UnreachableDays: 7}, day(2026, 12, 6))
	if !s.Until.Equal(day(2026, 12, 12)) {
		t.Fatalf("got %v", s.Until)
	}
}

func TestNoCooldownWhenZero(t *testing.T) {
	succ := day(2026, 12, 5)
	if CheckSuppression(Contact{LastSuccess: &succ}, Cooldown{}, day(2026, 12, 5)).Suppressed {
		t.Fatal("zero days means no cooldown")
	}
}

func TestAfterFailure(t *testing.T) {
	wed := day(2026, 12, 9)
	noAns := FailReason{Code: "no_answer", RetryDays: 1, CountsAttempt: true}
	d, err := AfterFailure(StepAuto, noAns, 1, 3, time.Time{}, wed, cal())
	if err != nil || !d.NotBefore.Equal(day(2026, 12, 12)) {
		t.Fatalf("auto retry: %+v %v", d, err)
	}
	d, _ = AfterFailure(StepNextDay, noAns, 1, 3, time.Time{}, wed, cal())
	if !d.NotBefore.Equal(day(2026, 12, 12)) {
		t.Fatalf("next day should skip Thu/Fri: %+v", d)
	}
	d, _ = AfterFailure(StepAuto, noAns, 3, 3, time.Time{}, wed, cal())
	if !d.CloseCase {
		t.Fatal("max attempts should close")
	}
	cb := FailReason{Code: "callback", CountsAttempt: false}
	d, err = AfterFailure(StepPickDate, cb, 5, 3, day(2026, 12, 13), wed, cal())
	if err != nil || !d.Pinned || !d.PinDate.Equal(day(2026, 12, 13)) {
		t.Fatalf("callback pick date: %+v %v", d, err)
	}
	if _, err = AfterFailure(StepPickDate, cb, 1, 3, day(2026, 12, 10), wed, cal()); err == nil {
		t.Fatal("Thursday must be rejected")
	}
	if _, err = AfterFailure(StepPickDate, cb, 1, 3, wed, wed, cal()); err == nil {
		t.Fatal("today must be rejected")
	}
	d, err = AfterFailure(StepToday, noAns, 1, 3, time.Time{}, wed, cal())
	if err != nil || !d.Pinned || !d.SameDay || !d.PinDate.Equal(wed) {
		t.Fatalf("later today: %+v %v", d, err)
	}
	if d, _ = AfterFailure(StepToday, noAns, 3, 3, time.Time{}, wed, cal()); !d.CloseCase {
		t.Fatal("later today still respects max attempts")
	}
	wrong := FailReason{Code: "wrong_number", Close: true}
	if d, _ = AfterFailure(StepAuto, wrong, 1, 3, time.Time{}, wed, cal()); !d.CloseCase {
		t.Fatal("closing reason should close")
	}
}
