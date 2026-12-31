package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	sharedCredits "github.com/drawbit/backend/internal/shared/credits"
	"github.com/drawbit/backend/internal/shared/crypto"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxReplayPlaintextBytes = 128 << 10

type PostgresStore struct {
	pool    *pgxpool.Pool
	keyring *crypto.Keyring
}

func NewPostgresStore(pool *pgxpool.Pool, keyring *crypto.Keyring) *PostgresStore {
	return &PostgresStore{pool: pool, keyring: keyring}
}

type lockedUser struct {
	isAnonymous       bool
	tier              authDomain.SubscriptionTier
	status            authDomain.SubscriptionStatus
	cancelAtPeriodEnd bool
	currentPeriodEnd  *time.Time
	remaining         int
	limit             int
	resetMonth        string
	nextResetAt       *time.Time
	periodEnd         *time.Time
	cycleAnchor       *time.Time
}

func (u lockedUser) hasExpiredCancellation(now time.Time) bool {
	return sharedCredits.IsCanceledPeriodExpired(u.cancelAtPeriodEnd, u.currentPeriodEnd, u.periodEnd, now)
}

func (u lockedUser) displayResetAt(now time.Time) time.Time {
	ts := sharedCredits.DisplayResetAt(u.nextResetAt, u.cycleAnchor, u.cancelAtPeriodEnd, now)
	if ts == nil {
		return time.Time{}
	}
	return *ts
}

func (u lockedUser) hasActivePlus() bool {
	return !u.isAnonymous &&
		u.tier == authDomain.TierPlus &&
		(u.status == authDomain.StatusActive || u.status == authDomain.StatusTrialing)
}

func replayAAD(userID, requestID string) []byte {
	return []byte(domain.ReplayAADPrefix + userID + ":" + requestID)
}

