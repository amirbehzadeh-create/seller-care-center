-- =====================================================================================================
-- CALL-03  مرحلهٔ ۲ از ۳: موجودی قابل‌مصرف سرچ‌ادز (قاعدهٔ 00a)
-- منبع: Marketplace MySQL (digikala_marketplace)        واحد: ریال
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است. ستون‌های seller_wallets و marketplace_gift_cards
--   فقط از کاتالوگ تاریخی‌اند (نوعشان تأیید نشده).
-- -----------------------------------------------------------------------------------------------------
-- ورودی :seller_ids = سلرهای مرحلهٔ ۱. همان محاسبهٔ موجودی «یک هفته بی‌خرج با وجود موجودی» (CALL-10):
--   usable_search = نقد کیف پول + باقی‌ماندهٔ کارت‌های هدیهٔ general معتبر.
-- می‌ماند: usable_search <= :max_balance (پیش‌فرض ۱٬۰۰۰٬۰۰۰ ریال = ۱۰۰ هزار تومان؛ خود مرز هم شامل).
-- چک‌پرداخت‌ها کنار نمی‌روند (برخلاف CALL-10): خود سیستم کمپین را به‌خاطر تمام‌شدن کیف پول متوقف کرده؛
--   ستون cheque_payer فقط در خلاصهٔ پرونده نشان داده می‌شود.
-- =====================================================================================================
SELECT s.id                                                AS seller_id,
       COALESCE(w.cash, 0)                                 AS cash,
       COALESCE(g.gift_general, 0)                         AS gift_open_general,
       COALESCE(w.cash, 0) + COALESCE(g.gift_general, 0)   AS usable_search,
       CASE WHEN q.seller_id IS NULL THEN 0 ELSE 1 END     AS cheque_payer
FROM marketplace_sellers s
LEFT JOIN (SELECT seller_id, SUM(credit) AS cash
           FROM seller_wallets
           WHERE seller_id IN (:seller_ids) AND is_deleted = 0
           GROUP BY seller_id) w ON w.seller_id = s.id
LEFT JOIN (SELECT seller_id, SUM(amount - spent_amount) AS gift_general
           FROM marketplace_gift_cards
           WHERE seller_id IN (:seller_ids) AND is_deleted = 0 AND type = 'general'
             AND expiration_date > NOW() AND amount > spent_amount
           GROUP BY seller_id) g ON g.seller_id = s.id
LEFT JOIN (SELECT DISTINCT marketplace_seller_id AS seller_id
           FROM seller_wallet_transactions
           WHERE marketplace_seller_id IN (:seller_ids)
             AND type = 'spend' AND status = 'accepted' AND cheque_id IS NOT NULL
             AND created_at >= DATE_SUB(DATE(:list_day), INTERVAL 30 DAY)) q ON q.seller_id = s.id
WHERE s.id IN (:seller_ids)
HAVING usable_search <= :max_balance
