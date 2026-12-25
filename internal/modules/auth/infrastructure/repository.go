package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresUserRepository implements domain.UserRepository using PostgreSQL with pgxpool.
type PostgresUserRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresUserRepository(pool *pgxpool.Pool) *PostgresUserRepository {
	return &PostgresUserRepository{pool: pool}
}

const userColumns = `
	id, email, display_name, password_hash, avatar_url, is_anonymous, is_admin, 
	subscription_tier, subscription_status, dodo_customer_id, dodo_subscription_id, 
	dodo_product_id, dodo_checkout_session_id, cancel_at_period_end, current_period_end, 
	ai_credits_remaining, ai_credits_limit, ai_credits_reset_month, ai_credits_next_reset_at, ai_credits_cycle_anchor, ai_credits_updated_at, 
	ai_last_used_at, created_at, updated_at
`

func (r *PostgresUserRepository) scanUser(row pgx.Row) (*domain.User, error) {
	var u domain.User
	err := row.Scan(
		&u.ID, &u.Email, &u.DisplayName, &u.PasswordHash, &u.AvatarURL, &u.IsAnonymous, &u.IsAdmin,
		&u.SubscriptionTier, &u.SubscriptionStatus, &u.DodoCustomerID, &u.DodoSubscriptionID,
		&u.DodoProductID, &u.DodoCheckoutSessionID, &u.CancelAtPeriodEnd, &u.CurrentPeriodEnd,
		&u.AICreditsRemaining, &u.AICreditsLimit, &u.AICreditsResetMonth, &u.AICreditsNextResetAt, &u.AICreditsCycleAnchor, &u.AICreditsUpdatedAt,
		&u.AILastUsedAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan user error: %w", err)
	}
	return &u, nil
}

func (r *PostgresUserRepository) FindByID(ctx context.Context, id string) (*domain.User, error) {
	query := fmt.Sprintf(`SELECT %s FROM users WHERE id = $1`, userColumns)
	row := r.pool.QueryRow(ctx, query, id)
	return r.scanUser(row)
}

func (r *PostgresUserRepository) FindByEmail(ctx context.Context, email string) (*domain.User, error) {
	query := fmt.Sprintf(`SELECT %s FROM users WHERE email = $1`, userColumns)
	row := r.pool.QueryRow(ctx, query, email)
	return r.scanUser(row)
}

func (r *PostgresUserRepository) Create(ctx context.Context, u *domain.User) error {
	query := `
		INSERT INTO users (
			id, email, display_name, password_hash, avatar_url, is_anonymous, is_admin,
			subscription_tier, subscription_status, dodo_customer_id, dodo_subscription_id,
			dodo_product_id, dodo_checkout_session_id, cancel_at_period_end, current_period_end,
			ai_credits_remaining, ai_credits_limit, ai_credits_reset_month, ai_credits_updated_at,
			ai_last_used_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22
		)
	`
	_, err := r.pool.Exec(ctx, query,
		u.ID, u.Email, u.DisplayName, u.PasswordHash, u.AvatarURL, u.IsAnonymous, u.IsAdmin,
		u.SubscriptionTier, u.SubscriptionStatus, u.DodoCustomerID, u.DodoSubscriptionID,
		u.DodoProductID, u.DodoCheckoutSessionID, u.CancelAtPeriodEnd, u.CurrentPeriodEnd,
		u.AICreditsRemaining, u.AICreditsLimit, u.AICreditsResetMonth, u.AICreditsUpdatedAt,
		u.AILastUsedAt, u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create user query failed: %w", err)
	}
	return nil
}