// lockUserAndRollover locks the user row FIRST (matching billing webhook_store.go lock order)
// and applies lazy billing-cycle rollover (or UTC calendar-month fallback for legacy/manual accounts).
func lockUserAndRollover(ctx context.Context, tx pgx.Tx, userID string, monthlyCredits int, now time.Time) (lockedUser, string, error) {
	month := now.UTC().Format("2006-01")
	var u lockedUser
	err := tx.QueryRow(ctx, `
		SELECT is_anonymous, subscription_tier, subscription_status, cancel_at_period_end, current_period_end,
		       ai_credits_remaining, ai_credits_limit, COALESCE(ai_credits_reset_month, ''),
		       ai_credits_next_reset_at, ai_credits_period_end, ai_credits_cycle_anchor
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, userID).Scan(
		&u.isAnonymous, &u.tier, &u.status, &u.cancelAtPeriodEnd, &u.currentPeriodEnd,
		&u.remaining, &u.limit, &u.resetMonth,
		&u.nextResetAt, &u.periodEnd, &u.cycleAnchor,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedUser{}, month, appErrors.NewUnauthorized("Account not found.")
	}
	if err != nil {
		return lockedUser{}, month, err
	}

	if !u.hasActivePlus() || u.hasExpiredCancellation(now) {
		return u, month, domain.ErrPlusRequired()
	}

	rolled, changed := sharedCredits.EvaluateLazyRollover(sharedCredits.LazyRolloverState{
		Remaining:         u.remaining,
		Limit:             u.limit,
		ResetMonth:        u.resetMonth,
		NextResetAt:       u.nextResetAt,
		PeriodEnd:         u.periodEnd,
		CycleAnchor:       u.cycleAnchor,
		CancelAtPeriodEnd: u.cancelAtPeriodEnd,
	}, monthlyCredits, now)
	u.remaining = rolled.Remaining
	u.limit = rolled.Limit
	u.resetMonth = rolled.ResetMonth
	u.nextResetAt = rolled.NextResetAt
	u.periodEnd = rolled.PeriodEnd
	u.cycleAnchor = rolled.CycleAnchor
	if changed {
		if _, err := tx.Exec(ctx, `
			UPDATE users
			SET ai_credits_remaining = $2,
			    ai_credits_limit = $3,
			    ai_credits_reset_month = $4,
			    ai_credits_next_reset_at = $5,
			    ai_credits_period_end = $6,
			    ai_credits_cycle_anchor = $7,
			    ai_credits_updated_at = $8,
			    updated_at = NOW()
			WHERE id = $1
		`, userID, u.remaining, u.limit, u.resetMonth, u.nextResetAt, u.periodEnd, u.cycleAnchor, now); err != nil {
			return lockedUser{}, month, err
		}
	}
	return u, month, nil
}

func (s *PostgresStore) Admit(
	ctx context.Context,
	userID string,
	req domain.GenerateRequest,
	fingerprint [32]byte,
	monthlyCredits int,
	now time.Time,
) (domain.AdmissionResult, error) {
	var result domain.AdmissionResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 1. Lock user row first (shared lock order across admission, finalization, and billing).
		u, month, err := lockUserAndRollover(ctx, tx, userID, monthlyCredits, now)
		if err != nil {
			return err
		}

		// Clean expired payloads opportunistically without touching valid receipts.
		_, _ = tx.Exec(ctx, `
			UPDATE ai_generation_requests
			SET payload_encrypted = NULL, payload_key_id = NULL, payload_expires_at = NULL, updated_at = $2
			WHERE user_id = $1 AND payload_encrypted IS NOT NULL AND payload_expires_at <= $2
		`, userID, now)

		// 2. Lock existing request record for (user_id, request_id) if present.
		var (
			existingFP     []byte
			state          string
			leaseExpiresAt time.Time
			keyID          *string
			payloadEnc     *string
			payloadExp     *time.Time
			expiresAt      time.Time
		)
		rowExists := true
		err = tx.QueryRow(ctx, `
			SELECT input_fingerprint, state, lease_expires_at,
			       payload_key_id, payload_encrypted, payload_expires_at, expires_at
			FROM ai_generation_requests
			WHERE user_id = $1 AND request_id = $2
			FOR UPDATE
		`, userID, req.RequestID).Scan(&existingFP, &state, &leaseExpiresAt, &keyID, &payloadEnc, &payloadExp, &expiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			rowExists = false
		} else if err != nil {
			return err
		}

		if rowExists && expiresAt.After(now) {
			if !bytes.Equal(existingFP, fingerprint[:]) {
				return domain.ErrRequestConflict()
			}
			switch state {
			case "pending":
				if leaseExpiresAt.After(now) {
					return domain.ErrRequestInProgress()
				}
				// Stale lease expired: fall through and re-admit cleanly.
			case "completed":
				if payloadEnc != nil && keyID != nil && payloadExp != nil && payloadExp.After(now) && s.keyring != nil {
					plaintext, openErr := s.keyring.Open(*keyID, *payloadEnc, replayAAD(userID, req.RequestID), maxReplayPlaintextBytes)
					if openErr == nil {
						var cached domain.GenerateResponse
						if json.Unmarshal(plaintext, &cached) == nil {
							result = domain.AdmissionResult{
								Outcome:        domain.AdmissionReplay,
								AdmissionMonth: month,
								Credits:        domain.CreditState{Remaining: u.remaining, Limit: u.limit, ResetAt: u.displayResetAt(now)},
								ReplayResponse: &cached,
							}
							return nil
						}
					}
				}
				return domain.ErrRequestExpiredReplay()
			case "failed":
				// Explicit retry after confirmed terminal failure with same ID is rejected
				// only if input changed (checked above); wait—re-admit same ID? Plan says:
				// "An uncertain transport outcome reuses the original ID. An explicit retry
				// after confirmed terminal failure uses a new ID." Still, allowing clean
				// re-admission on a failed non-charged row prevents stuck uncertain retries.
			}
		}

		// Reserve capacity considering all OTHER active pending operations for this user.
		var pendingCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM ai_generation_requests
			WHERE user_id = $1
			  AND request_id <> $2
			  AND state = 'pending'
			  AND lease_expires_at > $3
		`, userID, req.RequestID, now).Scan(&pendingCount); err != nil {
			return err
		}
		if u.remaining-pendingCount <= 0 {
			return domain.ErrCreditsExhausted(u.limit, u.displayResetAt(now))
		}

		leaseExp := now.Add(domain.PendingLeaseTTL)
		receiptExp := now.Add(domain.ReceiptRetentionTTL)
		if rowExists {
			_, err = tx.Exec(ctx, `
				UPDATE ai_generation_requests
				SET mode = $3,
				    input_fingerprint = $4,
				    state = 'pending',
				    admission_month = $5,
				    lease_expires_at = $6,
				    payload_key_id = NULL,
				    payload_encrypted = NULL,
				    payload_expires_at = NULL,
				    error_code = NULL,
				    expires_at = $7,
				    updated_at = $8
				WHERE user_id = $1 AND request_id = $2
			`, userID, req.RequestID, string(req.Mode), fingerprint[:], month, leaseExp, receiptExp, now)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO ai_generation_requests
					(user_id, request_id, mode, input_fingerprint, state, admission_month, lease_expires_at, expires_at, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'pending', $5, $6, $7, $8, $8)
			`, userID, req.RequestID, string(req.Mode), fingerprint[:], month, leaseExp, receiptExp, now)
		}
		if err != nil {
			return err
		}

		result = domain.AdmissionResult{
			Outcome:        domain.AdmissionGranted,
			AdmissionMonth: month,
			Credits:        domain.CreditState{Remaining: u.remaining, Limit: u.limit, ResetAt: u.displayResetAt(now)},
		}
		return nil
	})
	return result, err
}

func (s *PostgresStore) Complete(
	ctx context.Context,
	userID, requestID, admissionMonth string,
	monthlyCredits int,
	response domain.GenerateResponse,
	now time.Time,
) (domain.CreditState, error) {
	var credits domain.CreditState
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 1. Lock user row FIRST (shared lock order).
		var u lockedUser
		err := tx.QueryRow(ctx, `
			SELECT is_anonymous, subscription_tier, subscription_status, cancel_at_period_end, current_period_end,
			       ai_credits_remaining, ai_credits_limit, COALESCE(ai_credits_reset_month, ''),
			       ai_credits_next_reset_at, ai_credits_period_end, ai_credits_cycle_anchor
			FROM users
			WHERE id = $1
			FOR UPDATE
		`, userID).Scan(
			&u.isAnonymous, &u.tier, &u.status, &u.cancelAtPeriodEnd, &u.currentPeriodEnd,
			&u.remaining, &u.limit, &u.resetMonth,
			&u.nextResetAt, &u.periodEnd, &u.cycleAnchor,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return appErrors.NewUnauthorized("Account not found.")
		}
		if err != nil {
			return err
		}

		// 2. Lock operation row.
		var (
			state          string
			storedMonth    string
			leaseExpiresAt time.Time
		)
		err = tx.QueryRow(ctx, `
			SELECT state, admission_month, lease_expires_at
			FROM ai_generation_requests
			WHERE user_id = $1 AND request_id = $2
			FOR UPDATE
		`, userID, requestID).Scan(&state, &storedMonth, &leaseExpiresAt)
		if err != nil {
			return domain.ErrRequestInProgress()
		}
		if state != "pending" || !leaseExpiresAt.After(now) {
			return domain.ErrTimeout()
		}

		nowMonth := now.UTC().Format("2006-01")
		rolledSinceAdmit := storedMonth != admissionMonth || storedMonth != nowMonth
		if u.nextResetAt != nil && !u.nextResetAt.IsZero() {
			// For billing-cycle accounts, ai_credits_reset_month legitimately stays on the
			// grant month until ai_credits_next_reset_at passes; guard against crossing that boundary.
			rolledSinceAdmit = rolledSinceAdmit || !u.nextResetAt.UTC().After(now)
		} else {
			rolledSinceAdmit = rolledSinceAdmit || u.resetMonth != nowMonth
		}
		if rolledSinceAdmit {
			_, _ = tx.Exec(ctx, `
				UPDATE ai_generation_requests
				SET state = 'failed', error_code = $3, updated_at = $4
				WHERE user_id = $1 AND request_id = $2
			`, userID, requestID, domain.CodeTimeout, now)
			return domain.ErrTimeout()
		}
		if !u.hasActivePlus() || u.hasExpiredCancellation(now) {
			_, _ = tx.Exec(ctx, `
				UPDATE ai_generation_requests
				SET state = 'failed', error_code = $3, updated_at = $4
				WHERE user_id = $1 AND request_id = $2
			`, userID, requestID, domain.CodePlusRequired, now)
			return domain.ErrPlusRequired()
		}
		if u.remaining <= 0 {
			limit := u.limit
			if limit == 0 {
				limit = monthlyCredits
			}
			_, _ = tx.Exec(ctx, `
				UPDATE ai_generation_requests
				SET state = 'failed', error_code = $3, updated_at = $4
				WHERE user_id = $1 AND request_id = $2
			`, userID, requestID, domain.CodeCreditsExhausted, now)
			return domain.ErrCreditsExhausted(limit, u.displayResetAt(now))
		}

		newRemaining := u.remaining - 1
		limit := u.limit
		if limit == 0 {
			limit = monthlyCredits
		}
		if _, err := tx.Exec(ctx, `
			UPDATE users
			SET ai_credits_remaining = $2,
			    ai_credits_updated_at = $3,
			    ai_last_used_at = $3,
			    updated_at = NOW()
			WHERE id = $1
		`, userID, newRemaining, now); err != nil {
			return err
		}

		var keyID *string
		var payloadEnc *string
		var payloadExp *time.Time
		if s.keyring != nil && !response.MetadataOnly {
			plain, marshalErr := json.Marshal(response)
			if marshalErr == nil && len(plain) <= maxReplayPlaintextBytes {
				if sealed, sealErr := s.keyring.Seal(replayAAD(userID, requestID), plain); sealErr == nil {
					id := s.keyring.ActiveID()
					exp := now.Add(domain.ReplayPayloadTTL)
					keyID = &id
					payloadEnc = &sealed
					payloadExp = &exp
				}
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE ai_generation_requests
			SET state = 'completed',
			    payload_key_id = $3,
			    payload_encrypted = $4,
			    payload_expires_at = $5,
			    error_code = NULL,
			    expires_at = $6,
			    updated_at = $7
			WHERE user_id = $1 AND request_id = $2
		`, userID, requestID, keyID, payloadEnc, payloadExp, now.Add(domain.ReceiptRetentionTTL), now); err != nil {
			return err
		}

		credits = domain.CreditState{Remaining: newRemaining, Limit: limit, ResetAt: u.displayResetAt(now)}
		return nil
	})
	return credits, err
}

