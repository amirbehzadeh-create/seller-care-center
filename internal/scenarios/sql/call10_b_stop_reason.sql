-- =====================================================================================================
-- CALL-10  مرحلهٔ ۲ از ۳: آخرین علت توقف کمپین‌ها (فقط برای اطلاع؛ کسی را کنار نمی‌گذارد)
-- منبع: Digikala shared MySQL (ad_campaigns، ad_campaign_status_log)       وقت: وقت ذخیرهٔ سرور (تأییدنشده)
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- ورودی :seller_ids = سلرهای باقی‌مانده از مرحلهٔ ۱ (پنل در دسته‌های ۲۰۰تایی پر می‌کند).
-- برای هر کمپین حذف‌نشدهٔ سلر، آخرین ردیف تاریخچهٔ وضعیت در ۴۵ روز پیش از روز لیست. اگر یکی از این
-- آخرین وضعیت‌ها paused_wallet_exhausted باشد، stopped_by_wallet = 1 می‌شود و در خلاصهٔ پرونده دیده می‌شود.
-- قاعدهٔ امیر (۱۳ آذر ۱۴۰۵): توقف با کیف پول دیگر سلر را حذف نمی‌کند؛ ملاک موجودی و نبود خرج است.
-- سلری که ردیفی برنمی‌گرداند (در این ۴۵ روز تغییر وضعیتی نداشته) هم می‌ماند.
-- تفاوت با نسخهٔ گزارش داده (مرحلهٔ B): آنجا بازه برای هر سلر [آخرین روز خرج − ۱۴، آخرین روز خرج + ۲) بود
--   و فقط یک سلر می‌گرفت. اینجا بازهٔ ثابت ۴۵ روزه برای همهٔ سلرها با یک کوئری (تقریب؛ نیازمند تأیید).
-- =====================================================================================================
SELECT x.seller_id                                         AS seller_id,
       MAX(x.reason = 'paused_wallet_exhausted')           AS stopped_by_wallet,
       GROUP_CONCAT(DISTINCT x.reason ORDER BY x.reason)   AS stop_reasons
FROM (
    SELECT c.seller_id, l.reason,
           ROW_NUMBER() OVER (PARTITION BY l.campaign_id ORDER BY l.id DESC) AS rn
    FROM ad_campaigns c
    JOIN ad_campaign_status_log l ON l.campaign_id = c.id
    WHERE c.seller_id IN (:seller_ids) AND c.is_deleted = 0
      AND l.created_at >= DATE_SUB(DATE(:list_day), INTERVAL 45 DAY)
      AND l.created_at <  DATE(:list_day)
) x
WHERE x.rn = 1
GROUP BY x.seller_id
