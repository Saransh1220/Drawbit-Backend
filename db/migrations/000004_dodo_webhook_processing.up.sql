ALTER TABLE users
    ADD COLUMN dodo_last_event_at TIMESTAMPTZ,
    ADD COLUMN dodo_last_event_rank SMALLINT,
    ADD COLUMN dodo_suspended_ai_credits INTEGER;

CREATE UNIQUE INDEX users_dodo_subscription_unique ON users (dodo_subscription_id)
    WHERE dodo_subscription_id IS NOT NULL AND dodo_subscription_id <> '';
CREATE UNIQUE INDEX users_dodo_customer_unique ON users (dodo_customer_id)
    WHERE dodo_customer_id IS NOT NULL AND dodo_customer_id <> '';

CREATE INDEX users_dodo_checkout_lookup ON users (dodo_checkout_session_id);

ALTER TABLE dodo_webhook_events
    ADD COLUMN subscription_id VARCHAR(128),
    ADD COLUMN occurred_at TIMESTAMPTZ,
    ADD COLUMN body_sha256 BYTEA,
    ADD COLUMN outcome TEXT NOT NULL DEFAULT 'applied',
    ADD COLUMN reason TEXT,
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX dodo_webhook_applied_subscriptions ON dodo_webhook_events (subscription_id, user_id)
    WHERE outcome = 'applied';

CREATE INDEX dodo_webhook_unresolved ON dodo_webhook_events (created_at)
    WHERE outcome = 'unresolved';
