package scenarios

// DemoDefinitions are the sample scenarios on the local fake database (role "demo"). They are
// registered only when HT_DEMO=true and never point at company data.
func DemoDefinitions() []*Definition {
	c08, c10 := Call08(), Call10()
	return []*Definition{
		{
			Code: "DEMO-08", Name: "افت خرج ماهانه (نمونه)", Demo: true, StartActive: true,
			Description: "نمونهٔ CALL-08 روی دادهٔ ساختگی.",
			Priority:    10, ScheduleKind: "monthly_jalali", ScheduleTime: "10:00", ScheduleDay: 15, SignalTTLDays: 30,
			CallScript: c08.CallScript,
			Params:     c08.Params,
			Steps:      []Step{{Name: "افت خرج (نمونه)", Role: RoleDemo, File: "demo08_candidates.sql"}},
			Recheck:    &Step{Name: "افت هنوز برقرار است؟", Role: RoleDemo, File: "demo08_recheck.sql"},
			Summary:    spendDropSummary,
		},
		{
			Code: "DEMO-10", Name: "هفت روز بدون خرج با موجودی (نمونه)", Demo: true, StartActive: true,
			Description: "نمونهٔ سه‌مرحله‌ای CALL-10 روی دادهٔ ساختگی.",
			Priority:    20, ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true,
			CallScript: c10.CallScript,
			Params:     c10.Params,
			Steps: []Step{
				{Name: "سلرهای ساکت (نمونه)", Role: RoleDemo, File: "demo10_a_quiet.sql"},
				{Name: "علت توقف (نمونه)", Role: RoleDemo, File: "demo10_b_stop_reason.sql", Missing: MissingKeep,
					Keep: notStoppedByWallet, KeepText: c10.Steps[1].KeepText},
				{Name: "موجودی (نمونه)", Role: RoleDemo, File: "demo10_c_balance.sql", KeepText: "فقط سلرهای با موجودی بیشتر از حداقل"},
			},
			Recheck: &Step{Name: "هنوز خرج نکرده و موجودی دارد؟", Role: RoleDemo, File: "demo10_recheck.sql"},
			Summary: quietSummary,
		},
		{
			Code: "DEMO-03", Name: "توقف کمپین به‌خاطر کیف پول (نمونه)", Demo: true, StartActive: true,
			Description: "کمپین سلر HS/MS حداقل «ساعت توقف» به‌خاطر کمبود موجودی متوقف مانده و موجودی حداکثر «سقف موجودی» است.",
			Priority:    30, ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true, SignalTTLDays: 7,
			CallScript: "از آخرین باری که این کمپین اجرا می‌شد تا امروز چه اتفاقی افتاد؟",
			Params: []Param{
				{Key: "min_hours", Label: "حداقل ساعت توقف", Unit: "ساعت", Default: 72},
				{Key: "max_balance", Label: "سقف موجودی", Unit: "ریال", Default: 1000000},
			},
			Steps:   []Step{{Name: "کمپین‌های متوقف به‌خاطر کیف پول (نمونه)", Role: RoleDemo, File: "demo03_candidates.sql"}},
			Recheck: &Step{Name: "هنوز متوقف است؟", Role: RoleDemo, File: "demo03_recheck.sql"},
			Summary: walletStopSummary,
		},
	}
}

func walletStopSummary(v Values) []Line {
	var out []Line
	if t := v["title"]; t != "" {
		out = append(out, Line{Label: "کمپین", Value: t})
	}
	if h, ok := v.Num("hours_stopped"); ok {
		out = append(out, Line{Label: "مدت توقف", Value: FaInt(h) + " ساعت", Strong: true})
	}
	if b, ok := v.Num("balance"); ok {
		out = append(out, Line{Label: "موجودی کیف پول", Value: Toman(b), Strong: true})
	}
	return out
}
