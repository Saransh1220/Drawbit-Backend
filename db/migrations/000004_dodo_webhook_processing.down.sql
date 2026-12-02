DROP INDEX dodo_webhook_unresolved;
DROP INDEX dodo_webhook_applied_subscriptions;
ALTER TABLE dodo_webhook_events
    DROP COLUMN updated_at,
    DROP COLUMN reason,
    DROP COLUMN outcome,
    DROP COLUMN body_sha256,
    DROP COLUMN occurred_at,
    DROP COLUMN subscription_id;

DROP INDEX users_dodo_checkout_lookup;
DROP INDEX users_dodo_customer_unique;
DROP INDEX users_dodo_subscription_unique;
ALTER TABLE users
    DROP COLUMN dodo_suspended_ai_credits,
    DROP COLUMN dodo_last_event_rank,
    DROP COLUMN dodo_last_event_at;
