-- Fake seller profiles for the demo source, shaped like Marketplace MySQL (digikala_marketplace):
-- same table and column names as marketplace_sellers / marketplace_seller_contacts (subset), so the
-- panel's suggested contact query runs unchanged against the demo. Every number here is fake.
-- Needs 02_demo_data.sql first (uses its seq table). Re-runnable.
SET NAMES utf8mb4;
USE ht_demo_source;

DROP TABLE IF EXISTS marketplace_seller_contacts;
DROP TABLE IF EXISTS marketplace_sellers;

CREATE TABLE marketplace_sellers (
  id                 MEDIUMINT UNSIGNED NOT NULL PRIMARY KEY,
  business_name_fa   VARCHAR(100) NULL,
  first_name         VARCHAR(100) NULL,
  last_name          VARCHAR(100) NULL,
  register_phone     VARCHAR(12) NULL,
  old_register_phone VARCHAR(12) NULL,
  default_contact_id INT UNSIGNED NULL
) DEFAULT CHARSET=utf8mb4;

CREATE TABLE marketplace_seller_contacts (
  id                    INT UNSIGNED NOT NULL PRIMARY KEY,
  marketplace_seller_id MEDIUMINT UNSIGNED NULL,
  active                TINYINT(1) NOT NULL DEFAULT 1,
  first_name            VARCHAR(60) NULL,
  last_name             VARCHAR(60) NULL,
  role                  ENUM('admin_general','admin_promotions','sale_manager','admin_content','category_manager','admin_finance','account_owner','business_partner','digiexpress_manager','other') NULL,
  title                 VARCHAR(60) NULL,
  mobile_phone          VARCHAR(12) NULL,
  phone                 VARCHAR(12) NULL,
  internal_phone        VARCHAR(12) NULL,
  is_restricted_number  TINYINT(1) NOT NULL DEFAULT 0,
  KEY (marketplace_seller_id)
) DEFAULT CHARSET=utf8mb4;

-- Sellers 1001-1059 exist (1060 is missing on purpose: "not found"). Every 5th has an old registration number.
INSERT INTO marketplace_sellers
SELECT 1000 + n, CONCAT('فروشگاه نمونه ', n), ELT(1 + n % 4, 'علی', 'مریم', 'رضا', 'سارا'), ELT(1 + n % 3, 'احمدی', 'کریمی', 'رضایی'),
       CONCAT('0912', LPAD((n * 7919) % 10000000, 7, '0')),
       IF(n % 5 = 0, CONCAT('0919', LPAD((n * 104729) % 10000000, 7, '0')), NULL),
       IF(n % 4 = 0, NULL, 50000 + n * 10 + 1)
FROM seq WHERE n < 60;

-- Contact 1 (the default one for 3 of every 4 sellers): account owner with mobile and landline.
INSERT INTO marketplace_seller_contacts
SELECT 50000 + n * 10 + 1, 1000 + n, 1, ELT(1 + n % 4, 'علی', 'مریم', 'رضا', 'سارا'), ELT(1 + n % 3, 'احمدی', 'کریمی', 'رضایی'),
       'account_owner', 'مدیر فروشگاه', CONCAT('0935', LPAD((n * 31337) % 10000000, 7, '0')), CONCAT('021', LPAD((n * 7477) % 100000000, 8, '0')), NULL, 0
FROM seq WHERE n < 60;

-- Contact 2 for every 2nd seller: sales manager; every 6th one is restricted, every 7th inactive.
INSERT INTO marketplace_seller_contacts
SELECT 50000 + n * 10 + 2, 1000 + n, IF(n % 7 = 0, 0, 1), 'نیما', 'صادقی', 'sale_manager', NULL,
       CONCAT('0936', LPAD((n * 15485863) % 10000000, 7, '0')), NULL, LPAD(100 + n, 3, '0'), IF(n % 6 = 0, 1, 0)
FROM seq WHERE n < 60 AND n % 2 = 0;
