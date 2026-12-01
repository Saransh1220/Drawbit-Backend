package infrastructure

import (
	"context"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	authpostgres "github.com/drawbit/backend/internal/modules/auth/infrastructure"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Accounts struct {
	pool  *pgxpool.Pool
	users *authpostgres.PostgresUserRepository
}

func NewAccounts(pool *pgxpool.Pool) *Accounts {
	return &Accounts{pool: pool, users: authpostgres.NewPostgresUserRepository(pool)}
}

func (a *Accounts) FindByID(ctx context.Context, id string) (*auth.User, error) {
	return a.users.FindByID(ctx, id)
}

func (a *Accounts) RecordCheckout(ctx context.Context, userID string, previousSessionID *string, sessionID, productID string) (bool, error) {
	// Publish only the link whose checkout reference was stored. Another checkout
	// or a concurrent activation may have superseded the account snapshot.
	result, err := a.pool.Exec(ctx, `
		UPDATE users
		SET dodo_checkout_session_id = $3, dodo_product_id = $4, updated_at = NOW()
		WHERE id = $1 AND dodo_checkout_session_id IS NOT DISTINCT FROM $2
			AND NOT is_anonymous
			AND NOT (subscription_tier = $5 AND subscription_status IN ($6, $7))
	`, userID, previousSessionID, sessionID, productID, auth.TierPlus, auth.StatusActive, auth.StatusTrialing)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() == 1, nil
}
