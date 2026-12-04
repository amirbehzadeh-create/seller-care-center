-- =====================================================================================================
-- CALL-10  کوئری بازبینی (دکمهٔ «بازبینی وضعیت»)
-- منبع: Marketplace MySQL (digikala_marketplace)        واحد: ریال
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- سؤال: «سلر از روزی که در لیست آمد هنوز خرج سرچ‌ادز نکرده و هنوز دست‌کم :min_balance موجودی دارد؟»
--   spend_since_detected = خرج سرچ‌ادز از ابتدای :detected_day (روز آخرین لیستی که سلر را آورد) تا الان
--   ردیف برنگردد ← سلر دوباره خرج کرده یا موجودی‌اش تمام شده ← دلیل خودکار بسته می‌شود.
-- مرز روز به وقت ذخیرهٔ سرور است (تأییدنشده). علت توقف (مرحلهٔ ۲) دوباره بررسی نمی‌شود.
-- =====================================================================================================
SELECT s.id                                                AS seller_id,
       COALESCE(t.spend_since, 0)                          AS spend_since_detected,
       COALESCE(w.cash, 0) + COALESCE(g.gift_general, 0)   AS usable_search
FROM marketplace_sellers s
LEFT JOIN (SELECT marketplace_seller_id AS seller_id, SUM(amount) AS spend_since
           FROM seller_wallet_transactions
           WHERE marketplace_seller_id = :seller_id
             AND service = 'cpc_campaign' AND type = 'spend' AND amount > 0
             AND created_at >= DATE(:detected_day)
           GROUP BY marketplace_seller_id) t ON t.seller_id = s.id
LEFT JOIN (SELECT seller_id, SUM(credit) AS cash
           FROM seller_wallets
           WHERE seller_id = :seller_id AND is_deleted = 0
           GROUP BY seller_id) w ON w.seller_id = s.id
LEFT JOIN (SELECT seller_id, SUM(amount - spent_amount) AS gift_general
           FROM marketplace_gift_cards
           WHERE seller_id = :seller_id AND is_deleted = 0 AND type = 'general'
             AND expiration_date > NOW() AND amount > spent_amount
           GROUP BY seller_id) g ON g.seller_id = s.id
WHERE s.id = :seller_id
HAVING spend_since_detected = 0 AND usable_search >= :min_balance
