-- Without this the client charset (latin1 in the container and in a default client) double-encodes Persian text.
SET NAMES utf8mb4;
-- Fake data for the demo source (dates are relative to today, so re-run this file to refresh: make demo-refresh).
-- 60 sellers in four groups:
--   1-15  : spend dropped ~70% in the last 30 days (DEMO-08); 11-15 also have a wallet-paused campaign (multi-reason)
--   16-30 : no spend for the last 10 days but enough balance (DEMO-10)
--   31-45 : campaign paused for wallet for 3+ days with low balance (DEMO-03)
--   46-60 : healthy sellers (never listed)
USE ht_demo_source;

CREATE TABLE IF NOT EXISTS demo_sellers (seller_id BIGINT PRIMARY KEY, seller_name VARCHAR(128), phone VARCHAR(32), segment VARCHAR(8)) DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS demo_spend (seller_id BIGINT, day DATE, amount BIGINT, KEY (seller_id, day)) DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS demo_wallet (seller_id BIGINT PRIMARY KEY, balance BIGINT) DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS demo_campaigns (id BIGINT PRIMARY KEY, seller_id BIGINT, title VARCHAR(128), status VARCHAR(32), reason VARCHAR(64), status_changed_at DATETIME) DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS seq (n INT PRIMARY KEY);

TRUNCATE demo_sellers;
TRUNCATE demo_spend;
TRUNCATE demo_wallet;
TRUNCATE demo_campaigns;
TRUNCATE seq;

INSERT INTO seq (n) WITH RECURSIVE s AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM s WHERE n < 60) SELECT n FROM s;

INSERT INTO demo_sellers
SELECT 1000 + n, CONCAT('فروشگاه نمونه ', n), CONCAT('0912', LPAD((n * 7919) % 10000000, 7, '0')), ELT(1 + n % 3, 'HS', 'MS', 'LS')
FROM seq;

INSERT INTO demo_spend
SELECT 1000 + a.n, DATE_SUB(CURDATE(), INTERVAL b.n DAY),
       CASE WHEN a.n <= 15 THEN IF(b.n > 30, 5000000, 1500000)
            WHEN a.n <= 30 THEN IF(b.n > 10, 3000000, 0)
            WHEN a.n <= 45 THEN 2000000
            ELSE 2500000 END
FROM seq a JOIN seq b
WHERE NOT (a.n BETWEEN 16 AND 30 AND b.n <= 10);

INSERT INTO demo_wallet
SELECT 1000 + n, CASE WHEN n BETWEEN 16 AND 30 THEN 5000000
                      WHEN n BETWEEN 31 AND 45 THEN 300000
                      WHEN n BETWEEN 11 AND 15 THEN 200000
                      ELSE 10000000 END
FROM seq;

INSERT INTO demo_campaigns
SELECT 5000 + n, 1000 + n, CONCAT('کمپین سرچ ', n),
       IF(n BETWEEN 31 AND 45 OR n BETWEEN 11 AND 15, 'paused', 'running'),
       IF(n BETWEEN 31 AND 45 OR n BETWEEN 11 AND 15, 'paused_wallet_exhausted', ''),
       DATE_SUB(NOW(), INTERVAL (72 + n) HOUR)
FROM seq;
