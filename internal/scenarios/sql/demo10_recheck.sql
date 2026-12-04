-- DEMO-10 بازبینی (دادهٔ نمونه).
SELECT w.seller_id, w.balance AS usable_search,
       (SELECT COALESCE(SUM(amount), 0) FROM demo_spend WHERE seller_id = :seller_id AND day >= :detected_day) AS spend_since_detected
FROM demo_wallet w
WHERE w.seller_id = :seller_id AND w.balance >= :min_balance
HAVING spend_since_detected = 0
