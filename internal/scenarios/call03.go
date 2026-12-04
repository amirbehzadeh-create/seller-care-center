package scenarios

import "strings"

// Call03 is "campaign stopped by an empty wallet and not resumed" (Human Touch CALL-03).
// Three queries on three servers: stopped campaigns with sellable products (shared MySQL),
// low usable balance (marketplace MySQL), HS/MS segment (ClickHouse).
// Cheque payers stay and are flagged in the summary (approved by Amir, 2026-12-04): the system itself
// paused the campaign for an empty wallet, so an unreadable cheque balance does not change the reason.
func Call03() *Definition {
	return &Definition{
		Code: "CALL-03",
		Name: "توقف کمپین با کیف پول خالی",
		Description: "کمپین سلر HS/MS به‌خاطر تمام‌شدن کیف پول متوقف شده، حداقل «حداقل ساعت توقف» گذشته و دوباره شروع نشده، " +
			"کمپین هنوز قابل‌ادامه است و دست‌کم یک کالای فعال و موجود دارد؛ موجودی قابل‌مصرف حداکثر «سقف موجودی» است. روزانه.",
		Priority: 30, ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true, SignalTTLDays: 7,
		CallScript: "از آخرین باری که این کمپین اجرا می‌شد تا امروز چه اتفاقی افتاد؟",
		Params: []Param{
			{Key: "min_hours", Label: "حداقل ساعت توقف", Unit: "ساعت", Default: 72},
			{Key: "max_balance", Label: "سقف موجودی قابل‌مصرف (خود مرز هم شامل)", Unit: "ریال", Default: 1000000},
		},
		Steps: []Step{
			{Name: "کمپین‌هایی که به‌خاطر کیف پول متوقف مانده‌اند و کالای قابل‌فروش دارند", Role: RoleShared, File: "call03_a_stopped.sql"},
			{Name: "موجودی قابل‌مصرف سرچ‌ادز (نقد + کارت هدیه)", Role: RoleMarketplace, File: "call03_b_balance.sql",
				KeepText: "فقط سلرهایی که موجودی‌شان حداکثر «سقف موجودی» است می‌مانند (چک‌پرداخت‌ها هم می‌مانند)"},
			{Name: "سگمنت HS یا MS", Role: RoleAdService, File: "call03_c_segment.sql",
				KeepText: "فقط سلرهای HS و MS می‌مانند"},
		},
		Recheck: &Step{Name: "کمپین هنوز متوقف است و کالای قابل‌فروش دارد؟", Role: RoleShared, File: "call03_recheck.sql"},
		Summary: walletStopSummary,
	}
}

// walletStopSummary serves both the real scenario and its demo (demo columns: title, balance).
func walletStopSummary(v Values) []Line {
	var out []Line
	titles := strings.TrimSpace(v[v.pick("campaign_titles", "title")])
	if titles != "" {
		lbl := "کمپین متوقف"
		if n, ok := v.Num("stopped_campaigns"); ok && n > 1 {
			lbl = FaInt(n) + " کمپین متوقف"
		}
		out = append(out, Line{Label: lbl, Value: strings.ReplaceAll(titles, " | ", "، ")})
	}
	if h, ok := v.Num("hours_stopped"); ok {
		val := FaInt(h) + " ساعت"
		if h >= 24 {
			val += " (حدود " + FaInt(float64(int64(h)/24)) + " روز)"
		}
		out = append(out, Line{Label: "مدت توقف به‌خاطر کیف پول", Value: val, Strong: true})
	}
	if u, ok := v.Num(v.pick("usable_search", "balance")); ok {
		val := Toman(u)
		cash, cOK := v.Num("cash")
		gift, gOK := v.Num("gift_open_general")
		if cOK && gOK {
			val += " (نقد " + Toman(cash) + "، کارت هدیه " + Toman(gift) + ")"
		}
		out = append(out, Line{Label: "موجودی قابل‌مصرف در سرچ‌ادز", Value: val, Strong: true})
	}
	if v["cheque_payer"] == "1" {
		out = append(out, Line{Label: "روش پرداخت", Value: "در ۳۰ روز اخیر با چک هم خرج کرده (موجودی چک دیده نمی‌شود)"})
	}
	if s, ok := v.Num("sellable_products"); ok {
		val := FaInt(s) + " کالای فعال و موجود"
		if p, ok := v.Num("campaign_products"); ok && p > 0 {
			val += " از " + FaInt(p) + " کالای کمپین"
		}
		out = append(out, Line{Label: "کالای قابل‌فروش در کمپین", Value: val})
	}
	if s, ok := v.Num("sellable_now"); ok {
		out = append(out, Line{Label: "کالای قابل‌فروش در بازبینی", Value: FaInt(s)})
	}
	return out
}
