package scenarios

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/jalali"
)

// Num parses a numeric evidence value ("" or garbage = 0, false).
func (v Values) Num(k string) (float64, bool) {
	s := strings.TrimSpace(v[k])
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// Toman renders a rial amount for an agent: "۱۲۰ میلیون تومان", "۸٫۵ میلیون تومان", "۹۵۰ هزار تومان".
func Toman(rial float64) string {
	t := rial / 10
	neg := t < 0
	t = math.Abs(t)
	var s string
	switch {
	case t >= 1e9:
		s = short(t/1e9) + " میلیارد تومان"
	case t >= 1e6:
		s = short(t/1e6) + " میلیون تومان"
	case t >= 1e3:
		s = short(t/1e3) + " هزار تومان"
	default:
		s = strconv.FormatFloat(math.Round(t), 'f', 0, 64) + " تومان"
	}
	if neg {
		s = "منفی " + s
	}
	return jalali.FaDigits(s)
}

// short keeps one decimal below 100 ("8.5", "12.3", "120") with a Persian decimal separator.
func short(x float64) string {
	if x >= 100 {
		return strconv.FormatFloat(math.Round(x), 'f', 0, 64)
	}
	r := math.Round(x*10) / 10
	if r == math.Trunc(r) {
		return strconv.FormatFloat(r, 'f', 0, 64)
	}
	return strings.Replace(strconv.FormatFloat(r, 'f', 1, 64), ".", "٫", 1)
}

// TomanOf renders a rial evidence value, or "—" when it is missing.
func (v Values) TomanOf(k string) string {
	if f, ok := v.Num(k); ok {
		return Toman(f)
	}
	return "—"
}

// Percent renders a ratio (0.69) as "۶۹٪".
func Percent(ratio float64) string {
	return jalali.FaDigits(strconv.FormatFloat(math.Round(ratio*100), 'f', 0, 64)) + "٪"
}

// FaInt renders a whole number with Persian digits.
func FaInt(f float64) string {
	return jalali.FaDigits(strconv.FormatFloat(math.Round(f), 'f', 0, 64))
}

var monthNames = [12]string{"فروردین", "اردیبهشت", "خرداد", "تیر", "مرداد", "شهریور", "مهر", "آبان", "آذر", "دی", "بهمن", "اسفند"}

// parseDay reads "2026-11-04" (optionally with a time part).
func parseDay(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// JDay renders a Gregorian day value as "۱۳ آبان" ("" when it cannot be read).
func JDay(s string) string {
	t, ok := parseDay(s)
	if !ok {
		return ""
	}
	_, m, d := jalali.FromTime(t)
	return jalali.FaDigits(fmt.Sprint(d)) + " " + monthNames[m-1]
}

// JRange renders "۱۳ مهر تا ۱۲ آبان".
func JRange(from, to string) string {
	a, b := JDay(from), JDay(to)
	if a == "" || b == "" {
		return ""
	}
	return a + " تا " + b
}
