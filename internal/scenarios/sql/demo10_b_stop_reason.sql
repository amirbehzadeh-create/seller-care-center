-- DEMO-10 مرحلهٔ ۲ (دادهٔ نمونه): آیا توقف به‌خاطر کیف پول است؟
SELECT c.seller_id,
       MAX(c.reason = 'paused_wallet_exhausted') AS stopped_by_wallet,
       GROUP_CONCAT(DISTINCT c.reason ORDER BY c.reason) AS stop_reasons
FROM demo_campaigns c
WHERE c.seller_id IN (:seller_ids)
GROUP BY c.seller_id
