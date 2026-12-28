-- A single autocommit statement. Only unreserved wallet funds are eligible.
-- Unlimited keys take a shared row lock so a limit change cannot race the debit.
WITH prior AS MATERIALIZED (
    SELECT 1 FROM billing_transactions
    WHERE type IN ('charge','hold','settle','recharge')
      AND COALESCE(metrics->>'billing_dedupe_key', '') <> ''
      AND metrics->>'billing_dedupe_key' = $11
    LIMIT 1
), eligible_key AS MATERIALIZED (
    SELECT id FROM api_keys
    WHERE id = $2 AND user_id = $1 AND credit_limit = 0 AND is_active
    FOR SHARE
), wallet AS MATERIALIZED (
    SELECT u.id, u.inviter_id, u.rebate_ratio, u.reward_balance,
           LEAST(u.reward_balance, $5::bigint) AS reward,
           COALESCE((SELECT value FROM system_settings WHERE key = 'default_rebate_ratio'), '0') AS default_ratio
    FROM users u
    WHERE u.id = $1 AND u.is_active AND u.balance >= $5 AND u.reward_balance >= 0
      AND EXISTS (SELECT 1 FROM eligible_key)
      AND NOT EXISTS (SELECT 1 FROM prior)
      AND NOT EXISTS (
          SELECT 1 FROM user_model_credits
          WHERE user_id = $1 AND model_name = $3 AND credits > 0
      )
    FOR NO KEY UPDATE OF u
), original AS MATERIALIZED (
    -- Only a settlement revisits an existing attribution row. Lock it after
    -- the wallet. A concurrent replay can miss the first ledger insert in its
    -- snapshot, but FOR UPDATE sees the new total after waiting for the owner.
    -- Even an ineligible wallet must distinguish an open hold (quota
    -- fallback) from a refunded or concurrently settled one (no debit).
    SELECT r.id, r.general_credits, w.id AS wallet_id
    FROM invite_rebates r
    LEFT JOIN wallet w ON w.id = r.user_id
    WHERE $12::text = 'settle' AND r.user_id = $1 AND r.corr_id = $7
      AND NOT EXISTS (SELECT 1 FROM prior)
      AND EXISTS (
          SELECT 1 FROM billing_transactions
          WHERE user_id = $1 AND corr_id <> '' AND corr_id = $7 AND type = 'hold'
            AND channel_id = $4 AND api_key_id = $2 AND credits = $13 AND model_credit_charged = 0
            AND metrics->>'atomic_wallet' = 'true'
      )
    FOR UPDATE OF r
), debited AS (
    UPDATE users u
    SET balance = u.balance - $5, reward_balance = w.reward_balance - w.reward
    FROM wallet w
    WHERE u.id = w.id AND u.balance >= $5
      AND ($12 = 'hold' OR EXISTS (SELECT 1 FROM original WHERE wallet_id = w.id AND general_credits = $13))
      AND (w.rebate_ratio IS NOT NULL OR w.default_ratio ~ '^[0-9]{1,18}([.][0-9]{1,20})?$')
    RETURNING u.id, u.balance, w.reward,
              COALESCE(NULLIF(w.inviter_id, w.id), 0) AS inviter_id,
              COALESCE(w.rebate_ratio, w.default_ratio::double precision) AS ratio
), ledger AS (
    INSERT INTO billing_transactions
        (user_id, channel_id, api_key_id, pool_key_id, corr_id, type, credits, cost,
         model_credit_charged, balance_after, metrics, llm_log_id, task_id, created_at)
    -- Leases may already be spent in Redis but still awaiting their ledger entry.
    -- Only include them in the balance snapshot, never in wallet eligibility.
    SELECT id, $4, $2, $6, $7, $12, $5, $8, 0, balance + COALESCE((
        SELECT SUM(remaining_credits)::bigint FROM billing_quota_leases
        WHERE user_id = $1 AND status = 'active' AND expires_at > NOW()
    ), 0), $9::jsonb, 0, 0, $10
    FROM debited
    RETURNING user_id, corr_id, credits, cost, pool_key_id, created_at
), rebate AS (
    -- The unique (user_id, corr_id) constraint rolls back the entire statement on replay.
    INSERT INTO invite_rebates
        (user_id, corr_id, inviter_id, ratio, general_credits, reward_credits,
         eligible_credits, paid_credits, pending, created_at, updated_at)
    SELECT l.user_id, l.corr_id, d.inviter_id,
           CASE WHEN d.ratio BETWEEN 0 AND 1 THEN d.ratio ELSE 0 END,
           l.credits, d.reward, l.credits - d.reward, 0, true, l.created_at, l.created_at
    FROM ledger l JOIN debited d ON d.id = l.user_id
    WHERE $12 = 'hold'
), settled AS (
    -- Preserve the inviter, original ratio, and any prior payout. Match
    -- applyInviteFunds for a general-credit supplement to this same request.
    UPDATE invite_rebates r
    SET general_credits = r.general_credits + l.credits,
        reward_credits = r.reward_credits + d.reward,
        eligible_credits = r.eligible_credits + (l.credits - d.reward),
        pending = true, updated_at = l.created_at
    FROM ledger l JOIN debited d ON d.id = l.user_id
    WHERE $12 = 'settle' AND r.id = (SELECT id FROM original)
), vendor AS (
    INSERT INTO billing_post_billing_jobs
        (user_id, pool_key_id, credits, cost, rebate_done, vendor_done, status,
         attempts, next_run_at, last_error, created_at, updated_at)
    SELECT user_id, pool_key_id, 0, cost, true, false, 'pending',
           0, created_at, '', created_at, created_at
    FROM ledger WHERE pool_key_id > 0 AND cost <> 0
)
SELECT EXISTS (SELECT 1 FROM ledger),
       EXISTS (SELECT 1 FROM prior) OR EXISTS (SELECT 1 FROM original WHERE general_credits > $13),
       $12 = 'settle' AND NOT EXISTS (SELECT 1 FROM original WHERE general_credits = $13)
