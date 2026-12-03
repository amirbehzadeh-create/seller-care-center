// Package jalali converts between Gregorian and Jalali (Persian) calendar dates.
// Algorithm: port of the widely used jalaali-js conversion (Borkowski's method).
package jalali

import (
	"fmt"
	"time"
)

var breaks = []int{-61, 9, 38, 199, 426, 686, 756, 818, 1111, 1181, 1210,
	1635, 2060, 2097, 2192, 2262, 2324, 2394, 2456, 3178}

func div(a, b int) int { return a / b }
func mod(a, b int) int { return a - (a/b)*b }

// jalCal returns leap info, the Gregorian year and the March day of Farvardin 1.
func jalCal(jy int) (leap, gy, march int) {
	bl := len(breaks)
	gy = jy + 621
	leapJ := -14
	jp := breaks[0]
	jump := 0
	for i := 1; i < bl; i++ {
		jm := breaks[i]
		jump = jm - jp
		if jy < jm {
			break
		}
		leapJ = leapJ + div(jump, 33)*8 + div(mod(jump, 33), 4)
		jp = jm
	}
	n := jy - jp
	leapJ = leapJ + div(n, 33)*8 + div(mod(n, 33)+3, 4)
	if mod(jump, 33) == 4 && jump-n == 4 {
		leapJ++
	}
	leapG := div(gy, 4) - div((div(gy, 100)+1)*3, 4) - 150
	march = 20 + leapJ - leapG
	if jump-n < 6 {
		n = n - jump + div(jump+4, 33)*33
	}
	leap = mod(mod(n+1, 33)-1, 4)
	if leap == -1 {
		leap = 4
	}
	return
}

func g2d(gy, gm, gd int) int {
	d := div((gy+div(gm-8, 6)+100100)*1461, 4) + div(153*mod(gm+9, 12)+2, 5) + gd - 34840408
	d = d - div(div(gy+100100+div(gm-8, 6), 100)*3, 4) + 752
	return d
}

func d2g(jdn int) (gy, gm, gd int) {
	j := 4*jdn + 139361631
	j = j + div(div(4*jdn+183187720, 146097)*3, 4)*4 - 3908
	i := div(mod(j, 1461), 4)*5 + 308
	gd = div(mod(i, 153), 5) + 1
	gm = mod(div(i, 153), 12) + 1
	gy = div(j, 1461) - 100100 + div(8-gm, 6)
	return
}

func j2d(jy, jm, jd int) int {
	_, gy, march := jalCal(jy)
	return g2d(gy, 3, march) + (jm-1)*31 - div(jm, 7)*(jm-7) + jd - 1
}

func d2j(jdn int) (jy, jm, jd int) {
	gy, _, _ := d2g(jdn)
	jy = gy - 621
	leap, _, march := jalCal(jy)
	jdn1f := g2d(gy, 3, march)
	k := jdn - jdn1f
	if k >= 0 {
		if k <= 185 {
			jm = 1 + div(k, 31)
			jd = mod(k, 31) + 1
			return
		}
		k -= 186
	} else {
		jy--
		k += 179
		if leap == 1 {
			k++
		}
	}
	jm = 7 + div(k, 30)
	jd = mod(k, 30) + 1
	return
}

// FromTime returns the Jalali date of the calendar day of t (t's own Y/M/D fields are used).
func FromTime(t time.Time) (y, m, d int) {
	return d2j(g2d(t.Year(), int(t.Month()), t.Day()))
}

// ToTime returns the Gregorian date (UTC midnight) for a Jalali date.
func ToTime(jy, jm, jd int) time.Time {
	gy, gm, gd := d2g(j2d(jy, jm, jd))
	return time.Date(gy, time.Month(gm), gd, 0, 0, 0, 0, time.UTC)
}

// Format renders t's calendar day as YYYY/MM/DD in Jalali.
func Format(t time.Time) string {
	y, m, d := FromTime(t)
	return fmt.Sprintf("%04d/%02d/%02d", y, m, d)
}

// FaDigits converts ASCII digits in s to Persian digits.
func FaDigits(s string) string {
	r := []rune(s)
	for i, c := range r {
		if c >= '0' && c <= '9' {
			r[i] = '۰' + (c - '0')
		}
	}
	return string(r)
}

var weekdayNames = [7]string{"شنبه", "یکشنبه", "دوشنبه", "سه‌شنبه", "چهارشنبه", "پنجشنبه", "جمعه"}

// WeekdayName returns the Persian weekday name of t's calendar day.
func WeekdayName(t time.Time) string { return weekdayNames[SatIndex(t)] }

// SatIndex returns the weekday index with Saturday = 0 ... Friday = 6.
func SatIndex(t time.Time) int { return (int(t.Weekday()) + 1) % 7 }
