-- DEMO-10 مرحلهٔ ۱ (دادهٔ نمونه): سلرهای HS/MS که :quiet_days روز کامل خرج نداشته‌اند.
SELECT s.seller_id, s.seller_name, s.segment,
       MAX(sp.day) AS last_spend_day,
       DATEDIFF(:list_day, MAX(sp.day)) - 1 AS quiet_full_days,
       SUM(sp.amount) AS spend_30d,
       COUNT(DISTINCT sp.day) AS spend_days_30d
FROM demo_spend sp
JOIN demo_sellers s ON s.seller_id = sp.seller_id
WHERE sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) AND sp.day < :list_day AND sp.amount > 0
  AND s.segment IN ('HS', 'MS')
GROUP BY s.seller_id, s.seller_name, s.segment
HAVING last_spend_day <= DATE_SUB(:list_day, INTERVAL :quiet_days + 1 DAY)
