package scheduler

import (
	"database/sql"
	"testing"
	"time"

	"htcrm/internal/jalali"
	"htcrm/internal/store"
)

func TestDueTodayMonthly(t *testing.T) {
	d15 := jalali.ToTime(1405, 9, 15)
	if !DueToday("monthly_jalali", 15, d15) {
		t.Fatal("15 Azar should be due")
	}
	if DueToday("monthly_jalali", 15, d15.AddDate(0, 0, 1)) {
		t.Fatal("16 Azar should not be due")
	}
	// Mehr (month 7) has 30 days: schedule day 31 runs on 30 Mehr.
	if !DueToday("monthly_jalali", 31, jalali.ToTime(1405, 7, 30)) {
		t.Fatal("last day fallback")
	}
	if DueToday("monthly_jalali", 31, jalali.ToTime(1405, 7, 29)) {
		t.Fatal("29 Mehr should not be due")
	}
	if !DueToday("daily", 0, time.Now()) || DueToday("manual", 0, time.Now()) {
		t.Fatal("daily/manual")
	}
}

func TestSlotStart(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	now := time.Date(2026, 12, 3, 22, 57, 0, 0, tz)
	got := SlotStart(now, 10, 0)
	if want := time.Date(2026, 12, 3, 10, 0, 0, 0, tz); !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// 10:00 Tehran is 06:30 UTC: the bound passed to the DB must be the same instant.
	if got.UTC().Hour() != 6 || got.UTC().Minute() != 30 {
		t.Fatalf("UTC instant %v", got.UTC())
	}
}

func TestParseHHMM(t *testing.T) {
	if h, m, err := ParseHHMM("09:30"); err != nil || h != 9 || m != 30 {
		t.Fatal("parse")
	}
	for _, bad := range []string{"9", "25:00", "aa:bb", "10:60"} {
		if _, _, err := ParseHHMM(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestMinIntervalLeft(t *testing.T) {
	now := time.Now()
	src := &store.DataSource{MinIntervalSec: 300}
	if MinIntervalLeft(src, now) != 0 || MinIntervalLeft(nil, now) != 0 {
		t.Fatal("never-used source must be ready")
	}
	src.LastRunAt = sql.NullTime{Time: now.Add(-100 * time.Second), Valid: true}
	if got := MinIntervalLeft(src, now); got != 200*time.Second {
		t.Fatalf("left = %v", got)
	}
	src.LastRunAt.Time = now.Add(-time.Hour)
	if MinIntervalLeft(src, now) != 0 {
		t.Fatal("rested source must be ready")
	}
}

func TestMonthlySlot(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	// 13 Azar 1405 = 2026-12-04; day 15 of Azar = 2026-12-06.
	got := MonthlySlot(time.Date(2026, 12, 4, 12, 0, 0, 0, tz), 15, 10, 0)
	if want := time.Date(2026, 12, 6, 10, 0, 0, 0, tz); !got.Equal(want) {
		t.Fatalf("slot = %v, want %v", got, want)
	}
	// Day 31 in Azar (30 days) falls on its last day, 30 Azar = 2026-12-21.
	got = MonthlySlot(time.Date(2026, 12, 4, 12, 0, 0, 0, tz), 31, 10, 0)
	if want := time.Date(2026, 12, 21, 10, 0, 0, 0, tz); !got.Equal(want) {
		t.Fatalf("short month slot = %v, want %v", got, want)
	}
}
