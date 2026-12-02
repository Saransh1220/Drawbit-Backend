package billing

import (
	"net/url"

	"github.com/drawbit/backend/internal/modules/billing/application"
	"github.com/drawbit/backend/internal/modules/billing/infrastructure"
	"github.com/drawbit/backend/internal/modules/billing/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewModule(pool *pgxpool.Pool, cfg *config.Config) *interfaces.Handler {
	var provider application.Provider
	var appURL *url.URL
	if cfg.Billing.Enabled() {
		appURL, _ = url.Parse(cfg.Server.AppURL) // Config.Load validates the origin when billing is enabled.
		provider = infrastructure.NewDodoClient(cfg.Billing)
	}
	checkout := application.NewService(infrastructure.NewAccounts(pool), provider, appURL, cfg.Billing.PlusProductID)
	webhook := application.NewWebhookService(infrastructure.NewWebhookStore(pool), cfg.Billing.PlusProductID, cfg.Billing.MonthlyCredits)
	return interfaces.NewHandler(checkout, interfaces.NewWebhookHandler(webhook, cfg.Billing.WebhookKey))
}
