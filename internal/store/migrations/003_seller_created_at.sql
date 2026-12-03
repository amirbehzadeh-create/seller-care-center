-- When a seller first entered the program (first imported by any scenario run). Used to list all sellers, newest first.
ALTER TABLE sellers ADD COLUMN created_at DATETIME NULL AFTER segment;

UPDATE sellers s SET created_at = COALESCE(
  (SELECT MIN(g.first_seen_at) FROM signals g WHERE g.seller_id = s.seller_id),
  s.updated_at);

ALTER TABLE sellers MODIFY created_at DATETIME NOT NULL, ADD KEY ix_sellers_created (created_at);