func (s *PostgresStore) Fail(ctx context.Context, userID, requestID, errorCode string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ai_generation_requests
		SET state = 'failed',
		    error_code = $3,
		    payload_key_id = NULL,
		    payload_encrypted = NULL,
		    payload_expires_at = NULL,
		    updated_at = $4
		WHERE user_id = $1 AND request_id = $2 AND state = 'pending'
	`, userID, requestID, errorCode, now)
	return err
}

// PurgeExpired removes expired replay payloads and expired receipt rows.
func (s *PostgresStore) PurgeExpired(ctx context.Context, now time.Time) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE ai_generation_requests
		SET payload_key_id = NULL, payload_encrypted = NULL, payload_expires_at = NULL, updated_at = $1
		WHERE payload_encrypted IS NOT NULL AND payload_expires_at <= $1
	`, now); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM ai_generation_requests WHERE expires_at <= $1`, now)
	return err
}

// AdmitInTx reserves one AI credit slot and records/checks idempotency inside the caller's transaction.
// It locks the user row FIRST to preserve the shared lock order across admission, finalization, and billing.
func (s *PostgresStore) AdmitInTx(
	ctx context.Context,
	tx pgx.Tx,
	userID, requestID string,
	mode domain.Mode,
	fingerprint [32]byte,
	monthlyCredits int,
	now time.Time,
) (domain.AdmissionResult, error) {
	u, month, err := lockUserAndRollover(ctx, tx, userID, monthlyCredits, now)
	if err != nil {
		return domain.AdmissionResult{}, err
	}

	var (
		existingFP     []byte
		state          string
		leaseExpiresAt time.Time
		expiresAt      time.Time
	)
	rowExists := true
	err = tx.QueryRow(ctx, `
		SELECT input_fingerprint, state, lease_expires_at, expires_at
		FROM ai_generation_requests
		WHERE user_id = $1 AND request_id = $2
		FOR UPDATE
	`, userID, requestID).Scan(&existingFP, &state, &leaseExpiresAt, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		rowExists = false
	} else if err != nil {
		return domain.AdmissionResult{}, err
	}

	if rowExists && expiresAt.After(now) {
		if !bytes.Equal(existingFP, fingerprint[:]) {
			return domain.AdmissionResult{}, domain.ErrRequestConflict()
		}
		switch state {
		case "pending":
			if leaseExpiresAt.After(now) {
				return domain.AdmissionResult{}, domain.ErrRequestInProgress()
			}
		case "completed":
			return domain.AdmissionResult{
				Outcome:        domain.AdmissionReplay,
				AdmissionMonth: month,
				Credits:        domain.CreditState{Remaining: u.remaining, Limit: u.limit, ResetAt: u.displayResetAt(now)},
			}, nil
		case "failed":
			// Allow clean re-admission if caller retries an uncharged failed row.
		}
	}

	var pendingCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ai_generation_requests
		WHERE user_id = $1
		  AND request_id <> $2
		  AND state = 'pending'
		  AND lease_expires_at > $3
	`, userID, requestID, now).Scan(&pendingCount); err != nil {
		return domain.AdmissionResult{}, err
	}
	if u.remaining-pendingCount <= 0 {
		return domain.AdmissionResult{}, domain.ErrCreditsExhausted(u.limit, u.displayResetAt(now))
	}

	leaseExp := now.Add(domain.PendingLeaseTTL)
	receiptExp := now.Add(domain.ReceiptRetentionTTL)
	if rowExists {
		_, err = tx.Exec(ctx, `
			UPDATE ai_generation_requests
			SET mode = $3,
			    input_fingerprint = $4,
			    state = 'pending',
			    admission_month = $5,
			    lease_expires_at = $6,
			    payload_key_id = NULL,
			    payload_encrypted = NULL,
			    payload_expires_at = NULL,
			    error_code = NULL,
			    expires_at = $7,
			    updated_at = $8
			WHERE user_id = $1 AND request_id = $2
		`, userID, requestID, string(mode), fingerprint[:], month, leaseExp, receiptExp, now)
	} else {
		_, err = tx.Exec(ctx, `
			INSERT INTO ai_generation_requests
				(user_id, request_id, mode, input_fingerprint, state, admission_month, lease_expires_at, expires_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'pending', $5, $6, $7, $8, $8)
		`, userID, requestID, string(mode), fingerprint[:], month, leaseExp, receiptExp, now)
	}
	if err != nil {
		return domain.AdmissionResult{}, err
	}

	return domain.AdmissionResult{
		Outcome:        domain.AdmissionGranted,
		AdmissionMonth: month,
		Credits:        domain.CreditState{Remaining: u.remaining, Limit: u.limit, ResetAt: u.displayResetAt(now)},
	}, nil
}

