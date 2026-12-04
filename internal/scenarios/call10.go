package scenarios

import "strings"

// Call10 is "seven days without search-ads spend while having balance" (Human Touch CALL-10).
// Three queries on three servers: quiet sellers (ClickHouse), stop reason (shared MySQL),
// usable balance (marketplace MySQL).
func Call10() *Definition {
	return &Definition{
		Code: "CALL-10",
		Name: "هفت روز بدون خرج سرچ‌ادز با وجود موجودی",
		Description: "سلر HS/MS که در ۳۰ روز اخیر خرج سرچ‌ادز داشته، ولی حداقل «روزهای بدون خرج» روز کامل است خرج نکرده؛ " +
			"علت توقف کمپین‌هایش تمام‌شدن کیف پول نیست و موجودی قابل‌مصرفش بیشتر از «حداقل موجودی» است. روزانه.",
		Priority: 20, ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true, SignalTTLDays: 14,
		CallScript: "بعد از آخرین کمپینی که اجرا شد، برای تبلیغ این کالاها چه کار کردید؟",
		Params: []Param{
			{Key: "quiet_days", Label: "روزهای کامل بدون خرج", Unit: "روز", Default: 7},
			{Key: "min_balance", Label: "حداقل موجودی قابل‌مصرف", Unit: "ریال", Default: 2000000},
		},
		Steps: []Step{
			{Name: "سلرهای HS/MS که چند روز کامل خرج سرچ‌ادز نداشته‌اند", Role: RoleAdService, File: "call10_a_quiet.sql"},
			{Name: "علت توقف: کیف پول تمام شده؟", Role: RoleShared, File: "call10_b_stop_reason.sql",
				Missing: MissingKeep, Keep: notStoppedByWallet,
				KeepText: "سلری که کمپینش به‌خاطر تمام‌شدن کیف پول متوقف شده کنار می‌رود؛ سلر بدون تغییر وضعیت می‌ماند"},
			{Name: "موجودی قابل‌مصرف سرچ‌ادز (نقد + کارت هدیه)", Role: RoleMarketplace, File: "call10_c_balance.sql",
				KeepText: "فقط سلرهایی که این کوئری برمی‌گرداند (موجودی بیشتر از حداقل، بدون پرداخت با چک) می‌مانند"},
		},
		Recheck: &Step{Name: "هنوز خرج نکرده و موجودی دارد؟", Role: RoleMarketplace, File: "call10_recheck.sql"},
		Summary: quietSummary,
	}
}

func notStoppedByWallet(v Values) bool { return strings.TrimSpace(v["stopped_by_wallet"]) != "1" }

var stopReasonFa = map[string]string{
	"paused_wallet_exhausted": "تمام‌شدن کیف پول",
}

func quietSummary(v Values) []Line {
	var out []Line
	if d := JDay(v["last_spend_day"]); d != "" {
		val := d
		if q, ok := v.Num("quiet_full_days"); ok {
			val += " — از آن روز " + FaInt(q) + " روز کامل بدون خرج"
		}
		out = append(out, Line{Label: "آخرین روز خرج سرچ‌ادز", Value: val, Strong: true})
	}
	if s, ok := v.Num("spend_30d"); ok {
		val := Toman(s)
		if n, ok := v.Num("spend_days_30d"); ok && n > 0 {
			val += " در " + FaInt(n) + " روز (میانگین روزی " + Toman(s/n) + ")"
		}
		out = append(out, Line{Label: "خرج سرچ‌ادز در ۳۰ روز تا روز لیست", Value: val})
	}
	if s, ok := v.Num("spend_since_detected"); ok {
		out = append(out, Line{Label: "خرج از روز ورود به لیست تا الان", Value: Toman(s)})
	}
	if u, ok := v.Num("usable_search"); ok {
		val := Toman(u)
		cash, cOK := v.Num("cash")
		gift, gOK := v.Num("gift_open_general")
		if cOK && gOK {
			val += " (نقد " + Toman(cash) + "، کارت هدیه " + Toman(gift) + ")"
		}
		out = append(out, Line{Label: "موجودی قابل‌مصرف در سرچ‌ادز", Value: val, Strong: true})
	}
	if r := strings.TrimSpace(v["stop_reasons"]); r != "" {
		parts := strings.Split(r, ",")
		for i, p := range parts {
			if fa, ok := stopReasonFa[strings.TrimSpace(p)]; ok {
				parts[i] = fa
			}
		}
		out = append(out, Line{Label: "آخرین علت تغییر وضعیت کمپین‌ها (۴۵ روز)", Value: strings.Join(parts, "، ")})
	} else if _, has := v["stop_reasons"]; has {
		out = append(out, Line{Label: "آخرین علت تغییر وضعیت کمپین‌ها (۴۵ روز)", Value: "تغییر وضعیتی ثبت نشده"})
	}
	return out
}
