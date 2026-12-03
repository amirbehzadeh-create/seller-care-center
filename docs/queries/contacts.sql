-- Seller Care Center: seller profile and every contact number (Marketplace MySQL, digikala_marketplace).
-- Input :seller_ids = the sellers a scenario run found (the panel fills it, up to 200 per query).
-- One row per contact person; a seller without contacts still returns one row with empty contact columns.
SELECT s.id                          AS seller_id,
       s.business_name_fa            AS business_name,
       s.first_name, s.last_name,
       s.register_phone, s.old_register_phone,
       c.id                          AS contact_id,
       c.role                        AS contact_role,
       c.title                       AS contact_title,
       c.first_name                  AS contact_first_name,
       c.last_name                   AS contact_last_name,
       c.mobile_phone, c.phone, c.internal_phone,
       c.active                      AS contact_active,
       c.is_restricted_number,
       (c.id = s.default_contact_id) AS is_default_contact
FROM marketplace_sellers s
LEFT JOIN marketplace_seller_contacts c ON c.marketplace_seller_id = s.id
WHERE s.id IN (:seller_ids)
ORDER BY s.id, c.id
