package scenarios

// Call08 is the monthly search-ads spend drop (Human Touch CALL-08).
func Call08() *Definition {
	return &Definition{
		Code: "CALL-08",
		Name: "افت خرج ماهانهٔ سرچ‌ادز",
		Description: "خرج سرچ‌ادز ۳۰ روز اخیر نسبت به ۳۰ روز پیش از آن حداقل «حداقل افت» کمتر شده و خرج دورهٔ قبل " +
			"حداقل «حداقل خرج دورهٔ قبل» بوده است. ماهانه، روز ۱۵ ماه شمسی.",
		Priority: 10, ScheduleKind: "monthly_jalali", ScheduleTime: "10:00", ScheduleDay: 15, SignalTTLDays: 30,
		CallScript: "از آخرین دوره‌ای که هزینهٔ تبلیغاتتان بیشتر بود تا این دوره، در برنامهٔ فروش و تبلیغات چه تغییراتی اتفاق افتاد؟",
		Params: []Param{
			{Key: "min_prev", Label: "حداقل خرج دورهٔ قبل", Unit: "ریال", Default: 100000000},
			{Key: "min_drop", Label: "حداقل افت (۰ تا ۱؛ ۰٫۴ یعنی ۴۰٪)", Unit: "نسبت", Default: 0.4},
		},
		Steps: []Step{
			{Name: "سلرهایی که خرج سرچ‌ادزشان در ۳۰ روز اخیر افت کرده (با سگمنت)", Role: RoleAdService, File: "call08_candidates.sql"},
		},
		Recheck: &Step{Name: "آیا افت هنوز برقرار است؟", Role: RoleAdService, File: "call08_recheck.sql"},
		Summary: spendDropSummary,
	}
}

// spendDropSummary reads the list query's columns and, after a review, the merged recheck columns
// (the fresh "now" spend wins over the listed one).
func spendDropSummary(v Values) []Line {
	prev, prevOK := v.Num(v.pick("spend_prev_P", "spend_base_P"))
	cur, curOK := v.Num(v.pick("spend_now_C", "spend_cur_C"))
	var out []Line
	if prevOK {
		out = append(out, Line{Label: label("خرج سرچ‌ادز در ۳۰ روز قبل", JRange(v[v.pick("prev_from", "base_from")], v[v.pick("prev_to", "base_to")])), Value: Toman(prev)})
	}
	if curOK {
		out = append(out, Line{Label: label("خرج سرچ‌ادز در ۳۰ روز اخیر", JRange(v[v.pick("now_from", "cur_from")], v[v.pick("now_to", "cur_to")])), Value: Toman(cur)})
	}
	if prevOK && curOK && prev > 0 {
		out = append(out, Line{Label: "یعنی", Value: Percent((prev-cur)/prev) + " کاهش؛ " + Toman(prev-cur) + " کمتر خرج کرده", Strong: true})
	}
	if all, ok := v.Num("spend30_real_all_ads"); ok {
		out = append(out, Line{Label: "خرج پول واقعی در همهٔ تبلیغات (۳۰ روز اخیر، مبنای سگمنت)", Value: Toman(all)})
	}
	return out
}

// pick returns the first key that has a value (or the first key).
func (v Values) pick(keys ...string) string {
	for _, k := range keys {
		if v[k] != "" {
			return k
		}
	}
	return keys[0]
}

func label(base, rng string) string {
	if rng == "" {
		return base
	}
	return base + " (" + rng + ")"
}
