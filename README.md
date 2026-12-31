# Drawbit Backend

Clean modular monolith backend for **Drawbit** (formerly FluxDraw), written in Go, utilizing PostgreSQL, Redis, WebSockets, and Server-Sent Events (SSE) for progressive AI diagram generation.

## Architectural Highlights

- **Pattern**: Modular Monolith following Domain-Driven Design (DDD) principles.
- **Database**: PostgreSQL with `golang-migrate` SQL migrations.
- **Cache & Real-time PubSub**: Redis for session tracking, rate limiting, and multi-node WebSocket room broadcasting.
- **Real-time Engine**: WebSockets (`/ws/canvas/:id`) replacing Firestore 50ms polling for live cursors, live element drafting, and presence.
- **AI Generation**: Non-streaming OpenRouter JSON endpoint (`POST /api/v1/ai/generate`) with server-side entitlement checks, PostgreSQL idempotency/credit settlement, encrypted replay payloads, and Redis distributed rate/concurrency limiting. Progressive SSE streaming is deferred to a later phase.
- **Encryption**: AES-256-GCM server-side encryption at rest for canvas payloads.

## Project Structure

```
drawbit-backend/
├── cmd/
│   ├── server/                  # HTTP, WebSocket & SSE server entrypoint
│   ├── migrate/                 # Database migration CLI tool
│   ├── admin/                   # Admin entitlement CLI (grant/revoke/list)
│   └── catalog/                 # Architecture component pack CLI (validate/export/sync)
├── internal/
│   ├── gateway/                 # Routing, server lifecycle & global middlewares
│   │   └── middleware/          # Auth, CORS, Rate Limiting, Logging, Recovery
│   ├── modules/                 # Domain-Driven Modules
│   │   ├── auth/                # Google OAuth2, Guest sessions, JWTs
│   │   ├── canvas/              # Drawings, versions, notes, AES-256-GCM at rest
│   │   ├── workspace/           # Workspaces, folders, members, invites, activity
│   │   ├── collaboration/       # WebSockets room hub & Redis Pub/Sub presence/cursors
│   │   ├── billing/             # Dodo Payments checkout, portal, HMAC-SHA256 webhooks
│   │   ├── architecture/        # Versioned component catalog API & Git pack sync
│   │   ├── feedback/            # Feedback reports & S3 presigned uploads
│   │   └── ai/                  # OpenRouter adapter, validators, credit settlement, Redis limits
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

Subscribe to `subscription.active`, `subscription.renewed`, `subscription.updated`, `subscription.plan_changed`, `subscription.update_payment_method`, `subscription.paused`, `subscription.unpaused`, `subscription.on_hold`, `subscription.past_due`, `subscription.failed`, `subscription.cancelled`, and `subscription.expired`. Drawbit grants Plus for its configured product while active or trialing. `PLUS_AI_MONTHLY_CREDITS` defaults to 10. Monthly AI credits reset on the subscription's billing cycle (`next_billing_date`, stepped monthly without day drift for annual plans), with a UTC calendar-month fallback for legacy/manual Plus accounts. Repeated events, pause/unpause, and replacements within the same billing period preserve the remaining credits, and scheduled cancellations never receive lazy rollovers.

The webhook verifies the raw signed body and writes the subscription change and audit outcome atomically. Unmatched accounts receive a retryable response and stay in `dodo_webhook_events` for investigation. Review unresolved deliveries with the query below. Resolve the checkout or account association, then replay the original delivery from the Dodo dashboard. The audit log keeps subscription references and outcomes without retaining the raw billing payload.

```sql
SELECT event_id, subscription_id, user_id, reason, created_at, updated_at
FROM dodo_webhook_events
WHERE outcome = 'unresolved'
ORDER BY created_at;
```

## OpenRouter AI Generation

AI generation is disabled by default (`DRAWBIT_AI_ENABLED=false`). To enable it locally for canvas streaming and the JSON generation API:

```dotenv
DRAWBIT_AI_ENABLED=true
OPENROUTER_API_KEY=<your-local-openrouter-test-key>
OPENROUTER_MODEL=openrouter/free
OPENROUTER_JSON_MODE=json_schema
```

- Set `OPENROUTER_JSON_MODE=json_object` if a model endpoint does not support strict `json_schema` response formatting.
- Apply migration `000024_ai_generation_requests` before enabling AI.
- Encrypted replay payloads (5-minute TTL) use the existing `DRAWBIT_AT_REST_KEY_ID` / `DRAWBIT_AT_REST_KEY_B64` keyring when configured; minimal deduplication receipts stay for 24 hours.
- See [docs/AI_OPENROUTER_CONTRACT.md](docs/AI_OPENROUTER_CONTRACT.md) for the frozen HTTP contract, limits, error codes, lock order, and rollback procedure.

### Nib workflow settings

Canvas, Playground, Interview, and Debrief use the global chat provider and model by default.
Set the optional variables below to qualify or deploy a different route for one workflow.
Each route uses the credentials already configured for its selected provider.

| Workflow | Environment variable prefix |
| --- | --- |
| Canvas Nib | `AI_CANVAS` |
| Design Playground | `AI_PLAYGROUND` |
| Interview turns | `AI_INTERVIEW` |
| Interview debrief | `AI_DEBRIEF` |

Each prefix accepts `_PROVIDER` (`openrouter` or `groq`), `_MODEL`, `_MAX_TOKENS`, and `_TIMEOUT` (a Go duration such as `40s`).
For example, `AI_PLAYGROUND_MODEL` selects a Playground model on the configured default provider.
A provider override without a model uses that provider's global model. Canvas and Playground timeouts cover the provider call.
Interview and Debrief timeouts cover the entire model tool loop. The existing logs include the configured route and prompt version for model-backed turns.

Deploy the backend before FluxDraw when rolling out the structured Playground edit request. The backend still accepts the earlier prompt-based requests. Enable distinct Canvas and Playground providers after updating FluxDraw so the composer displays the correct provider. The Canvas composer has a 52-second client deadline.
For a paired checkout, set `DRAWBIT_PLAYGROUND_PROFILE_CONTRACT` in FluxDraw to the absolute path of `internal/modules/ai/domain/playground_profiles.json` and run `npm run test -- src/services/playground/profileContract.test.ts` to verify that the simulator agrees with the validator and prompt contract.

## Tests and coverage

Studio checkpoint pruning is disabled by default. For local testing with the matching
frontend and migration 000022 applied, set `DRAWBIT_STUDIO_PRUNING_ENABLED=true`.
Disable pruning on every old writer before a rolling upgrade, and enable it after
all backend processes run the recovery-capability check. A room with an unverified
or legacy admission retains its full available history until that admission leaves
or expires. Participants using an older frontend must update before joining a room
that already has a retained replay floor.
Only a host using a checkpoint-aware client can advance the retained history floor.
Each room retains the previous encrypted checkpoint, its ordered tail, and digests of
trimmed updates for idempotent retries. The retained tail is capped at 24 MiB or 16,384
updates, with a separate lifetime cap of 65,536 accepted updates. Disabling pruning
preserves recovery for existing compacted rooms. Let those rooms end or expire before
rolling back migration 000020 or switching to a backend that predates it.

- Run `go test -short ./...` for unit tests.
- Run `go run ./tools/coverage` or `make coverage-check` for the unit coverage gate. Open `coverage/unit/index.html`.
- Set `DRAWBIT_TEST_DATABASE_URL` to a separate migrated PostgreSQL test database. Run `go run ./cmd/migrate -db "<test database URL>" up` before the first run. Then run `go run ./tools/coverage -integration` or `make coverage-integration` for the combined unit and integration report at `coverage/integration/index.html`.

The statement coverage floors are 47% for unit tests and 74% with PostgreSQL integration tests. GitHub Actions also checks Go formatting, runs go vet, and builds the backend on each push and pull request. Use `-threshold` or `COVERAGE_THRESHOLD` with Make to try a higher floor. Both reports include the raw coverage profile, function breakdown, JSON summary, and JSON Lines test results. GitHub Actions enforces the floors and uploads each report.

## Canvas retention

Use the backend maintenance command to preview and optionally apply retention to
Go-managed, encrypted at-rest canvases in Personal and team workspaces. The
server does not run retention on a schedule. Autosave still updates the current
canvas, including its Markdown notes, independently of history cleanup.

| Scope | When a row is eligible | What stays |
| --- | --- | --- |
| `history` | An automatic checkpoint on an active canvas is older than 90 days or outside its 100 newest automatic checkpoints. | The newest automatic checkpoint, named versions, lifecycle checkpoints, the current canvas, and versions for canvases in trash. |
| `trash` | The canvas was soft-deleted more than 30 days ago. | Canvases with a named version, an unsupported version format or reason, an out-of-scope version, or any standalone legacy notes. These require a separate review. |

Configure `DRAWBIT_RETENTION_DATABASE_URL` for the intended database. The
command has no fallback to the server's environment file or database URL. To
review one batch of up to 100 candidates per scope, run:

```sh
go run ./cmd/canvas-retention -scope history
go run ./cmd/canvas-retention -scope trash
```

Each preview reports a candidate count, whether another batch is available, and
a confirmation value for a nonempty batch. It leaves the database unchanged.
When authorized to delete, take a recoverable database backup and use the
confirmation from the same target and scope:

```sh
go run ./cmd/canvas-retention -scope history -confirm "<history confirmation>"
go run ./cmd/canvas-retention -scope trash -confirm "<trash confirmation>"
```

If the reviewed rows changed or a canvas is busy, the batch aborts. Run a fresh
preview before every retry or subsequent batch. History cleanup permanently
removes each selected checkpoint and the notes snapshot it contains. If a
history page was open during cleanup, reopen it if its selected version or
pagination cursor was removed. Trash cleanup permanently removes the canvas and
its version history, including recovery checkpoints. Workspace audit entries
remain stored. Their visibility still follows the workspace activity access
rules, so entries that require the canvas to be present will become hidden.

## Canvas image storage

Apply migrations through 000018 and configure `R2_ENDPOINT`, `R2_BUCKET`, and the
two R2 credentials for private object storage. Use an HTTPS endpoint and grant
the service access to read, write, and delete objects in that bucket. The browser
uses authenticated Drawbit asset routes and receives the original image after
authorization and decryption. Existing images stored in PostgreSQL remain
readable. R2 receives authenticated ciphertext under a unique object key.

Canvas saves confirm image references against the canvas's committed asset rows.
The UI creates the initial scene first, uploads its files, and commits the full
scene as the next revision. The save indicator confirms that final revision.
The asset cleanup queue tracks uploads that never commit and objects from hard
deletes. Keep both the database and bucket backed up. The R2 down migrations
guard against removing references while R2-only images still exist.

Studio transports file bytes encrypted with the room key. The backend stores
these short-lived ciphertexts separately from workspace images, checks each
participant's grant, and removes the files on room end or expiration. Each room
supports up to 64 images and 24 MiB of ciphertext, with a 4 MiB image limit.

## Live Studio room admission

Opening a workspace canvas uses the canvas APIs. Share → Open Studio starts an
isolated, short-lived room in the editor. A draft room accepts the current
encrypted sketch without a saved canvas or an account. For a source-backed room,
the server checks the source revision, the host's Plus access, and workspace
ownership when applicable. Rooms expire four hours after creation and support
up to 12 active participant grants.

An allowed browser origin is required on every room request. The client
generates a v4 room UUID and separate random 32-byte link, guest, and draft-host
secrets, encoded as unpadded base64url. The draft-host secret stays in the host
tab. The invite URL fragment carries the link secret and browser-managed
encryption key. The client keeps the encryption key out of the API, logs, and
analytics. The sealed snapshot contains a 12-byte nonce, ciphertext, and a
16-byte tag, encoded as unpadded base64url. The server treats it as opaque.
The host editor filters unshared notes and linked note content before encryption.

| Method and path under `/api/v1/live-sessions` | Authorization and body |
| --- | --- |
| `POST /` | Host Bearer token and `roomId`, `canvasId`, `workspaceId` (or null), `expectedRevision`, `includesNotes`, `sealedSnapshot`, `linkSecret`. |
| `POST /draft` | `roomId`, `hostSecret`, `linkSecret`, `includesNotes`, and `sealedSnapshot`. Draft creation has a per-IP rate limit and an active-room limit. |
| `POST /{room}/rotate-link` | Host authority and `expectedGeneration`, `linkSecret`. The previous link stops admitting new participants. Existing grants remain valid until expiration, departure, or closure. |
| `DELETE /{room}` | Host authority. Ends the room and removes its snapshot and guest grants. |
| `POST /{room}/join` | `linkSecret`, `guestSecret`, `displayName`. Returns the participant and opaque room snapshot. |
| `POST /{room}/join/account` | Participant Bearer token, `linkSecret`, and `guestSecret`. Uses the account profile name. |
| `POST /{room}/admission/resume` | `Authorization: Room <guestSecret>`. Resume uses an existing unexpired grant. A linked source must still be available to the host. |
| `POST /{room}/admission/status` | The same Room credential, with admission metadata only. |
| `POST /{room}/participants` | Host authority. Returns active admissions without invite or guest secrets. |
| `DELETE /{room}/admission` | `Authorization: Room <guestSecret>`. Releases that guest grant. |

Host authority uses the host's Bearer token for source-backed rooms and
`Authorization: StudioHost <hostSecret>` for draft rooms.

The room browser opens a WebSocket at `/api/v1/live-sessions/{room}/socket`
using an allowed origin. Its first frame presents the guest grant and the last
applied sequence. The server checks admission at handshake, before committing
an update, before replay, and before relaying presence. The guest grant and
encryption key never go in the socket URL.

Each grant starts with up to 15 minutes of access. A live WebSocket that answers
a connection check renews it near expiry, including when the participant is idle.
Renewal never extends the room's four-hour lifetime or revives an expired grant.
HTTP status and resume requests do not renew disconnected participants.

Clients seed their Yjs documents from the same encrypted source snapshot.
Finished edits are sent as encrypted, idempotent updates with room-scoped IDs.
PostgreSQL assigns an ordered sequence for replay on join or reconnect.
Go processes use the existing Redis service to carry encrypted cursors and
in-progress drawing across servers. Processes serving the same room must share
PostgreSQL, Redis and the service signing configuration. Only active rooms
subscribe. Relay messages are authenticated, room-bound, time-limited and
never include admission secrets or room keys. Redis also signals that a
durable update is ready. Peers still read it from PostgreSQL. Local sockets
continue to share previews during an outage, and PostgreSQL polling keeps
durable edits available. Cross-process awareness recovers on the next heartbeat.

Signed-in tabs share one room-scoped roster identity while each tab keeps its
own admission and connection. Guests remain distinct even if their names
match. The 12-admission limit still counts each admitted tab. A missed leave
event expires from the roster, and a delayed leave affects only its connection.

A room can retain up to 16,384 updates or 24 MiB of encrypted
updates, with a 128 KiB limit per update. The server removes the log when
the host ends the room or the room expires.

Room edits stay inside Studio. Publishing the room result to the original
canvas or a new canvas is a separate operation.

For Redis integration tests, point `DRAWBIT_TEST_REDIS_URL` at a disposable
Redis instance in addition to the migrated PostgreSQL test database.

## Admin bootstrap and architecture component catalog

Never seed credentials in SQL migrations. To grant admin access to the first
real, non-anonymous account in an environment:

1. Register or sign in with that account first (e.g., via Google OAuth in production).
2. Either set `BOOTSTRAP_ADMIN_EMAIL=<email>` for one server restart (warns and skips
   if the account does not exist yet; refuses anonymous accounts) and unset it afterward,
   or run:

```sh
go run ./cmd/admin grant -email you@example.com
go run ./cmd/admin list
go run ./cmd/admin revoke -email you@example.com
```

Architecture icons live in `architecture_components` and immutable
`architecture_component_revisions` under `/api/v1/architecture/components`:

- `GET /architecture/components` (public, `ETag`; `?include=strokes`, `?includeDeprecated=true`)
- `GET /architecture/components/bundle?refs=redis-cache@1,postgresql@2` (public, max 64 refs)
- `GET /architecture/components/{slug}` and `/{slug}/revisions/{revision}` (public; revisions immutable)
- `POST /architecture/components`, `POST /{slug}/revisions`, `PATCH /{slug}` (admin Bearer JWT + live DB check)

Author built-in components locally in the app UI, then export them to Git and
sync idempotently into staging/production after `migrate up`:

```sh
go run ./cmd/catalog export -dir catalog/components
go run ./cmd/catalog validate -dir catalog/components
go run ./cmd/catalog sync -dir catalog/components
```

`sync` runs with `-strict=true` by default so CI/deploys fail if a checked-in
revision hash conflicts with an already-published database revision.
