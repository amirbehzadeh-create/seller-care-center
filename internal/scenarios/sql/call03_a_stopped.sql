-- =====================================================================================================
-- CALL-03  توقف کمپین با کیف پول خالی — مرحلهٔ ۱ از ۳: کمپین‌های متوقف (کاندیدها)
-- منبع: Digikala shared MySQL (ad_campaigns، ad_campaign_status_log، ad_campaign_products، product_variants)
-- واحد: ساعت        وقت: NOW() سرور (منطقهٔ زمانی created_at تأیید نشده است)
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- قاعده (راهنمای تیم، موقعیت ۳):
--   ۱. کمپین الان paused با reason = paused_wallet_exhausted است، حذف نشده و end_date خالی یا آینده است.
--   ۲و۳. آخرین ردیف تاریخچهٔ وضعیت همین توقف است و حداقل :min_hours ساعت پیش ثبت شده (پیش‌فرض ۷۲).
--   ۵. دست‌کم یک کالای فعال کمپین برای همان سلر فعال و قابل‌فروش است (selling_stock > 0).
--   سیستم کمپینی را که ۷ روز متوقف بماند خودش می‌بندد؛ پس عملاً پنجره ۷۲ ساعت تا ۷ روز است.
-- تفاوت با نسخهٔ گزارش داده (CALL-03_wallet_stop_72h_not_resumed.sql، مرحلهٔ A):
--   - یک ردیف برای هر سلر (نه هر کمپین): تعداد کمپین‌ها، شناسه و عنوانشان، اولین زمان توقف، بیشترین
--     ساعت توقف و جمع کالاهای قابل‌فروش. ۷۲ ساعت پارامتر :min_hours است.
--   - موجودی کیف پول (مرحلهٔ ۲) و سگمنت (مرحلهٔ ۳) مراحل جدای پنل‌اند.
-- =====================================================================================================
WITH stopped AS (
    SELECT c.id AS campaign_id, c.seller_id, c.title
    FROM ad_campaigns c
    WHERE c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
      AND c.is_deleted = 0 AND (c.end_date IS NULL OR c.end_date > NOW())
      AND c.seller_id NOT IN (1, 744411)
),
last_log AS (
    SELECT l.campaign_id, l.status, l.reason, l.created_at,
           ROW_NUMBER() OVER (PARTITION BY l.campaign_id ORDER BY l.id DESC) AS rn
    FROM ad_campaign_status_log l
    JOIN stopped s ON s.campaign_id = l.campaign_id
),
stock AS (
    SELECT acp.campaign_id,
           COUNT(DISTINCT acp.product_id)                                   AS products,
           COUNT(DISTINCT CASE WHEN pv.active = 1 AND pv.selling_stock > 0
                               THEN acp.product_id END)                    AS sellable_products
    FROM ad_campaign_products acp
    JOIN stopped s ON s.campaign_id = acp.campaign_id
    LEFT JOIN product_variants pv
           ON pv.product_id = acp.product_id AND pv.marketplace_seller_id = acp.seller_id
          AND pv.is_deleted = 0
    WHERE acp.active = 1 AND acp.is_deleted = 0
    GROUP BY acp.campaign_id
)
SELECT s.seller_id                                                           AS seller_id,
       COUNT(*)                                                              AS stopped_campaigns,
       GROUP_CONCAT(s.campaign_id ORDER BY ll.created_at SEPARATOR ',')      AS campaign_ids,
       GROUP_CONCAT(s.title ORDER BY ll.created_at SEPARATOR ' | ')          AS campaign_titles,
       MIN(ll.created_at)                                                    AS first_stopped_at,
       MAX(TIMESTAMPDIFF(HOUR, ll.created_at, NOW()))                        AS hours_stopped,
       SUM(st.products)                                                      AS campaign_products,
       SUM(st.sellable_products)                                             AS sellable_products
FROM stopped s
JOIN last_log ll ON ll.campaign_id = s.campaign_id AND ll.rn = 1
JOIN stock st    ON st.campaign_id = s.campaign_id
WHERE ll.status = 'paused' AND ll.reason = 'paused_wallet_exhausted'
  AND ll.created_at <= NOW() - INTERVAL :min_hours HOUR
  AND st.sellable_products >= 1
GROUP BY s.seller_id
ORDER BY hours_stopped DESC