// CompleteInTx debits 1 AI credit and completes the admission receipt inside the caller's transaction.
// The caller MUST lock the user row first (or call CompleteInTx before locking feature rows).
func (s *PostgresStore) CompleteInTx(
	ctx context.Context,
	tx pgx.Tx,
	userID, requestID, admissionMonth string,
	monthlyCredits int,
	now time.Time,
) (domain.CreditState, error) {
	var u lockedUser
	err := tx.QueryRow(ctx, `
		SELECT is_anonymous, subscription_tier, subscription_status, cancel_at_period_end, current_period_end,
		       ai_credits_remaining, ai_credits_limit, COALESCE(ai_credits_reset_month, ''),
		       ai_credits_next_reset_at, ai_credits_period_end, ai_credits_cycle_anchor
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, userID).Scan(
		&u.isAnonymous, &u.tier, &u.status, &u.cancelAtPeriodEnd, &u.currentPeriodEnd,
		&u.remaining, &u.limit, &u.resetMonth,
		&u.nextResetAt, &u.periodEnd, &u.cycleAnchor,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CreditState{}, appErrors.NewUnauthorized("Account not found.")
	}
	if err != nil {
		return domain.CreditState{}, err
	}

	var (
		state          string
		storedMonth    string
		leaseExpiresAt time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT state, admission_month, lease_expires_at
		FROM ai_generation_requests
		WHERE user_id = $1 AND request_id = $2
		FOR UPDATE
	`, userID, requestID).Scan(&state, &storedMonth, &leaseExpiresAt)
	if err != nil {
		return domain.CreditState{}, domain.ErrRequestInProgress()
	}
	if state != "pending" || !leaseExpiresAt.After(now) {
		return domain.CreditState{}, domain.ErrTimeout()
	}

	nowMonth := now.UTC().Format("2006-01")
	rolledSinceAdmit := storedMonth != admissionMonth || storedMonth != nowMonth
	if u.nextResetAt != nil && !u.nextResetAt.IsZero() {
		rolledSinceAdmit = rolledSinceAdmit || !u.nextResetAt.UTC().After(now)
	} else {
		rolledSinceAdmit = rolledSinceAdmit || u.resetMonth != nowMonth
	}
	if rolledSinceAdmit {
		return domain.CreditState{}, domain.ErrTimeout()
	}
	if !u.hasActivePlus() || u.hasExpiredCancellation(now) {
		return domain.CreditState{}, domain.ErrPlusRequired()
	}
	if u.remaining <= 0 {
		limit := u.limit
		if limit == 0 {
			limit = monthlyCredits
		}
		return domain.CreditState{}, domain.ErrCreditsExhausted(limit, u.displayResetAt(now))
	}

	newRemaining := u.remaining - 1
	limit := u.limit
	if limit == 0 {
		limit = monthlyCredits
	}
	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET ai_credits_remaining = $2,
		    ai_credits_updated_at = $3,
		    ai_last_used_at = $3,
		    updated_at = NOW()
		WHERE id = $1
	`, userID, newRemaining, now); err != nil {
		return domain.CreditState{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ai_generation_requests
		SET state = 'completed',
		    error_code = NULL,
		    expires_at = $3,
		    updated_at = $4
		WHERE user_id = $1 AND request_id = $2
	`, userID, requestID, now.Add(domain.ReceiptRetentionTTL), now); err != nil {
		return domain.CreditState{}, err
	}
	return domain.CreditState{Remaining: newRemaining, Limit: limit, ResetAt: u.displayResetAt(now)}, nil
}

