-- DEMO-10 مرحلهٔ ۳ (دادهٔ نمونه): موجودی بیشتر از :min_balance.
SELECT w.seller_id, w.balance AS usable_search, 0 AS cheque_payer
FROM demo_wallet w
WHERE w.seller_id IN (:seller_ids) AND w.balance > :min_balance
