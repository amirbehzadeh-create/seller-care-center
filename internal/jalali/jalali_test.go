package jalali

import (
	"testing"
	"time"
)

func d(y, m, dd int) time.Time { return time.Date(y, time.Month(m), dd, 0, 0, 0, 0, time.UTC) }

func TestKnownDates(t *testing.T) {
	cases := []struct {
		g          time.Time
		jy, jm, jd int
	}{
		{d(2026, 3, 21), 1405, 1, 1},
		{d(2026, 11, 22), 1405, 9, 1}, // report: 1 Azar 1405 = 2026-11-22
		{d(2026, 12, 6), 1405, 9, 15}, // SQL comment: 15 Azar 1405 = 2026-12-06
		{d(2026, 12, 3), 1405, 9, 12},
		{d(2025, 3, 20), 1403, 12, 30}, // 1403 is leap
		{d(2025, 3, 21), 1404, 1, 1},
		{d(2024, 3, 20), 1403, 1, 1},
	}
	for _, c := range cases {
		y, m, dd := FromTime(c.g)
		if y != c.jy || m != c.jm || dd != c.jd {
			t.Errorf("%s => %d/%d/%d want %d/%d/%d", c.g.Format("2006-01-02"), y, m, dd, c.jy, c.jm, c.jd)
		}
		back := ToTime(c.jy, c.jm, c.jd)
		if !back.Equal(c.g) {
			t.Errorf("ToTime(%d/%d/%d)=%s want %s", c.jy, c.jm, c.jd, back.Format("2006-01-02"), c.g.Format("2006-01-02"))
		}
	}
}

func TestRoundTripRange(t *testing.T) {
	start := d(2020, 1, 1)
	for i := 0; i < 365*12; i++ {
		g := start.AddDate(0, 0, i)
		y, m, dd := FromTime(g)
		if !ToTime(y, m, dd).Equal(g) {
			t.Fatalf("round trip failed at %s", g.Format("2006-01-02"))
		}
	}
}

func TestWeekday(t *testing.T) {
	// 2026-12-05 is a Saturday.
	if SatIndex(d(2026, 12, 5)) != 0 || WeekdayName(d(2026, 12, 5)) != "شنبه" {
		t.Fatal("Saturday index wrong")
	}
	if SatIndex(d(2026, 12, 4)) != 6 {
		t.Fatal("Friday index wrong")
	}
}
