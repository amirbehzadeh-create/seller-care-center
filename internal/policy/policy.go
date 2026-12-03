// Package policy holds the business rules that decide whether a seller may be called
// and what happens after a failed call. Pure functions, no I/O.
package policy

import (
	"errors"
	"fmt"
	"time"

	"htcrm/internal/jalali"
	"htcrm/internal/planner"
)

// Contact is what we know about the last closing contacts of a seller.
type Contact struct {
	LastSuccess     *time.Time // last successful call
	LastUnreachable *time.Time // last case closed as unreachable / max attempts
}

// Cooldown settings in calendar days.
type Cooldown struct {
	SuccessDays     int
	UnreachableDays int
}

// Suppression says whether a new signal must not create a call, and why.
type Suppression struct {
	Suppressed bool
	Until      time.Time // first day a call may be created again
	Note       string    // human readable reason shown in history
}

// CheckSuppression decides suppression for a new or still-open signal on calendar day today.
func CheckSuppression(c Contact, cd Cooldown, today time.Time) Suppression {
	today = planner.Day(today)
	best := Suppression{}
	try := func(at *time.Time, days int, label string) {
		if at == nil || days <= 0 {
			return
		}
		d := planner.Day(*at)
		until := d.AddDate(0, 0, days)
		if today.Before(until) {
			s := Suppression{
				Suppressed: true,
				Until:      until,
				Note: jalali.FaDigits(fmt.Sprintf("%s در %s (%s)؛ تا %s کال جدید ساخته نمی‌شود",
					label, jalali.Format(d), daysAgo(int(today.Sub(d).Hours()/24)), jalali.Format(until))),
			}
			if !best.Suppressed || s.Until.After(best.Until) {
				best = s
			}
		}
	}
	try(c.LastSuccess, cd.SuccessDays, "تماس موفق")
	try(c.LastUnreachable, cd.UnreachableDays, "پرونده با «در دسترس نبود» بسته شد")
	return best
}

// daysAgo phrases a past calendar-day distance for notes shown to agents.
func daysAgo(n int) string {
	switch n {
	case 0:
		return "امروز"
	case 1:
		return "دیروز"
	default:
		return fmt.Sprintf("%d روز پیش", n)
	}
}

// FailReason is the admin-configured behaviour of one failure reason.
type FailReason struct {
	Code          string
	Close         bool // close the case (e.g. wrong number, not interested)
	RetryDays     int  // working days until automatic retry
	CountsAttempt bool // counts towards max attempts (a requested callback does not)
}

// NextStep modes chosen by the agent after a failed call.
const (
	StepAuto     = "auto"
	StepNextDay  = "next_day"
	StepPickDate = "pick_date"
	StepClose    = "close"
	StepToday    = "later_today" // try again later the same day (e.g. no answer in the morning)
)

// Decision is what to do with the case after a failed call.
type Decision struct {
	CloseCase bool
	CloseNote string
	Pinned    bool
	PinDate   time.Time
	NotBefore time.Time
	SameDay   bool // retry today: the case already holds today's capacity, no extra room needed
}

// AfterFailure decides the follow-up of a failed call.
// attempts = number of counted failed attempts on this case INCLUDING this one.
func AfterFailure(step string, reason FailReason, attempts, maxAttempts int, picked time.Time,
	today time.Time, cal planner.Calendar) (Decision, error) {
	today = planner.Day(today)
	if step == StepClose {
		return Decision{CloseCase: true, CloseNote: "بستن دستی پس از تماس ناموفق"}, nil
	}
	if reason.Close {
		return Decision{CloseCase: true, CloseNote: "علت ناموفق از نوع «بستن پرونده» است"}, nil
	}
	if reason.CountsAttempt && maxAttempts > 0 && attempts >= maxAttempts {
		return Decision{CloseCase: true, CloseNote: fmt.Sprintf("به سقف %d تلاش ناموفق رسید", maxAttempts)}, nil
	}
	switch step {
	case StepToday:
		return Decision{Pinned: true, PinDate: today, SameDay: true}, nil
	case StepNextDay:
		d, ok := cal.AddWorkingDays(today, 1)
		if !ok {
			return Decision{}, errors.New("هیچ روز کاری در تقویم پیدا نشد")
		}
		return Decision{NotBefore: d}, nil
	case StepPickDate:
		p := planner.Day(picked)
		if picked.IsZero() {
			return Decision{}, errors.New("روز تماس بعدی انتخاب نشده است")
		}
		if !p.After(today) {
			return Decision{}, errors.New("روز انتخاب‌شده باید بعد از امروز باشد")
		}
		if !cal.IsWorking(p) {
			return Decision{}, errors.New("روز انتخاب‌شده روز کاری نیست یا ظرفیت آن صفر است")
		}
		return Decision{Pinned: true, PinDate: p}, nil
	case StepAuto, "":
		n := reason.RetryDays
		if n < 1 {
			n = 1
		}
		d, ok := cal.AddWorkingDays(today, n)
		if !ok {
			return Decision{}, errors.New("هیچ روز کاری در تقویم پیدا نشد")
		}
		return Decision{NotBefore: d}, nil
	}
	return Decision{}, fmt.Errorf("گام بعدی نامعتبر: %s", step)
}
