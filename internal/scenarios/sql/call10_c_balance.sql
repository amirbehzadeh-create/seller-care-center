-- =====================================================================================================
-- CALL-10  مرحلهٔ ۳ از ۳: موجودی قابل‌مصرف در سرچ‌ادز (قاعدهٔ 00a)
-- منبع: Marketplace MySQL (digikala_marketplace)        واحد: ریال
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است. ستون‌های seller_wallets و marketplace_gift_cards
--   فقط از کاتالوگ تاریخی‌اند (نوعشان تأیید نشده).
-- -----------------------------------------------------------------------------------------------------
-- ورودی :seller_ids = سلرهای باقی‌مانده از مرحلهٔ ۲.
--   cash              = جمع seller_wallets.credit (حذف‌نشده)
--   gift_open_general = جمع (amount − spent_amount) کارت‌های هدیهٔ general حذف‌نشده و منقضی‌نشده
--   usable_search     = cash + gift_open_general
--   cheque_payer      = در ۳۰ روز اخیر با چک خرج کرده (موجودی چک خواندنی نیست)
-- می‌ماند: usable_search >= :min_balance (پیش‌فرض ۲٬۰۰۰٬۰۰۰ ریال = ۲۰۰ هزار تومان، خود مرز شامل) و
--   cheque_payer = 0 (چک‌پرداخت‌ها کنار می‌روند؛ هر دو را امیر ۱۳ آذر ۱۴۰۵ تأیید کرد).
-- تفاوت با فایل اصلی: آنجا «> 2000000 یا cheque_payer = 1» بود.
-- تفاوت با 00a: پایه marketplace_sellers است نه seller_wallets، پس سلری که ردیف کیف پول ندارد ولی
--   کارت هدیه دارد دیگر حذف نمی‌شود.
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
HAVING usable_search >= :min_balance AND cheque_payer = 0
