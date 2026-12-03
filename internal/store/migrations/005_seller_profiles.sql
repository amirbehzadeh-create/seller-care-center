-- Seller profile fetched from the seller database (contact enrichment): owner name, when it was fetched, and every phone number.
-- sellers.phone stays the primary number used in lists and search; seller_phones keeps all of them.
ALTER TABLE sellers
  ADD COLUMN owner_name VARCHAR(255) NOT NULL DEFAULT '' AFTER name,
  ADD COLUMN profile_status VARCHAR(16) NOT NULL DEFAULT '' AFTER segment,
  ADD COLUMN profile_fetched_at DATETIME NULL AFTER profile_status;

CREATE TABLE seller_phones (
  id           BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  seller_id    BIGINT NOT NULL,
  kind         VARCHAR(16)  NOT NULL,
  number       VARCHAR(32)  NOT NULL,
  contact_id   BIGINT NULL,
  contact_name VARCHAR(255) NOT NULL DEFAULT '',
  role         VARCHAR(64)  NOT NULL DEFAULT '',
  is_default   TINYINT(1) NOT NULL DEFAULT 0,
  active       TINYINT(1) NOT NULL DEFAULT 1,
  restricted   TINYINT(1) NOT NULL DEFAULT 0,
  sort         INT NOT NULL DEFAULT 0,
  KEY ix_seller_phones_seller (seller_id, sort),
  KEY ix_seller_phones_number (number)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- The contact query (and other long settings) does not fit in 255 characters.
ALTER TABLE settings MODIFY v TEXT NOT NULL;