// FailInTx marks a pending AI admission receipt as failed inside the caller's transaction.
func (s *PostgresStore) FailInTx(ctx context.Context, tx pgx.Tx, userID, requestID, errorCode string, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE ai_generation_requests
		SET state = 'failed',
		    error_code = $3,
		    payload_key_id = NULL,
		    payload_encrypted = NULL,
		    payload_expires_at = NULL,
		    updated_at = $4
		WHERE user_id = $1 AND request_id = $2 AND state = 'pending'
	`, userID, requestID, errorCode, now)
	return err
}

// HasActivePlus performs a read-only entitlement check without locking the user
// row or mutating AI credit rollover state (used by free-tier STT transcription).
func (s *PostgresStore) HasActivePlus(ctx context.Context, userID string) (bool, error) {
	var u lockedUser
	err := s.pool.QueryRow(ctx, `
		SELECT is_anonymous, subscription_tier, subscription_status, cancel_at_period_end,
		       current_period_end, ai_credits_period_end
		FROM users
		WHERE id = $1
	`, userID).Scan(&u.isAnonymous, &u.tier, &u.status, &u.cancelAtPeriodEnd, &u.currentPeriodEnd, &u.periodEnd)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, appErrors.NewUnauthorized("Account not found.")
	}
	if err != nil {
		return false, err
	}
	return u.hasActivePlus() && !u.hasExpiredCancellation(time.Now().UTC()), nil
}
