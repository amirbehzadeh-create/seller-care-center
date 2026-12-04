-- DEMO-08 بازبینی (دادهٔ نمونه).
SELECT sp.seller_id,
       SUM(CASE WHEN sp.day <  DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_base_P,
       SUM(CASE WHEN sp.day >= DATE_SUB(:list_day, INTERVAL 30 DAY) THEN sp.amount ELSE 0 END) AS spend_now_C,
       DATE_SUB(:list_day, INTERVAL 60 DAY) AS base_from, DATE_SUB(:list_day, INTERVAL 31 DAY) AS base_to,
       DATE_SUB(:list_day, INTERVAL 30 DAY) AS now_from,  DATE_SUB(:list_day, INTERVAL 1 DAY)  AS now_to
FROM demo_spend sp
WHERE sp.seller_id = :seller_id AND sp.day >= DATE_SUB(:list_day, INTERVAL 60 DAY) AND sp.day < :list_day
GROUP BY sp.seller_id
HAVING spend_base_P >= :min_prev AND spend_now_C <= (1 - :min_drop) * spend_base_P
