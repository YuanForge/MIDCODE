CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_admin_user_unkeyed_spend
ON billing_transactions(user_id) INCLUDE (type, credits)
WHERE (api_key_id IS NULL OR api_key_id<=0) AND type IN ('charge','hold','settle','refund');