func (r *PostgresUserRepository) Update(ctx context.Context, u *domain.User) error {
	query := `
		UPDATE users SET
			email = $2,
			display_name = $3,
			password_hash = $4,
			avatar_url = $5,
			is_anonymous = $6,
			is_admin = $7,
			subscription_tier = $8,
			subscription_status = $9,
			dodo_customer_id = $10,
			dodo_subscription_id = $11,
			dodo_product_id = $12,
			dodo_checkout_session_id = $13,
			cancel_at_period_end = $14,
			current_period_end = $15,
			ai_credits_remaining = $16,
			ai_credits_limit = $17,
			ai_credits_reset_month = $18,
			ai_credits_updated_at = $19,
			ai_last_used_at = $20,
			updated_at = $21
		WHERE id = $1
	`
	_, err := r.pool.Exec(ctx, query,
		u.ID, u.Email, u.DisplayName, u.PasswordHash, u.AvatarURL, u.IsAnonymous, u.IsAdmin,
		u.SubscriptionTier, u.SubscriptionStatus, u.DodoCustomerID, u.DodoSubscriptionID,
		u.DodoProductID, u.DodoCheckoutSessionID, u.CancelAtPeriodEnd, u.CurrentPeriodEnd,
		u.AICreditsRemaining, u.AICreditsLimit, u.AICreditsResetMonth, u.AICreditsUpdatedAt,
		u.AILastUsedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update user query failed: %w", err)
	}
	return nil
}

func (r *PostgresUserRepository) UpsertByEmail(ctx context.Context, u *domain.User) error {
	query := `
		INSERT INTO users (
			id, email, display_name, avatar_url, is_anonymous, is_admin,
			subscription_tier, subscription_status, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		)
		ON CONFLICT (email) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			avatar_url = EXCLUDED.avatar_url,
			is_anonymous = FALSE,
			updated_at = EXCLUDED.updated_at
	`
	_, err := r.pool.Exec(ctx, query,
		u.ID, u.Email, u.DisplayName, u.AvatarURL, u.IsAnonymous, u.IsAdmin,
		u.SubscriptionTier, u.SubscriptionStatus, u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert user query failed: %w", err)
	}
	return nil
}

// FindOrCreateGoogleUser keeps the Google subject stable even if the provider email changes.
func (r *PostgresUserRepository) FindOrCreateGoogleUser(ctx context.Context, profile *domain.User, subject string, allowLegacyMatch bool) (*domain.User, error) {
	findBySubject := func() (*domain.User, error) {
		query := fmt.Sprintf(`
			UPDATE users SET
				avatar_url = COALESCE(NULLIF(avatar_url, ''), NULLIF($2, ''), avatar_url),
				updated_at = CASE WHEN COALESCE(avatar_url, '') = '' AND NULLIF($2, '') IS NOT NULL
					THEN $3 ELSE updated_at END
			WHERE google_subject = $1
			RETURNING %s
		`, userColumns)
		return r.scanUser(r.pool.QueryRow(ctx, query, subject, profile.AvatarURL, profile.UpdatedAt))
	}
	if user, err := findBySubject(); user != nil || err != nil {
		return user, err
	}

	// The guarded conflict update binds only eligible legacy users. Password
	// accounts and users already bound to a different Google subject are left alone.
	query := fmt.Sprintf(`
		INSERT INTO users (
			id, email, display_name, avatar_url, subscription_tier, subscription_status,
			ai_credits_remaining, ai_credits_limit, created_at, updated_at, google_subject
		) VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (email) DO UPDATE SET
			google_subject = EXCLUDED.google_subject,
			avatar_url = COALESCE(NULLIF(users.avatar_url, ''), EXCLUDED.avatar_url, users.avatar_url),
			updated_at = EXCLUDED.updated_at
		WHERE users.google_subject = EXCLUDED.google_subject
			OR ($12 AND users.google_subject IS NULL AND users.password_hash IS NULL AND NOT users.is_anonymous)
		RETURNING %s
	`, userColumns)
	user, err := r.scanUser(r.pool.QueryRow(ctx, query,
		profile.ID, profile.Email, profile.DisplayName, profile.AvatarURL,
		profile.SubscriptionTier, profile.SubscriptionStatus, profile.AICreditsRemaining,
		profile.AICreditsLimit, profile.CreatedAt, profile.UpdatedAt, subject, allowLegacyMatch,
	))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_google_subject_key" {
		// A concurrent login may have inserted this subject with a different email.
		return findBySubject()
	}
	return user, err
}

