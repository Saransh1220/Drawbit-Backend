# Drawbit Backend

Clean modular monolith backend for **Drawbit** (formerly FluxDraw), written in Go, utilizing PostgreSQL, Redis, WebSockets, and Server-Sent Events (SSE) for progressive AI diagram generation.

## Architectural Highlights

- **Pattern**: Modular Monolith following Domain-Driven Design (DDD) principles.
- **Database**: PostgreSQL with `golang-migrate` SQL migrations.
- **Cache & Real-time PubSub**: Redis for session tracking, rate limiting, and multi-node WebSocket room broadcasting.
- **Real-time Engine**: WebSockets (`/ws/canvas/:id`) replacing Firestore 50ms polling for live cursors, live element drafting, and presence.
- **AI Streaming**: Server-Sent Events (`/api/v1/ai/stream`) with progressive line-by-line diagram parsing so nodes and edges render on the canvas incrementally.
- **Encryption**: AES-256-GCM server-side encryption at rest for canvas payloads.

## Project Structure

```
drawbit-backend/
├── cmd/
│   ├── server/                  # HTTP, WebSocket & SSE server entrypoint
│   └── migrate/                 # Database migration CLI tool
├── internal/
│   ├── gateway/                 # Routing, server lifecycle & global middlewares
│   │   └── middleware/          # Auth, CORS, Rate Limiting, Logging, Recovery
│   ├── modules/                 # Domain-Driven Modules
│   │   ├── auth/                # Google OAuth2, Guest sessions, JWTs
│   │   ├── canvas/              # Drawings, versions, notes, AES-256-GCM at rest
│   │   ├── workspace/           # Workspaces, folders, members, invites, activity
│   │   ├── collaboration/       # WebSockets room hub & Redis Pub/Sub presence/cursors
│   │   ├── billing/             # Dodo Payments checkout, portal, HMAC-SHA256 webhooks
│   │   ├── feedback/            # Feedback reports & S3 presigned uploads
│   │   └── ai/                  # Gemini streaming client & progressive Mermaid chunker
│   └── shared/                  # Config, PostgreSQL, Redis, S3/MinIO, AES-256-GCM crypto
├── pkg/                         # Reusable packages (response envelopes, SSE writer, errors)
├── db/migrations/               # Up and Down SQL migration files
├── docker-compose.yml           # PostgreSQL, Redis, MinIO for local development
├── Makefile
└── README.md
```

## Quick Start

### 1. Start Supporting Services
```bash
make docker-up
```

### 2. Copy Environment Config
```bash
cp .env.example .env
```

For Google sign-in, set `GOOGLE_CLIENT_ID` and the frontend's `VITE_GOOGLE_CLIENT_ID` to the same Google OAuth web client ID. Add the frontend origin, including its port for local development, to the web client's authorized JavaScript origins. Production requires the client ID. Apply the database migrations before starting the server.

### 3. Run Migrations
```bash
make migrate-up
```

### 4. Run Server
```bash
make run
```

## Plus checkout and customer portal

Set `DODO_PAYMENTS_API_KEY` and `DODO_PLUS_PRODUCT_ID` together to enable billing. Use the ID of the Plus recurring product from the same Dodo mode as the API key. Leave both empty for local auth and canvas development without billing.

`DODO_PAYMENTS_ENVIRONMENT` defaults to `test_mode`. Use `live_mode` only with live credentials and an HTTPS frontend origin. `DODO_APP_BASE_URL` optionally overrides `APP_URL` for payment redirects. Set it to the frontend origin, such as `http://localhost:3001` in test mode.

The authenticated POST routes are `/api/v1/billing/checkout`, with optional JSON `{"returnPath":"/path"}`, and `/api/v1/billing/portal`. Checkout records the Dodo session and product IDs. Subscription state changes are handled by the Dodo webhook.

On checkout return, the signed-in client can POST `/api/v1/billing/sync` with optional `checkoutSessionId` and `subscriptionId` fields. Drawbit checks the account's stored checkout, fetches the associated Dodo payment and subscription, and can grant Plus for a confirmed purchase before its webhook arrives. Signed webhooks continue to handle lifecycle changes. The Dodo API key needs read access to Checkout Sessions, Payments and Subscriptions in the configured environment.

## Dodo subscription webhook

Configure the Dodo endpoint to POST to `https://<backend-origin>/api/v1/billing/webhook`. Set `DODO_PAYMENTS_WEBHOOK_KEY` to that endpoint’s signing secret in the backend environment and restart the API. The webhook signing secret is separate from the API key. Use separate endpoints, secrets and databases for Test Mode and Live Mode.

Subscribe to `subscription.active`, `subscription.renewed`, `subscription.updated`, `subscription.plan_changed`, `subscription.update_payment_method`, `subscription.paused`, `subscription.unpaused`, `subscription.on_hold`, `subscription.past_due`, `subscription.failed`, `subscription.cancelled`, and `subscription.expired`. Drawbit grants Plus for its configured product while active or trialing. `PLUS_AI_MONTHLY_CREDITS` defaults to 10. Repeated events and reactivation in the same UTC month preserve the remaining credits.

The webhook verifies the raw signed body and writes the subscription change and audit outcome atomically. Unmatched accounts receive a retryable response and stay in `dodo_webhook_events` for investigation. Review unresolved deliveries with the query below. Resolve the checkout or account association, then replay the original delivery from the Dodo dashboard. The audit log keeps subscription references and outcomes without retaining the raw billing payload.

```sql
SELECT event_id, subscription_id, user_id, reason, created_at, updated_at
FROM dodo_webhook_events
WHERE outcome = 'unresolved'
ORDER BY created_at;
```

## Tests and coverage

- Run `go test -short ./...` for unit tests.
- Run `go run ./tools/coverage` or `make coverage-check` for the unit coverage gate. Open `coverage/unit/index.html`.
- Set `DRAWBIT_TEST_DATABASE_URL` to a separate migrated PostgreSQL test database. Run `go run ./cmd/migrate -db "<test database URL>" up` before the first run. Then run `go run ./tools/coverage -integration` or `make coverage-integration` for the combined unit and integration report at `coverage/integration/index.html`.

The statement coverage floors are 47% for unit tests and 74% with PostgreSQL integration tests. GitHub Actions also checks Go formatting, runs go vet, and builds the backend on each push and pull request. Use `-threshold` or `COVERAGE_THRESHOLD` with Make to try a higher floor. Both reports include the raw coverage profile, function breakdown, JSON summary, and JSON Lines test results. GitHub Actions enforces the floors and uploads each report.
