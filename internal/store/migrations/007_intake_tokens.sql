-- API keys for the daily intake (the laptop collector sends each scenario's result to the server).
-- Only the sha256 of a key is stored; the key itself is shown once when it is created.
CREATE TABLE intake_tokens (
  id            BIGINT AUTO_INCREMENT PRIMARY KEY,
  name          VARCHAR(100) NOT NULL,
  token_hash    CHAR(64) NOT NULL,
  created_by    BIGINT NULL,
  created_at    DATETIME NOT NULL,
  last_used_at  DATETIME NULL,
  revoked_at    DATETIME NULL,
  UNIQUE KEY uq_intake_token_hash (token_hash)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
