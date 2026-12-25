ALTER TABLE users
    DROP COLUMN IF EXISTS ai_credits_cycle_anchor,
    DROP COLUMN IF EXISTS ai_credits_period_end,
    DROP COLUMN IF EXISTS ai_credits_next_reset_at;
