-- =====================================================================================================
-- CALL-10  هفت روز بدون خرج سرچ‌ادز با وجود اعتبار — مرحلهٔ ۱ از ۳: سلرهای ساکت (کاندیدها)
-- منبع: AdService ClickHouse (adservice.seller_wallet_transactions)        واحد: ریال        وقت: تهران
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- قاعده:
--   در ۳۰ روز کامل تا دیروز [list_day − 30, list_day) خرج سرچ‌ادز داشته (service = 'cpc_campaign'،
--   type = 'spend'، amount > 0) و آخرین روز خرجش حداقل :quiet_days روز کامل پیش است:
--   last_spend_day ≤ list_day − (:quiet_days + 1)   (پیش‌فرض ۷ ← last_spend_day ≤ list_day − 8)
--   سگمنت HS یا MS طبق قاعدهٔ 00b با همان :list_day (مثل CALL-08). سلری که در ۳۰ روز خرج پول واقعی
--   نداشته (فقط کارت هدیه) در 00b رتبه ندارد و کنار می‌رود.
-- تفاوت با نسخهٔ گزارش داده (human_touch_sql.zip، مرحلهٔ A):
--   - {list_day:Date} ← toDate(:list_day)؛ روزها و مرزها صریحاً به وقت تهران.
--   - سگمنت داخل همین کوئری (00b) و فیلتر HS/MS همین‌جا؛ تعداد روزهای دارای خرج و میانگین خرج روزانه اضافه شد.
--   - «۷ روز اخیر در لیست نبوده» در کوئری نیست: دورهٔ عدم تماس وابسته به نتیجه را خود پنل اعمال می‌کند
--     (پرونده‌ٔ باز دلیل را جذب می‌کند؛ تماس موفق ۱۴ روز، ناموفقِ بسته‌شده ۷ روز).
-- =====================================================================================================
WITH
seg_spend AS (
    SELECT marketplace_seller_id AS seller_id, sum(amount) AS spend30_real
    FROM adservice.seller_wallet_transactions FINAL
    WHERE created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')
      AND created_at <  toDateTime(toDate(:list_day), 'Asia/Tehran')
      AND type IN ('spend', 'spend_credit')
      AND service IN ('cpc_campaign', 'lightening_deal', 'video_ads', 'ecrm_retargeting_campaign', 'offsite_retargeting_campaign')
      AND marketplace_seller_id NOT IN (1, 744411)
      AND (   (type = 'spend_credit' AND credit_id IS NOT NULL)
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id > 329)
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id IS NULL AND credit_id IS NULL))
    GROUP BY seller_id
    HAVING spend30_real > 0
),
seg AS (
    SELECT seller_id,
           multiIf(cum_share <= 1/3, 'HS', cum_share <= 2/3, 'MS', 'LS') AS segment
    FROM (
        SELECT seller_id,
               sum(spend30_real) OVER (ORDER BY spend30_real DESC, seller_id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
                 / sum(spend30_real) OVER () AS cum_share
        FROM seg_spend
    )
),
daily AS (
    SELECT marketplace_seller_id AS seller_id, toDate(created_at, 'Asia/Tehran') AS d, sum(amount) AS spend
    FROM adservice.seller_wallet_transactions FINAL
    WHERE created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')
      AND created_at <  toDateTime(toDate(:list_day), 'Asia/Tehran')
      AND service = 'cpc_campaign' AND type = 'spend' AND amount > 0
      AND marketplace_seller_id NOT IN (1, 744411)
    GROUP BY seller_id, d
),
quiet AS (
    SELECT seller_id, max(d) AS last_spend_day, sum(spend) AS spend_30d, count() AS spend_days_30d
    FROM daily
    GROUP BY seller_id
    HAVING last_spend_day <= toDate(:list_day) - (:quiet_days + 1)
)
SELECT q.seller_id                                   AS seller_id,
       s.segment                                     AS segment,
       q.last_spend_day                              AS last_spend_day,
       toDate(:list_day) - q.last_spend_day - 1      AS quiet_full_days,
       q.spend_30d                                   AS spend_30d,
       q.spend_days_30d                              AS spend_days_30d,
       round(q.spend_30d / q.spend_days_30d)         AS avg_daily_spend
FROM quiet AS q
INNER JOIN seg AS s ON s.seller_id = q.seller_id
WHERE s.segment IN ('HS', 'MS')
ORDER BY q.spend_30d DESC
