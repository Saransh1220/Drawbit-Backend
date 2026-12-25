package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	"github.com/drawbit/backend/internal/shared/credits"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type WebhookStore struct {
	pool *pgxpool.Pool
}

func NewWebhookStore(pool *pgxpool.Pool) *WebhookStore {
	return &WebhookStore{pool: pool}
}

func (s *WebhookStore) ProcessSubscriptionEvent(ctx context.Context, event domain.SubscriptionEvent, productID string, monthlyCredits int, now time.Time) (domain.WebhookOutcome, error) {
	payload, err := json.Marshal(event)
	if err != nil {
		return "", err
	}

	var outcome domain.WebhookOutcome
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO dodo_webhook_events
				(event_id, event_type, payload, subscription_id, occurred_at, body_sha256, outcome)
			VALUES ($1, $2, $3, $4, $5, $6, 'unresolved')
			ON CONFLICT (event_id) DO NOTHING
		`, event.ID, event.Type, payload, event.SubscriptionID, event.OccurredAt, event.Digest[:])
		if err != nil {
			return err
		}

		var previous domain.WebhookOutcome
		var digest []byte
		err = tx.QueryRow(ctx, `
			SELECT outcome, body_sha256 FROM dodo_webhook_events WHERE event_id = $1 FOR UPDATE
		`, event.ID).Scan(&previous, &digest)
		if err != nil {
			return err
		}
		switch {
		case digest != nil && !bytes.Equal(digest, event.Digest[:]):
			outcome = domain.WebhookCollision
			return nil
		case previous != domain.WebhookUnresolved:
			outcome = domain.WebhookDuplicate
			return nil
		}

		result, err := applySubscriptionEvent(ctx, tx, event, productID, monthlyCredits, now, false)
		if err != nil {
			return err
		}
		outcome = result.outcome
		_, err = tx.Exec(ctx, `
			UPDATE dodo_webhook_events
			SET outcome = $2, reason = NULLIF($3, ''), user_id = NULLIF($4, ''), updated_at = NOW()
			WHERE event_id = $1
		`, event.ID, outcome, result.reason, result.userID)
		return err
	})
	return outcome, err
}

func (s *WebhookStore) ReconcileCheckout(ctx context.Context, event domain.SubscriptionEvent, productID string, monthlyCredits int, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := applySubscriptionEvent(ctx, tx, event, productID, monthlyCredits, now, true)
		return err
	})
}

type eventResult struct {
	outcome domain.WebhookOutcome
	reason  string
	userID  string
}

type billingAccount struct {
	id, subscriptionID, customerID, checkoutID, productID string
	status                                                auth.SubscriptionStatus
	tier                                                  auth.SubscriptionTier
	lastEventAt                                           *time.Time
	lastEventRank                                         *int16
	creditMonth                                           string
	remaining                                             int
	limit                                                 int
	nextResetAt                                           *time.Time
	periodEnd                                             *time.Time
	cycleAnchor                                           *time.Time
	suspended                                             *int
}

func applySubscriptionEvent(ctx context.Context, tx pgx.Tx, event domain.SubscriptionEvent, productID string, monthlyCredits int, now time.Time, fromCheckout bool) (eventResult, error) {
	// Serialize first ownership claims for the same provider objects, even when
	// the candidate users do not share a database row.
	for _, lock := range []string{"dodo:customer:" + event.CustomerID, "dodo:subscription:" + event.SubscriptionID} {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lock); err != nil {
			return eventResult{}, err
		}
	}
	account, reason, err := resolveBillingAccount(ctx, tx, event)
	if err != nil {
		return eventResult{}, err
	}
	if account == nil {
		if reason == "conflicting_account_identifiers" {
			return eventResult{domain.WebhookIgnored, reason, ""}, nil
		}
		if event.ProductID != productID {
			return eventResult{domain.WebhookIgnored, "unrelated_product", ""}, nil
		}
		return eventResult{domain.WebhookUnresolved, reason, ""}, nil
	}

	ignore := func(reason string) (eventResult, error) {
		return eventResult{domain.WebhookIgnored, reason, account.id}, nil
	}
	checkoutMatches := account.checkoutID != "" && event.CheckoutID == account.checkoutID
	if fromCheckout && (!checkoutMatches || account.id != event.UserID || account.productID != productID ||
		event.ProductID != productID || !event.GrantsPlus() || account.subscriptionID == event.SubscriptionID) {
		// Recheck the owned checkout under lock. An older checkout must not
		// replace or resurrect a subscription already linked by a webhook.
		return ignore("checkout_superseded")
	}
	if event.ProductID != productID {
		if account.subscriptionID != event.SubscriptionID {
			return ignore("unrelated_product")
		}
		// The currently linked subscription can leave Plus through a plan change.
		event.Status = auth.StatusCanceled
	}
	rank := event.StatusRank()
	if account.lastEventAt != nil &&
		(event.OccurredAt.Before(*account.lastEventAt) ||
			event.OccurredAt.Equal(*account.lastEventAt) && account.lastEventRank != nil && rank <= *account.lastEventRank) {
		return ignore("older_subscription_state")
	}
	if fromCheckout {
		// A signed event wins if its provider timestamp equals checkout creation.
		rank = 0
	}

	var historicalOwner string
	err = tx.QueryRow(ctx, `SELECT user_id FROM dodo_webhook_events
		WHERE subscription_id = $1 AND outcome = 'applied' AND user_id IS NOT NULL LIMIT 1`,
		event.SubscriptionID).Scan(&historicalOwner)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return eventResult{}, err
	}
	if historicalOwner != "" && historicalOwner != account.id {
		return ignore("subscription_already_owned")
	}

	if account.subscriptionID != "" && account.subscriptionID != event.SubscriptionID {
		if historicalOwner != "" || !event.GrantsPlus() ||
			(account.status != auth.StatusCanceled && account.status != auth.StatusInactive) ||
			(!checkoutMatches && (event.UserID != account.id || account.checkoutID == "")) {
			return ignore("different_subscription")
		}
	}
	if account.subscriptionID == "" && account.customerID == "" && !checkoutMatches &&
		(event.UserID != account.id || account.checkoutID == "" || account.productID != productID) {
		return eventResult{domain.WebhookUnresolved, "checkout_not_linked", account.id}, nil
	}

	tier, limit, remaining := auth.TierFree, 0, 0
	month, suspended := account.creditMonth, account.suspended
	nextResetAt, periodEnd, cycleAnchor := account.nextResetAt, account.periodEnd, account.cycleAnchor
	if event.GrantsPlus() {
		tier = auth.TierPlus
		granted := credits.EvaluateBillingGrant(credits.BillingCreditState{
			Remaining:   account.remaining,
			Limit:       account.limit,
			ResetMonth:  account.creditMonth,
			NextResetAt: account.nextResetAt,
			PeriodEnd:   account.periodEnd,
			CycleAnchor: account.cycleAnchor,
			Suspended:   account.suspended,
		}, credits.BillingGrantInput{
			SameSubscription: account.subscriptionID != "" && account.subscriptionID == event.SubscriptionID,
			EventPeriodEnd:   event.PeriodEnd,
			MonthlyCredits:   monthlyCredits,
			Now:              now,
		})
		limit = granted.Limit
		remaining = granted.Remaining
		month = granted.ResetMonth
		nextResetAt = granted.NextResetAt
		periodEnd = granted.PeriodEnd
		cycleAnchor = granted.CycleAnchor
		suspended = granted.Suspended
	} else if account.tier == auth.TierPlus {
		suspended = new(max(0, account.remaining))
	}

	cancelAtEnd := event.CancelAtEnd
	if event.Status == auth.StatusCanceled || (cancelAtEnd == nil && account.subscriptionID != event.SubscriptionID) {
		cancelAtEnd = new(false)
	}
	_, err = tx.Exec(ctx, `
		UPDATE users
		SET subscription_tier = $2, subscription_status = $3, dodo_customer_id = $4,
		    dodo_subscription_id = $5::varchar, dodo_product_id = $6,
		    cancel_at_period_end = COALESCE($7, cancel_at_period_end),
		    current_period_end = CASE WHEN dodo_subscription_id IS DISTINCT FROM $5::varchar THEN $8::timestamptz
		        ELSE COALESCE($8::timestamptz, current_period_end) END,
		    ai_credits_limit = $9::integer, ai_credits_remaining = $10::integer,
		    ai_credits_reset_month = NULLIF($11::varchar, ''),
		    ai_credits_next_reset_at = $16::timestamptz,
		    ai_credits_period_end = $17::timestamptz,
		    ai_credits_cycle_anchor = $18::timestamptz,
		    ai_credits_updated_at = CASE WHEN ai_credits_limit <> $9::integer OR ai_credits_remaining <> $10::integer
		        OR ai_credits_reset_month IS DISTINCT FROM NULLIF($11::varchar, '')
		        OR ai_credits_next_reset_at IS DISTINCT FROM $16::timestamptz
		        OR ai_credits_period_end IS DISTINCT FROM $17::timestamptz
		        OR ai_credits_cycle_anchor IS DISTINCT FROM $18::timestamptz
		        THEN $12 ELSE ai_credits_updated_at END,
		    dodo_suspended_ai_credits = $13, dodo_last_event_at = $14, dodo_last_event_rank = $15,
		    updated_at = NOW()
		WHERE id = $1
	`, account.id, tier, event.Status, event.CustomerID, event.SubscriptionID, event.ProductID,
		cancelAtEnd, event.PeriodEnd, limit, remaining, month, now, suspended, event.OccurredAt, rank,
		nextResetAt, periodEnd, cycleAnchor)
	return eventResult{domain.WebhookApplied, "", account.id}, err
}

func resolveBillingAccount(ctx context.Context, tx pgx.Tx, event domain.SubscriptionEvent) (*billingAccount, string, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, COALESCE(dodo_subscription_id, ''), COALESCE(dodo_customer_id, ''),
		       COALESCE(dodo_checkout_session_id, ''), COALESCE(dodo_product_id, ''), COALESCE(email, ''),
		       subscription_status, subscription_tier, dodo_last_event_at, dodo_last_event_rank,
		       COALESCE(ai_credits_reset_month, ''), ai_credits_remaining, ai_credits_limit,
		       ai_credits_next_reset_at, ai_credits_period_end, ai_credits_cycle_anchor,
		       dodo_suspended_ai_credits
		FROM users
		WHERE NOT is_anonymous AND (
			($1 <> '' AND id = $1) OR dodo_subscription_id = $2 OR dodo_customer_id = $3 OR
			($4 <> '' AND dodo_checkout_session_id = $4 AND $5 <> '' AND lower(email) = $5)
		)
		ORDER BY id FOR UPDATE
	`, event.UserID, event.SubscriptionID, event.CustomerID, event.CheckoutID, event.Email)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var account *billingAccount
	conflict := false
	for rows.Next() {
		var candidate billingAccount
		var email string
		if err := rows.Scan(&candidate.id, &candidate.subscriptionID, &candidate.customerID, &candidate.checkoutID,
			&candidate.productID, &email, &candidate.status, &candidate.tier, &candidate.lastEventAt,
			&candidate.lastEventRank, &candidate.creditMonth, &candidate.remaining, &candidate.limit,
			&candidate.nextResetAt, &candidate.periodEnd, &candidate.cycleAnchor, &candidate.suspended); err != nil {
			return nil, "", err
		}
		hasProviderLink := candidate.subscriptionID == event.SubscriptionID || candidate.customerID == event.CustomerID
		conflict = conflict || (account != nil && account.id != candidate.id) ||
			(event.UserID != "" && candidate.id != event.UserID) ||
			(candidate.customerID != "" && candidate.customerID != event.CustomerID) ||
			(!hasProviderLink && event.Email != "" && !strings.EqualFold(email, event.Email)) ||
			(!hasProviderLink && event.CheckoutID != "" && candidate.checkoutID != event.CheckoutID)
		account = &candidate
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if conflict {
		return nil, "conflicting_account_identifiers", nil
	}
	if account == nil {
		return nil, "account_not_found", nil
	}
	return account, "", nil
}
