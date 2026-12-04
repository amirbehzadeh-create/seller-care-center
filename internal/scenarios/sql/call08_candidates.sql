-- =====================================================================================================
-- CALL-08  افت خرج ماهانه — کوئری ساخت لیست (برای پنل Seller Care Center)
-- منبع: AdService ClickHouse (adservice.seller_wallet_transactions)        واحد: ریال        وقت: تهران
-- وضعیت: پیشنهادی؛ نسخهٔ MySQL معادلش ۱۳ آذر ۱۴۰۵ روی دادهٔ واقعی تست شد (۹۴ سلر)، خود این متن ClickHouse نه.
-- زمان‌بندی در پنل: «ماهانه»، روز ۱۵ ماه شمسی. کوئری بازبینی: call08_recheck.sql
-- -----------------------------------------------------------------------------------------------------
-- قاعده:
--   C = خرج سرچ‌ادز در ۳۰ روز کامل تا دیروز:          [list_day − 30, list_day)
--   P = خرج سرچ‌ادز در ۳۰ روزِ پیش از آن:              [list_day − 60, list_day − 30)
--   P ≥ :min_prev  و  C ≤ (1 − :min_drop) × P        (پیش‌فرض: ۱۰۰ میلیون ریال و افت ۴۰٪)
--   خرج سرچ‌ادز = service = 'cpc_campaign'، type = 'spend'، همهٔ روش‌های پرداخت (از جمله کارت هدیه).
-- سگمنت: همان قاعدهٔ 00b (خرج «پول واقعی» ۳۰ روز تا دیروز در همهٔ سرویس‌های تبلیغاتی، یک‌سوم‌های تجمعی)،
--   داخل همین کوئری و با همان :list_day، نه today(). سلری که در این ۳۰ روز هیچ خرج پول واقعی نداشته
--   (مثلاً فقط با کارت هدیه خرج کرده) در رتبه‌بندی 00b نیست و LS حساب می‌شود.
-- تفاوت با نسخهٔ گزارش داده (human_touch_sql.zip):
--   - {list_day:Date} ← toDate(:list_day). پنل روز را به شکل متن 'YYYY-MM-DD' (روز تهران) می‌گذارد.
--   - مرز روزها صریحاً به وقت تهران: toDateTime(toDate(...), 'Asia/Tehran').
--   - آستانه‌ها پارامترند و از پنل عوض می‌شوند (فیلدهای «آستانه‌ها» در صفحهٔ سناریو؛ همان در بازبینی هم استفاده می‌شود).
--   - ستون phone و نام سلر ندارد: «اطلاعات سلر» در پنل همهٔ شماره‌ها را از MySQL مارکت‌پلیس می‌آورد.
--   - «عدم تکرار ۷ روزه» در کوئری نیست؛ دورهٔ عدم تماس وابسته به نتیجه را خود پنل اعمال می‌کند.
-- موارد باز (نیازمند بررسی داده / تصمیم محصول):
--   - فقط type = 'spend'؛ reverse_spend کم نمی‌شود.
--   - روی status فیلتر نمی‌شود (در این رپلیکا از 2026-08-29 به‌روز نمی‌شود).
--   - CALL-08 کارت هدیه را خرج حساب می‌کند ولی 00b نه.
--   - منطقهٔ زمانی ذخیرهٔ created_at تأیید نشده است.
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
      AND (   (type = 'spend_credit' AND credit_id IS NOT NULL)                                       -- اعتبار
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id > 329)                          -- چک
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id IS NULL AND credit_id IS NULL))  -- نقد
    GROUP BY seller_id
    HAVING spend30_real > 0
),
seg AS (
    SELECT seller_id, spend30_real,
           multiIf(cum_share <= 1/3, 'HS', cum_share <= 2/3, 'MS', 'LS') AS segment
    FROM (
        SELECT seller_id, spend30_real,
               sum(spend30_real) OVER (ORDER BY spend30_real DESC, seller_id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
                 / sum(spend30_real) OVER () AS cum_share
        FROM seg_spend
    )
),
drop08 AS (
    SELECT marketplace_seller_id AS seller_id,
           sumIf(amount, created_at <  toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')) AS spend_prev_P,
           sumIf(amount, created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')) AS spend_cur_C
    FROM adservice.seller_wallet_transactions FINAL
    WHERE created_at >= toDateTime(toDate(:list_day) - 60, 'Asia/Tehran')
      AND created_at <  toDateTime(toDate(:list_day), 'Asia/Tehran')
      AND service = 'cpc_campaign' AND type = 'spend'
      AND marketplace_seller_id NOT IN (1, 744411)
    GROUP BY seller_id
    HAVING spend_prev_P >= :min_prev
       AND toFloat64(spend_cur_C) <= (1 - :min_drop) * toFloat64(spend_prev_P)   -- toFloat64: Decimal × Float در ClickHouse تعریف نشده
)
SELECT d.seller_id                                                AS seller_id,
       if(ifNull(s.segment, '') = '', 'LS', s.segment)            AS segment,
       d.spend_prev_P                                             AS spend_prev_P,
       d.spend_cur_C                                              AS spend_cur_C,
       d.spend_prev_P - d.spend_cur_C                             AS spend_lost,
       round((d.spend_prev_P - d.spend_cur_C) / d.spend_prev_P, 3) AS drop_share,
       s.spend30_real                                             AS spend30_real_all_ads,
       toDate(:list_day) - 60 AS prev_from, toDate(:list_day) - 31 AS prev_to,
       toDate(:list_day) - 30 AS cur_from,  toDate(:list_day) - 1  AS cur_to
FROM drop08 AS d
LEFT JOIN seg AS s ON s.seller_id = d.seller_id
ORDER BY spend_lost DESC
