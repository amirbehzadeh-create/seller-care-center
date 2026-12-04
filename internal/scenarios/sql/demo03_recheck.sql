-- DEMO-03 بازبینی (دادهٔ نمونه).
SELECT c.seller_id, c.id AS campaign_id, c.status, w.balance
FROM demo_campaigns c
JOIN demo_wallet w ON w.seller_id = c.seller_id
WHERE c.seller_id = :seller_id AND c.status = 'paused' AND c.reason = 'paused_wallet_exhausted'
  AND w.balance <= :max_balance
