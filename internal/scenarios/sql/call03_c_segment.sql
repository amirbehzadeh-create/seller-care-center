-- =====================================================================================================
-- CALL-03  مرحلهٔ ۳ از ۳: سگمنت HS/MS (قاعدهٔ 00b)
-- منبع: AdService ClickHouse (adservice.seller_wallet_transactions)        واحد: ریال        وقت: تهران
-- وضعیت: پیشنهادی؛ هنوز روی هیچ دیتابیسی اجرا نشده است.
-- -----------------------------------------------------------------------------------------------------
-- رتبه‌بندی روی همهٔ سلرها حساب می‌شود (یک‌سوم‌های تجمعی خرج پول واقعی ۳۰ روز تا دیروز، همان CALL-08)
-- و فقط سلرهای :seller_ids با سگمنت HS یا MS برمی‌گردند. سلری که در ۳۰ روز خرج پول واقعی نداشته رتبه ندارد
-- و کنار می‌رود.
-- =====================================================================================================
WITH
seg_spend AS (
    SELECT marketplace_seller_id AS seller_id, sum(amount) AS spend30_real
    FROM adservice.seller_wallet_transactions FINAL
    WHERE created_at >= toDateTime(toDate(:list_day) - 30, 'Asia/Tehran')
      AND created_at <  toDateTime(toDate(:list_day), 'Asia/Tehran')
      AND type IN ('spend', 'spend_credit')
      AND service IN ('cpc_campaign', 'lightening_deal', 'video_ads', 'ecrm_retargeting_campaign', 'offsite_retargeting_campaign')
      AND marketplace_seller_id NOT IN (1, 744411)
      AND (   (type = 'spend_credit' AND credit_id IS NOT NULL)
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id > 329)
           OR (type = 'spend' AND gift_card_id IS NULL AND cheque_id IS NULL AND credit_id IS NULL))
    GROUP BY seller_id
    HAVING spend30_real > 0
),
seg AS (
    SELECT seller_id, spend30_real,
           multiIf(cum_share <= 1/3, 'HS', cum_share <= 2/3, 'MS', 'LS') AS segment
    FROM (
        SELECT seller_id, spend30_real,
               sum(spend30_real) OVER (ORDER BY spend30_real DESC, seller_id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
                 / sum(spend30_real) OVER () AS cum_share
        FROM seg_spend
    )
)
SELECT seller_id, segment, spend30_real AS spend30_real_all_ads
FROM seg
WHERE seller_id IN (:seller_ids) AND segment IN ('HS', 'MS')
