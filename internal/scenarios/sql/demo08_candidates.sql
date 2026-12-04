-- DEMO-08 (فقط دادهٔ نمونهٔ محلی ht_demo_source): همان قاعدهٔ CALL-08 روی demo_spend.
SELECT s.seller_id, s.seller_name, s.segment,
       SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_prev_P,
       SUM(CASE WHEN sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_cur_C,
       SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE -sp.amount END) AS spend_lost,
       ROUND(1 - SUM(CASE WHEN sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END)
               / SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END), 3) AS drop_share,
       DATE_SUB(:list_day, INTERVAL 60 DAY) AS prev_from, DATE_SUB(:list_day, INTERVAL 31 DAY) AS prev_to,
       DATE_SUB(:list_day, INTERVAL 30 DAY) AS cur_from,  DATE_SUB(:list_day, INTERVAL 1 DAY)  AS cur_to
FROM demo_spend sp
JOIN demo_sellers s ON s.seller_id = sp.seller_id
WHERE sp.day >= DATE_SUB(:list_day, INTERVAL 60 DAY) AND sp.day < :list_day
GROUP BY s.seller_id, s.seller_name, s.segment
HAVING spend_prev_P >= :min_prev AND spend_cur_C <= (1 - :min_drop) * spend_prev_P
