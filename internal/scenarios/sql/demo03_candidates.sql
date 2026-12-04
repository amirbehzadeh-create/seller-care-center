-- DEMO-03 (دادهٔ نمونه): کمپین به‌خاطر کیف پول حداقل :min_hours ساعت متوقف مانده و موجودی حداکثر :max_balance است.
SELECT c.seller_id, s.seller_name, s.segment, c.id AS campaign_id, c.title,
       c.status_changed_at AS stopped_at, TIMESTAMPDIFF(HOUR, c.status_changed_at, NOW()) AS hours_stopped, w.balance
FROM demo_campaigns c
JOIN demo_sellers s ON s.seller_id = c.seller_id
JOIN demo_wallet w  ON w.seller_id = c.seller_id
WHERE c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
  AND c.status_changed_at <= DATE_SUB(NOW(), INTERVAL :min_hours HOUR)
  AND w.balance <= :max_balance
  AND s.segment IN ('HS', 'MS')
