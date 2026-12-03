package sources

import (
	"testing"
	"time"
)

func TestInAllowedHours(t *testing.T) {
	cases := []struct {
		w    string
		h    int
		want bool
	}{
		{"", 3, true}, {"6-10", 6, true}, {"6-10", 9, true}, {"6-10", 10, false}, {"6-10", 5, false},
		{"22-4", 23, true}, {"22-4", 2, true}, {"22-4", 12, false},
	}
	for _, c := range cases {
		got, err := InAllowedHours(c.w, c.h)
		if err != nil || got != c.want {
			t.Errorf("%q h=%d got %v err %v", c.w, c.h, got, err)
		}
	}
	if _, err := InAllowedHours("abc", 1); err == nil {
		t.Fatal("expected error")
	}
}

func TestTokenBucket(t *testing.T) {
	e := &Executor{}
	p := &pool{tokens: 2, last: time.Now()}
	if !e.takeToken(p, 2) || !e.takeToken(p, 2) {
		t.Fatal("first two should pass")
	}
	if e.takeToken(p, 2) {
		t.Fatal("third should be limited")
	}
	p.last = p.last.Add(-time.Minute)
	if !e.takeToken(p, 2) {
		t.Fatal("refill after a minute")
	}
}

func TestEnvPattern(t *testing.T) {
	if !EnvNamePattern.MatchString("HT_SRC_ADSERVICE") || EnvNamePattern.MatchString("HT_DB_DSN") || EnvNamePattern.MatchString("PATH") {
		t.Fatal("env pattern wrong")
	}
}
