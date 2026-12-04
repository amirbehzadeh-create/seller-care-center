-- =====================================================================================================
-- CALL-03  کوئری بازبینی (دکمهٔ «بازبینی وضعیت»، و بند «کنترل کالا پیش از تماس»)
-- منبع: Digikala shared MySQL        وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- سؤال: «سلر هنوز کمپینی دارد که به‌خاطر کیف پول متوقف مانده و کالای قابل‌فروش دارد؟»
--   ردیف برنگردد ← کمپین دوباره شروع شده، بسته شده (۷ روز توقف) یا کالایش ناموجود شده ← دلیل بسته می‌شود.
-- فرض اولیه — نیازمند بررسی و تأیید با داده: شارژ کیف پول کمپین را خودکار از توقف درمی‌آورد؛ پس موجودی
--   جداگانه دوباره سنجیده نمی‌شود.
-- =====================================================================================================
SELECT c.seller_id                                                       AS seller_id,
       COUNT(DISTINCT c.id)                                              AS still_stopped_campaigns,
       COUNT(DISTINCT CASE WHEN pv.active = 1 AND pv.selling_stock > 0
                           THEN acp.product_id END)                      AS sellable_now
FROM ad_campaigns c
JOIN ad_campaign_products acp ON acp.campaign_id = c.id AND acp.active = 1 AND acp.is_deleted = 0
LEFT JOIN product_variants pv
       ON pv.product_id = acp.product_id AND pv.marketplace_seller_id = acp.seller_id
      AND pv.is_deleted = 0
WHERE c.seller_id = :seller_id
  AND c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
  AND c.is_deleted = 0 AND (c.end_date IS NULL OR c.end_date > NOW())
GROUP BY c.seller_id
HAVING sellable_now >= 1
