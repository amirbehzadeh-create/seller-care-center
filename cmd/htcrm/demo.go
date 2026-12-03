package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strconv"

	"htcrm/internal/engine"
	"htcrm/internal/store"
)

// demoSetup registers the local demo source (database ht_demo_source, env HT_SRC_DEMO)
// and three sample scenarios that mimic the Human Touch call rules on fake data, and points the
// seller-profile (contacts) lookup at it when none is configured.
// It never touches real data and is idempotent (existing codes are left untouched).
func demoSetup(ctx context.Context, st *store.Store, log *slog.Logger) error {
	srcs, err := st.Sources(ctx)
	if err != nil {
		return err
	}
	var srcID int64
	for _, s := range srcs {
		if s.Name == "demo" {
			srcID = s.ID
		}
	}
	if srcID == 0 {
		srcID, err = st.SaveSource(ctx, store.DataSource{Name: "demo", Kind: "mysql", DSNEnv: "HT_SRC_DEMO", TimeoutSec: 30,
			MaxRows: 5000, MinIntervalSec: 15, RecheckPerMinute: 30, Active: true, Note: "دیتای نمونه برای تست لوکال"})
		if err != nil {
			return err
		}
		log.Info("demo source created", "id", srcID)
	}
	// Seller profiles: the demo source also has fake marketplace_sellers/_contacts tables
	// (03_demo_contacts.sql), so the suggested contact query runs unchanged.
	if set, err := st.Settings(ctx); err != nil {
		return err
	} else if set[engine.SettingContactSource] == "" {
		if err := st.SetSetting(ctx, engine.SettingContactSource, strconv.FormatInt(srcID, 10)); err != nil {
			return err
		}
		if err := st.SetSetting(ctx, engine.SettingContactSQL, engine.DefaultContactSQL); err != nil {
			return err
		}
		log.Info("demo contact source configured", "source", srcID)
	}
	existing := map[string]bool{}
	scs, err := st.Scenarios(ctx)
	if err != nil {
		return err
	}
	for _, s := range scs {
		existing[s.Code] = true
	}
	for _, sc := range demoScenarios(srcID) {
		if existing[sc.Code] {
			continue
		}
		snap, _ := json.Marshal(sc)
		if _, err := st.SaveScenario(ctx, sc, 0, string(snap)); err != nil {
			return err
		}
		log.Info("demo scenario created", "code", sc.Code)
	}
	return nil
}

