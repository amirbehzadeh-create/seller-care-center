package scenarios

import (
	"strings"
	"testing"

	"htcrm/internal/sqlguard"
)

// Every query of every scenario passes the guard and needs only the parameters the engine provides.
func TestQueriesValidateAndBind(t *testing.T) {
	for _, d := range Default(true).All() {
		if len(d.Steps) == 0 {
			t.Errorf("%s: no steps", d.Code)
			continue
		}
		used := map[string]bool{}
		check := func(name string, s Step, extra map[string]any) {
			p := map[string]any{"as_of": "2026-12-04 10:00:00", "as_of_utc": "2026-12-04 06:30:00", "list_day": "2026-12-04", "today": "2026-12-04"}
			for k, v := range d.DefaultParams() {
				p[k] = v
			}
			for k, v := range extra {
				p[k] = v
			}
			q := s.SQL()
			if err := sqlguard.Validate(q); err != nil {
				t.Errorf("%s %s: %v", d.Code, name, err)
				return
			}
			if _, _, err := sqlguard.Bind(q, p); err != nil {
				t.Errorf("%s %s: %v", d.Code, name, err)
			}
			for _, n := range sqlguard.Names(q) {
				used[n] = true
			}
			if s.Role == "" || RoleLabel(s.Role) == s.Role {
				t.Errorf("%s %s: unknown role %q", d.Code, name, s.Role)
			}
		}
		for i, s := range d.Steps {
			extra := map[string]any{}
			if i > 0 {
				extra["seller_ids"] = []int64{1, 2}
			}
			check(s.Name, s, extra)
		}
		if d.Recheck != nil {
			check("recheck", *d.Recheck, map[string]any{"seller_id": int64(1), "detected_day": "2026-12-01", "first_detected_day": "2026-11-01"})
		}
		for _, p := range d.Params {
			if !used[p.Key] {
				t.Errorf("%s: parameter %s is not used by any query", d.Code, p.Key)
			}
		}
		if d.Demo != (d.Steps[0].Role == RoleDemo) {
			t.Errorf("%s: demo scenarios (and only they) use the demo role", d.Code)
		}
	}
	if Default(false).Get("DEMO-08") != nil {
		t.Error("demo scenarios must not be registered outside demo mode")
	}
}

func TestToman(t *testing.T) {
	for rial, want := range map[float64]string{
		1200000000:  "۱۲۰ میلیون تومان",
		85000000:    "۸٫۵ میلیون تومان",
		9500000:     "۹۵۰ هزار تومان",
		25000000000: "۲٫۵ میلیارد تومان",
		5000:        "۵۰۰ تومان",
	} {
		if got := Toman(rial); got != want {
			t.Errorf("Toman(%v) = %q, want %q", rial, got, want)
		}
	}
	if got := Percent(0.687); got != "۶۹٪" {
		t.Errorf("Percent = %q", got)
	}
	if got := JDay("2026-11-04"); got != "۱۳ آبان" {
		t.Errorf("JDay = %q", got)
	}
}

func TestSummaries(t *testing.T) {
	lines := Call08().Summary(Values{"spend_prev_P": "1500000000", "spend_cur_C": "500000000", "spend_lost": "1000000000",
		"prev_from": "2026-10-05", "prev_to": "2026-11-03", "cur_from": "2026-11-04", "cur_to": "2026-12-03"})
	text := join(lines)
	for _, want := range []string{"۱۵۰ میلیون تومان", "۵۰ میلیون تومان", "۶۷٪ کاهش", "۱۰۰ میلیون تومان کمتر", "۱۳ آبان تا ۱۲ آذر"} {
		if !strings.Contains(text, want) {
			t.Errorf("CALL-08 summary lacks %q:\n%s", want, text)
		}
	}
	// After a review the evidence is the recheck row.
	if text := join(Call08().Summary(Values{"spend_base_P": "1500000000", "spend_now_C": "1400000000"})); !strings.Contains(text, "۷٪ کاهش") {
		t.Errorf("CALL-08 recheck summary:\n%s", text)
	}
	text = join(Call10().Summary(Values{"last_spend_day": "2026-11-20", "quiet_full_days": "13", "spend_30d": "300000000", "spend_days_30d": "10",
		"stopped_by_wallet": "0", "stop_reasons": "", "usable_search": "50000000", "cash": "30000000", "gift_open_general": "20000000"}))
	for _, want := range []string{"۲۹ آبان", "۱۳ روز کامل", "۳۰ میلیون تومان در ۱۰ روز", "روزی ۳ میلیون تومان", "۵ میلیون تومان", "تغییر وضعیتی ثبت نشده"} {
		if !strings.Contains(text, want) {
			t.Errorf("CALL-10 summary lacks %q:\n%s", want, text)
		}
	}
	text = join(Call03().Summary(Values{"stopped_campaigns": "2", "campaign_titles": "کمپین الف | کمپین ب", "hours_stopped": "100",
		"usable_search": "800000", "cash": "500000", "gift_open_general": "300000", "cheque_payer": "1", "sellable_products": "3", "campaign_products": "5"}))
	for _, want := range []string{"۲ کمپین متوقف", "کمپین الف، کمپین ب", "۱۰۰ ساعت (حدود ۴ روز)", "۸۰ هزار تومان", "با چک", "۳ کالای فعال و موجود از ۵"} {
		if !strings.Contains(text, want) {
			t.Errorf("CALL-03 summary lacks %q:\n%s", want, text)
		}
	}
}

// Rule from 2026-12-04: a wallet stop does not exclude a seller from CALL-10; the balance boundary
// itself is included; cheque payers stay out.
func TestCall10Rule(t *testing.T) {
	d := Call10()
	if d.Steps[1].Keep != nil || d.Steps[1].Missing != MissingKeep {
		t.Error("CALL-10 step 2 must not drop anyone")
	}
	for _, q := range []string{d.Steps[2].SQL(), d.Recheck.SQL()} {
		if !strings.Contains(q, "usable_search >= :min_balance") {
			t.Errorf("balance boundary must be inclusive:\n%s", q)
		}
	}
	if !strings.Contains(d.Steps[2].SQL(), "cheque_payer = 0") {
		t.Error("cheque payers must stay out of CALL-10")
	}
}

func join(ls []Line) string {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l.Label + ": " + l.Value + "\n")
	}
	return b.String()
}