// SetAdminByEmail updates is_admin for an existing non-anonymous user matching email (case-insensitive).
func (r *PostgresUserRepository) SetAdminByEmail(ctx context.Context, email string, isAdmin bool) (bool, bool, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return false, false, nil
	}
	var id string
	var isAnonymous bool
	err := r.pool.QueryRow(ctx, `
		SELECT id, is_anonymous FROM users
		WHERE LOWER(email) = $1
		ORDER BY is_anonymous ASC, created_at ASC
		LIMIT 1
	`, normalized).Scan(&id, &isAnonymous)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("lookup user for admin change: %w", err)
	}
	if isAnonymous {
		return true, true, nil
	}
	_, err = r.pool.Exec(ctx, `
		UPDATE users SET is_admin = $2, updated_at = now()
		WHERE id = $1 AND NOT is_anonymous
	`, id, isAdmin)
	if err != nil {
		return true, false, fmt.Errorf("update user admin flag: %w", err)
	}
	return true, false, nil
}

// ListAdmins returns all non-anonymous users with is_admin = true.
func (r *PostgresUserRepository) ListAdmins(ctx context.Context) ([]*domain.User, error) {
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`
		SELECT %s FROM users
		WHERE is_admin = TRUE AND NOT is_anonymous
		ORDER BY email ASC, created_at ASC
	`, userColumns))
	if err != nil {
		return nil, fmt.Errorf("list admin users: %w", err)
	}
	defer rows.Close()

	var admins []*domain.User
	for rows.Next() {
		u, err := r.scanUser(rows)
		if err != nil {
			return nil, err
		}
		admins = append(admins, u)
	}
	return admins, rows.Err()
}

// PostgresRefreshTokenRepository implements domain.RefreshTokenRepository using pgxpool.
type PostgresRefreshTokenRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresRefreshTokenRepository(pool *pgxpool.Pool) *PostgresRefreshTokenRepository {
	return &PostgresRefreshTokenRepository{pool: pool}
}

func (r *PostgresRefreshTokenRepository) Create(ctx context.Context, token *domain.RefreshToken) error {
	query := `
		INSERT INTO auth_refresh_tokens (id, user_id, token_hash, expires_at, revoked, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`
	_, err := r.pool.Exec(ctx, query,
		token.ID, token.UserID, token.TokenHash, token.ExpiresAt, token.Revoked, token.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("create refresh token error: %w", err)
	}
	return nil
}

func (r *PostgresRefreshTokenRepository) FindByTokenHash(ctx context.Context, tokenHash string) (*domain.RefreshToken, error) {
	query := `
		SELECT id, user_id, token_hash, expires_at, revoked, created_at
		FROM auth_refresh_tokens
		WHERE token_hash = $1
	`
	row := r.pool.QueryRow(ctx, query, tokenHash)

	var t domain.RefreshToken
	err := row.Scan(&t.ID, &t.UserID, &t.TokenHash, &t.ExpiresAt, &t.Revoked, &t.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("find refresh token error: %w", err)
	}
	return &t, nil
}

func (r *PostgresRefreshTokenRepository) Consume(ctx context.Context, id string) (bool, error) {
	result, err := r.pool.Exec(ctx, `UPDATE auth_refresh_tokens SET revoked=TRUE
		WHERE id=$1 AND revoked=FALSE AND expires_at>clock_timestamp()`, id)
	return result.RowsAffected() == 1, err
}

func (r *PostgresRefreshTokenRepository) Revoke(ctx context.Context, id string) error {
	query := `UPDATE auth_refresh_tokens SET revoked = TRUE WHERE id = $1`
	_, err := r.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("revoke refresh token error: %w", err)
	}
	return nil
}

func (r *PostgresRefreshTokenRepository) RevokeAllForUser(ctx context.Context, userID string) error {
	query := `UPDATE auth_refresh_tokens SET revoked = TRUE WHERE user_id = $1`
	_, err := r.pool.Exec(ctx, query, userID)
	if err != nil {
		return fmt.Errorf("revoke all refresh tokens error: %w", err)
	}
	return nil
}