func demoScenarios(srcID int64) []store.Scenario {
	src := sql.NullInt64{Int64: srcID, Valid: true}
	return []store.Scenario{
		{
			Code: "DEMO-08", Name: "افت خرج ماهانه (نمونه)", Priority: 10, Active: true, SourceID: src,
			Description:  "خرج ۳۰ روز اخیر نسبت به ۳۰ روز قبل از آن حداقل min_drop افت کرده و خرج دورهٔ قبل حداقل min_prev ریال بوده.",
			ScheduleKind: "monthly_jalali", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: false, SignalTTLDays: 30,
			ParamsJSON: `{"min_prev": 100000000, "min_drop": 0.4}`,
			CallScript: "از آخرین دوره‌ای که هزینه تبلیغاتتان بیشتر بود تا این دوره، در برنامه فروش و تبلیغات چه تغییراتی اتفاق افتاد؟",
			CandidateSQL: `SELECT s.seller_id, s.seller_name, s.phone, s.segment,
       SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_prev,
       SUM(CASE WHEN sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_cur
FROM demo_spend sp
JOIN demo_sellers s ON s.seller_id = sp.seller_id
WHERE sp.day >= DATE_SUB(:list_day, INTERVAL 60 DAY) AND sp.day < :list_day
GROUP BY s.seller_id, s.seller_name, s.phone, s.segment
HAVING spend_prev >= :min_prev AND spend_cur <= (1 - :min_drop) * spend_prev`,
			RecheckSQL: `SELECT sp.seller_id,
       SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_prev,
       SUM(CASE WHEN sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_cur
FROM demo_spend sp
WHERE sp.seller_id = :seller_id AND sp.day >= DATE_SUB(:list_day, INTERVAL 60 DAY) AND sp.day < :list_day
GROUP BY sp.seller_id
HAVING spend_prev >= :min_prev AND spend_cur <= (1 - :min_drop) * spend_prev`,
		},
		{
			Code: "DEMO-10", Name: "هفت روز بدون خرج با موجودی (نمونه)", Priority: 20, Active: true, SourceID: src,
			Description:  "سلر HS/MS که هفت روز کامل خرج نداشته، موجودی‌اش بیشتر از min_balance است و توقفش به‌خاطر کیف پول نیست.",
			ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true,
			ParamsJSON: `{"min_balance": 2000000}`,
			CallScript: "بعد از آخرین کمپینی که اجرا شد، برای تبلیغ این کالاها چه کار کردید؟",
			CandidateSQL: `SELECT s.seller_id, s.seller_name, s.phone, s.segment, MAX(sp.day) AS last_spend_day, w.balance
FROM demo_spend sp
JOIN demo_sellers s ON s.seller_id = sp.seller_id
JOIN demo_wallet w  ON w.seller_id = s.seller_id
WHERE sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) AND sp.day < :list_day AND sp.amount > 0
  AND s.segment IN ('HS', 'MS')
  AND NOT EXISTS (SELECT 1 FROM demo_campaigns c WHERE c.seller_id = s.seller_id AND c.reason = 'paused_wallet_exhausted')
GROUP BY s.seller_id, s.seller_name, s.phone, s.segment, w.balance
HAVING last_spend_day <= DATE_SUB(:list_day, INTERVAL 8 DAY) AND w.balance > :min_balance`,
			RecheckSQL: `SELECT w.seller_id, w.balance,
       (SELECT MAX(day) FROM demo_spend WHERE seller_id = :seller_id AND amount > 0) AS last_spend_day
FROM demo_wallet w
WHERE w.seller_id = :seller_id AND w.balance > :min_balance
  AND COALESCE((SELECT MAX(day) FROM demo_spend WHERE seller_id = :seller_id AND amount > 0), '1970-01-01') <= DATE_SUB(:list_day, INTERVAL 8 DAY)`,
		},
		{
			Code: "DEMO-03", Name: "توقف کمپین به‌خاطر کیف پول (نمونه)", Priority: 30, Active: true, SourceID: src,
			Description:  "کمپین سلر HS/MS حداقل min_hours ساعت به‌خاطر کمبود موجودی متوقف مانده و موجودی حداکثر max_balance است.",
			ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true, SignalTTLDays: 7,
			ParamsJSON: `{"min_hours": 72, "max_balance": 1000000}`,
			CallScript: "از آخرین باری که این کمپین اجرا می‌شد تا امروز چه اتفاقی افتاد؟",
			CandidateSQL: `SELECT c.seller_id, s.seller_name, s.phone, s.segment, c.id AS campaign_id, c.title,
       c.status_changed_at AS stopped_at, TIMESTAMPDIFF(HOUR, c.status_changed_at, NOW()) AS hours_stopped, w.balance
FROM demo_campaigns c
JOIN demo_sellers s ON s.seller_id = c.seller_id
JOIN demo_wallet w  ON w.seller_id = c.seller_id
WHERE c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
  AND c.status_changed_at <= DATE_SUB(NOW(), INTERVAL :min_hours HOUR)
  AND w.balance <= :max_balance
  AND s.segment IN ('HS', 'MS')`,
			RecheckSQL: `SELECT c.seller_id, c.id AS campaign_id, c.status, w.balance
FROM demo_campaigns c
JOIN demo_wallet w ON w.seller_id = c.seller_id
WHERE c.seller_id = :seller_id AND c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
  AND w.balance <= :max_balance`,
		},
	}
}
