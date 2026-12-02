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
	var reader application.CheckoutReader
	var appURL *url.URL
	if cfg.Billing.Enabled() {
		appURL, _ = url.Parse(cfg.Server.AppURL) // Config.Load validates the origin when billing is enabled.
		client := infrastructure.NewDodoClient(cfg.Billing)
		provider, reader = client, client
	}
	accounts := infrastructure.NewAccounts(pool)
	store := infrastructure.NewWebhookStore(pool)
	checkout := application.NewService(accounts, provider, appURL, cfg.Billing.PlusProductID)
	webhook := application.NewWebhookService(store, cfg.Billing.PlusProductID, cfg.Billing.MonthlyCredits)
	sync := application.NewCheckoutSync(accounts, reader, store, cfg.Billing.PlusProductID, cfg.Billing.MonthlyCredits)
	return interfaces.NewHandler(checkout, interfaces.NewWebhookHandler(webhook, cfg.Billing.WebhookKey), sync)
}
