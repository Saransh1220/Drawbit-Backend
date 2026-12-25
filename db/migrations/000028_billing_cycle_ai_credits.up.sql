ALTER TABLE users
    ADD COLUMN ai_credits_next_reset_at TIMESTAMPTZ,
    ADD COLUMN ai_credits_period_end TIMESTAMPTZ,
    ADD COLUMN ai_credits_cycle_anchor TIMESTAMPTZ;

-- Backfill existing active/trialing Dodo monthly Plus subscribers from current_period_end
-- without modifying their remaining/limit credit balances.
UPDATE users
SET ai_credits_period_end = current_period_end,
    ai_credits_next_reset_at = current_period_end,
    ai_credits_cycle_anchor = current_period_end
WHERE NOT is_anonymous
  AND subscription_tier = 'Plus'
  AND subscription_status IN ('active', 'trialing')
  AND dodo_subscription_id IS NOT NULL
  AND dodo_subscription_id <> ''
  AND current_period_end IS NOT NULL
  AND current_period_end > NOW()
  AND (current_period_end - NOW()) <= INTERVAL '35 days'
  AND ai_credits_next_reset_at IS NULL;

-- For existing multi-month/annual subscribers (> 35 days remaining), record the period end
-- so duplicate renewal webhooks still deduplicate while UTC-month fallback handles resets
-- until the next subscription event establishes a monthly anchor.
UPDATE users
SET ai_credits_period_end = current_period_end
WHERE NOT is_anonymous
  AND subscription_tier = 'Plus'
  AND subscription_status IN ('active', 'trialing')
  AND dodo_subscription_id IS NOT NULL
  AND dodo_subscription_id <> ''
  AND current_period_end IS NOT NULL
  AND (current_period_end - NOW()) > INTERVAL '35 days'
  AND ai_credits_period_end IS NULL;

