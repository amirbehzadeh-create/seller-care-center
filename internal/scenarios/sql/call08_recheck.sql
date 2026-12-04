-- =====================================================================================================
-- CALL-08  افت خرج ماهانه — کوئری بازبینی (دکمهٔ «بازبینی وضعیت»)
-- منبع: AdService ClickHouse (adservice.seller_wallet_transactions)        واحد: ریال        وقت: تهران
-- وضعیت: پیشنهادی؛ نسخهٔ MySQL معادلش ۱۳ آذر ۱۴۰۵ روی دادهٔ واقعی تست شد (۹۴ سلر)، خود این متن ClickHouse نه.
-- -----------------------------------------------------------------------------------------------------
-- سؤال بازبینی: «آیا خرج ۳۰ روز اخیرِ سلر، از لحظهٔ بازبینی، هنوز حداقل ۴۰٪ کمتر از خرج مبنایی است
--               که با آن وارد لیست شد؟»
--   P (مبنا، ثابت)  = خرج ۳۰ روزِ پیش از بازهٔ اخیرِ روز شناسایی: [detected_day − 60, detected_day − 30)
--                     همان P کوئری اصلی در روز ۱۵ که سلر را وارد لیست کرد. با گذشت روزها جابه‌جا نمی‌شود،
--                     پس دورهٔ کم‌خرج وارد مبنا نمی‌شود و دلیل بدون بازگشت خرج «برطرف‌شده» حساب نمی‌شود.
--   C (اکنون)       = خرج ۳۰ روز کامل تا دیروزِ روز بازبینی:   [list_day − 30, list_day)
--   شرط هنوز برقرار: P ≥ :min_prev  و  C ≤ (1 − :min_drop) × P   (پیش‌فرض ۱۰۰ میلیون ریال و ۴۰٪)
--   اگر ردیفی برنگردد ← شرط دیگر برقرار نیست و دلیل خودکار بسته می‌شود.
--   روز بازبینی = روز شناسایی ← دقیقاً همان نتیجهٔ کوئری اصلی.
-- پارامترها (همه را پنل خودش پر می‌کند):
--   :seller_id      سلر پرونده
--   :detected_day   روزی که CALL-08 آخرین بار این سلر را در لیست آورد (روز ۱۵ ماه)، 'YYYY-MM-DD' تهران
--   :list_day       روز بازبینی، 'YYYY-MM-DD' تهران
--   :min_prev, :min_drop  همان پارامترهای سناریو در call08_candidates.sql
-- باید با کوئری اصلی یکی بماند (موارد باز، نیازمند بررسی داده / تصمیم):
--   - فقط type = 'spend'؛ reverse_spend کم نمی‌شود.
--   - روی status فیلتر نمی‌شود (در این رپلیکا از 2026-08-29 به‌روز نمی‌شود).
--   - همهٔ روش‌های پرداخت، از جمله کارت هدیه، حساب می‌شوند.
-- =====================================================================================================
SELECT marketplace_seller_id                                                                   AS seller_id,
       sumIf(amount, created_at >= toDateTime(toDate(:detected_day) - 60, 'Asia/Tehran')
                 AND created_at <  toDateTime(toDate(:detected_day) - 30, 'Asia/Tehran'))      AS spend_base_P,
       sumIf(amount, created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')
                 AND created_at <  toDateTime(toDate(:list_day), 'Asia/Tehran'))               AS spend_now_C,
       round((spend_base_P - spend_now_C) / spend_base_P, 3)                                   AS drop_share,
       toDate(:detected_day) - 60 AS base_from, toDate(:detected_day) - 31 AS base_to,
       toDate(:list_day) - 30     AS now_from,  toDate(:list_day) - 1      AS now_to
FROM adservice.seller_wallet_transactions FINAL
WHERE marketplace_seller_id = :seller_id
  AND service = 'cpc_campaign' AND type = 'spend'
  AND (   (created_at >= toDateTime(toDate(:detected_day) - 60, 'Asia/Tehran')
           AND created_at < toDateTime(toDate(:detected_day) - 30, 'Asia/Tehran'))
       OR (created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')
           AND created_at < toDateTime(toDate(:list_day), 'Asia/Tehran')))
GROUP BY seller_id
HAVING spend_base_P >= :min_prev                       -- همان کف کوئری اصلی
   AND toFloat64(spend_now_C) <= (1 - :min_drop) * toFloat64(spend_base_P)    -- هنوز همان افت (toFloat64 برای ستون Decimal)
