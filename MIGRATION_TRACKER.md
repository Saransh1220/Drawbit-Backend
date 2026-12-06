# Drawbit Production Migration Tracker: Firebase to Go Backend

This document tracks the end-to-end production software development life cycle (SDLC) for migrating **Drawbit** from Firebase (Firestore, Cloud Functions, Firebase Auth, Storage) to a high-performance **custom Go backend** (Go 1.24+, PostgreSQL, Redis, WebSockets, Cloudflare R2).

---

## Migration Dashboard

| Phase | Description | Status | Remaining work |
| :--- | :--- | :--- | :--- |
| **Phase 0** | Architecture, Decoupling & Scaffolding | **Complete** | Closed foundational migration work |
| **Phase 1** | Core Foundation & Infrastructure | **Implemented** | Production operations tracked in Phase 9 |
| **Phase 2** | Authentication & User Management | **Implemented** | Verify provider configuration and sign-in flows in staging |
| **Phase 3** | Canvas & Drawing Lifecycle | **Personal verified locally** | Retention, local scale validation, and team canvas scope |
| **Phase 4** | Workspaces, Folders & Team RBAC | **Open** | Server routes and RBAC, team canvas placement, frontend integration |
| **Phase 5** | Real-time Collaboration | **Open** | Authenticated sharing, WebSockets, presence, and multi-user synchronization |
| **Phase 6** | AI Diagram Streaming | **Open** | Go streaming routes, entitlements and credits, frontend integration |
| **Phase 7** | Billing, Webhooks & Entitlements | **Dodo implemented** | Environment and end-to-end provider acceptance |
| **Phase 8** | Feedback & Admin Operations | **Open** | API and object storage integration, server-side admin review |
| **Phase 9** | Production Hardening, CI/CD & Deploy | **Partial** | Existing health probes, plus deployment, monitoring, backups, and load testing still to complete |

The deployed Drawbit app still uses Firebase. The Go backend migration is being built and tested locally at `http://localhost:3001`. Hosted deployment and remote acceptance are outside the current scope.

---

## Detailed SDLC Milestones & Checklist

### Phase 0: Architecture, Decoupling & Scaffolding (COMPLETED)
- [x] **0.1** Complete subsystem audit of Firebase usage in `fluxDraw-v2`.
- [x] **0.2** Design relational database schema (`users`, `workspaces`, `folders`, `workspace_members`, `workspace_invites`, `drawings`, `drawing_versions`, `workspace_activity`, `feedback_submissions`, `billing_events`).
- [x] **0.3** Document all feature guards in `docs/PAID_FEATURE_GUARDS.md`.
- [x] **0.4** Create Go backend DDD project scaffolding (`github.com/drawbit/backend`).
- [x] **0.5** Create SQL migration scripts (`000001_initial_schema.up.sql`, `000001_initial_schema.down.sql`).
- [x] **0.6** Remove all Firebase packages, rules, and functions from frontend on branch `feat/migrate-to-go-backend`.
- [x] **0.7** Implement frontend `localStorage` fallbacks and unlock all feature guards for local testing.
- [x] **0.8** Verify frontend clean build (`tsc --noEmit` and `vite build` 0 errors).

---

### Phase 1: Core Foundation & Infrastructure (COMPLETED)
*Goal: Build the bedrock runtime of the Go backend so any domain module can run with production-grade config, database pooling, logging, and error handling.*

- [x] **1.1 Configuration Management** (`internal/shared/config`)
  - [x] Strict environment parsing with type validation and fallbacks.
  - [x] Safe fallbacks for local `.env` and production environment variables.
  - [x] Support for server, db, redis, auth, storage, billing, ai, and cors configs.
- [x] **1.2 PostgreSQL Connection Pooling** (`internal/shared/database`)
  - [x] Initialize `pgxpool.Pool` with production tuning (max connections, idle timeout, max lifetime).
  - [x] Automatic connection health check and ping on startup.
- [x] **1.3 Redis Connection & Pub/Sub Client** (`internal/shared/redis`)
  - [x] Setup `go-redis/v9` client with connection pool.
  - [x] Redis ping on startup with timeout handling.
- [x] **1.4 HTTP Router & Production Middleware Stack** (`internal/gateway`)
  - [x] Standard HTTP router (`chi/v5`).
  - [x] Middleware: `RequestID` injection.
  - [x] Middleware: `StructuredLogger` using Go `log/slog`.
  - [x] Middleware: `Recoverer` (panics gracefully converted to 500 JSON responses).
  - [x] Middleware: `CORS` (configurable origins, credentials, headers, methods).
  - [x] Middleware: `RateLimiter` (IP token-bucket rate limiter).
- [x] **1.5 Database Migration CLI** (`cmd/migrate`)
  - [x] Standalone CLI with `up`, `down`, `version`, `force`, `drop`.
- [x] **1.6 Shared Response & Error Standards** (`pkg/response`, `pkg/errors`)
  - [x] Standardized JSON payload: `{ "success": true, "data": ..., "error": null }`.
  - [x] Structured domain errors with codes, HTTP status mapping, and human-readable messages.

---

### Phase 2 — Authentication and user management
*Goal: Replace Firebase Auth with secure, self-hosted JWT authentication supporting Google OAuth2 and Guest/Anonymous users.*

- [x] **2.1 User Repository & Domain Models** (`internal/modules/auth`)
  - [x] Postgres queries for `FindByID`, `FindByEmail`, `Create`, `Update`, `UpsertByEmail`.
  - [x] Full mapping of all 21 columns from `users` table.
- [x] **2.2 Google OAuth2 Token Verification Strategy** (`application/google_strategy.go`)
  - [x] Verifies Google OAuth2 ID tokens with Google's tokeninfo API.
  - [x] Automatic account creation and profile sync.
- [x] **2.3 Guest / Anonymous Session Strategy** (`application/guest_strategy.go`)
  - [x] Issues anonymous credentials without requiring email.
- [x] **2.4 Strategy Factory & Token Pair Management** (`application/strategy.go`, `application/token_service.go`)
  - [x] Strategy Pattern for interchangeable authentication providers.
  - [x] Factory Pattern resolving providers dynamically.
  - [x] Access Token (15 min, HS256 with custom claims).
  - [x] Refresh Token (30 days, stored hashed with SHA-256 in PostgreSQL).
  - [x] Refresh Token Rotation (old token immediately revoked on use, prevent reuse attacks).
  - [x] Endpoints `POST /api/v1/auth/refresh` and `POST /api/v1/auth/logout`.
- [x] **2.5 Authentication Middleware** (`internal/gateway/middleware/auth.go`)
  - [x] Extracts Bearer token, validates signature, verifies expiration.
  - [x] Injects user context (`UserID`, `UserEmail`, `UserTier`, `IsAdmin`, `IsAnonymous`) into request context.
- [x] **2.6 Unit & Integration Tests**
  - [x] Go auth suites cover the token service, strategy factory, and middleware. Frontend `src/auth.ts` uses the typed Go API client for authentication and session restoration.
- [ ] **2.7 Staging acceptance** for provider settings and email, Google, and guest sign-in.

---

### Phase 3 — Canvas and drawing lifecycle

**Status as of 4 December 2026:** Personal Plus is implemented and verified on the local app at `http://localhost:3001` with the Go API on port 8092. The local PostgreSQL schema reports migration `000007`, clean. The current implementation is local.

#### Implemented and verified locally

- [x] **3.1 Personal cloud CRUD and library.** Create, open, list, autosave, rename, and soft-delete private Personal canvases through `/api/v1/canvases`. The list supports cursor pagination, literal title search, and recent filtering. A server acknowledgement drives the “Saved to cloud” state. A fresh browser can load saved content.
- [x] **3.2 Revision safety and recovery.** Writes check the expected revision and use mutation IDs for safe retries. Conflicting edits can be reopened or saved as a separate canvas. Account-scoped device drafts stay separate from cloud scenes. The library menu provides access to the current device draft, older draft recovery, and Recently deleted. Restoring a deleted canvas recovers its original ID.
- [x] **3.3 Version storage and scheduling.** Live edits autosave promptly. The first changed save at least five minutes after the previous checkpoint records a new checkpoint during continuous editing. A pending change is checkpointed about one minute after editing stops, with a ten-second worker scan interval. The pending deadline is durable in PostgreSQL. Unchanged saves and replayed mutations leave it alone. Create, rename, delete, and restore have explicit checkpoints. A restore captures the preceding live scene, and a named checkpoint records the current scene without advancing its revision. Existing snapshots are retained.
- [x] **3.4 Full-page history and Markdown notes.** The editor and library History panel open the same read-only history view with paginated checkpoints, side-by-side comparison, overlay, separate Earlier and Current views, and a changes list for canvas properties and note content. The Notes view shows the saved and current text, including unchanged notes. Each snapshot stores elements and the complete notes payload, including Markdown and rich-text notes. Restore returns the saved title, drawing, and notes.
- [x] **3.5 Dashboard and editor sidebar.** Grid and list cards lazy-load the authorized saved scene and render an actual thumbnail from its drawing content. Cloud previews follow the saved revision and stay in browser memory. Empty canvases have a blank state. Older browser-only entries depend on an existing device thumbnail. The dashboard has working search, sorting of loaded entries, and a mobile sidebar that can open and close. Rename and Delete are in per-canvas menus. Refresh runs automatically, and Retry appears after a library error.
- [x] **3.6 Data and access controls.** The Go API validates the current database account entitlement and private Personal ownership. AES-256-GCM protects live scenes and snapshots at rest, responses use `Cache-Control: no-store`, and the scene size limit is 1,200,000 UTF-8 bytes. The forward migrations are `000005_canvas_persistence`, `000006_canvas_restore`, and `000007_canvas_checkpoint_schedule`.

**Evidence:** Frontend type checking and 73 Vitest tests passed. Go tests and vet passed, including a separate gateway run against migrated PostgreSQL. The gateway suite covered revision conflicts, ownership, concurrent checkpoint processing, Markdown retention, and restore. Chrome smoke tests at port 3001 covered save and reload, history and note comparison, restore and deleted-canvas recovery, grouping across a real idle interval, named checkpoints, thumbnails in a fresh browser context and after a save, and the redesigned menus and mobile navigation.

#### Local staging rehearsal on 4 December 2026

Ran Chrome at `http://localhost:3001` using two separate signed-in browser contexts and a separate non-owner account. The test browser routed API calls to a fresh Go process and a disposable PostgreSQL database with synthetic data and keys.

- [x] Created a drawing with a note, reopened it from a second browser context, and confirmed the non-owner could neither open it, list its checkpoints, nor delete it.
- [x] Forced a two-session revision conflict. The original retained the first browser's edit, and **Save as new** preserved the second browser's draft in a separate canvas.
- [x] Restarted the API while an idle checkpoint was pending. After the real idle deadline, exactly one checkpoint contained the latest note. Deleted and recovered the canvas in the UI with its original ID and notes.
- [x] Rehearsed migration `000006` to `000007` with saved records and disabled and re-enabled the feature flag. Rotated the active encryption key while retaining the previous reader key. Restored a PostgreSQL dump to another disposable database and read back the live scene and snapshots written under both keys.

All 73 frontend tests and type checking passed. The Go test suite passed with PostgreSQL integration enabled, and `go vet` passed. This rehearsal used local infrastructure. Deployed validation is deferred until hosting is in scope.

#### Remaining work

- [x] Document the hosted staging release, key inventory, acceptance, and feature-flag rollback sequence. See the [hosted staging rollout](docs/CANVAS_API.md#hosted-staging-rollout).
- **Future deployment, deferred.** When hosting is in scope, use the runbook to audit existing rows, verify keys and backups, and run hosted acceptance before enabling Go-backed canvas saving.
- [ ] Make the cross-account, browser reopen, save conflict, delete/recover, and checkpoint worker restart scenarios repeatable locally and in CI. The local browser smoke exercises used temporary accounts.
- [ ] Agree on version-history and trash retention, purge behavior, and the cost of keeping encrypted snapshots. Existing snapshots and deleted canvases can accumulate.
- [ ] Profile large libraries and busy checkpoint queues. Dashboard previews currently fetch a full saved scene per visible cloud card. Decide from measurements whether to add a private revision-keyed thumbnail endpoint. Larger scenes beyond the current size cap and any R2/cloud object storage design remain open.
- [ ] Extend cloud canvas placement, history, and previews to team workspaces and folders after Phase 4 establishes server-side access rules. Cloud sharing and share-mode encryption belong to the collaboration work. Browser draft recovery is available for individual drafts. Bulk browser imports and Firebase data import are outside the current rollout.

API contract: [Personal cloud canvas API](docs/CANVAS_API.md).

---

### Phase 4 — Workspaces, folders, and team access

See the [local workspace and folder permissions plan](docs/WORKSPACE_PERMISSIONS_PLAN.md).

The current workspace, folder, invite, and activity UI uses browser-backed storage. The Go gateway needs workspace routes, database-backed authorization, and frontend integration before team canvases can use cloud persistence.
*Goal: Replace Firestore workspace subcollections with high-performance SQL relational joins and strict role-based access control.*

- [ ] **4.1 Workspace CRUD** (`internal/modules/workspace`)
  - [ ] `POST /api/v1/workspaces`: Create workspace (auto-creates default "General" & "Private" folders).
  - [ ] `GET /api/v1/workspaces`: List workspaces where user is owner or active member.
  - [ ] `PATCH /api/v1/workspaces/{id}`: Update name, description, color.
- [ ] **4.2 Folders Engine**
  - [ ] `POST /api/v1/workspaces/{id}/folders`: Create folder (public or private visibility).
  - [ ] `GET /api/v1/workspaces/{id}/folders`: List folders with permissions applied.
  - [ ] `DELETE /api/v1/workspaces/{id}/folders/{folderId}`: Delete folder.
- [ ] **4.3 Team Members & Invites**
  - [ ] `POST /api/v1/workspaces/{id}/invites`: Send workspace invite via email token.
  - [ ] `POST /api/v1/invites/{token}/accept`: Accept invite and grant role.
  - [ ] `PATCH /api/v1/workspaces/{id}/members/{userId}`: Change role (owner, admin, member, viewer).
  - [ ] `DELETE /api/v1/workspaces/{id}/members/{userId}`: Remove member.
- [ ] **4.4 Activity Feed**
  - [ ] `GET /api/v1/workspaces/{id}/activity`: Paginated audit log of actions.
- [ ] **4.5 Frontend Wiring**
  - [ ] Connect `src/hooks/useWorkspaceCollab.ts` to backend workspace endpoints.

---

### Phase 5 — Real-time collaboration

Personal cloud canvas version conflicts are handled through optimistic revision checks. Shared rooms, presence, and simultaneous scene editing are separate work.
*Goal: Replace Firestore 50ms cursor polling with zero-database-cost WebSockets and in-memory Redis Pub/Sub broadcast.*

- [ ] **5.1 WebSocket Gateway & Upgrade Handler** (`internal/modules/collaboration`)
  - [ ] Authorize the canvas and establish an authenticated WebSocket handshake with short-lived connection credentials.
  - [ ] Connection pool management with heartbeat ping/pong.
- [ ] **5.2 In-Memory Room Hub**
  - [ ] Client registry, room join/leave lifecycle, channel-based non-blocking broadcasts.
- [ ] **5.3 Redis Pub/Sub Multi-Node Backplane**
  - [ ] Publish message to Redis channel `room:{drawingId}`.
  - [ ] Subscribe and fan-out across multiple Go server instances.
- [ ] **5.4 Transient Message Protocol**
  - [ ] `cursor:move`: X/Y coordinates + color + name (60fps, 0 DB writes).
  - [ ] `presence:join` & `presence:leave`: Real-time online participant avatars.
  - [ ] `note:cursor`: Note-taking co-presence.
  - [ ] `element:delta`: Real-time drawing stroke broadcast.
- [ ] **5.5 Frontend Wiring**
  - [ ] Implement typed WebSocket client in `fluxDraw-v2`.
  - [ ] Wire the live cursor, presence, and scene synchronization hooks to the new client.

---

### Phase 6 — AI diagram streaming

The Go gateway still needs the AI routes and the frontend needs the Go streaming integration.
*Goal: Implement low-latency Server-Sent Events (SSE) to render AI diagram nodes progressively on the canvas as tokens arrive.*

- [ ] **6.1 Gemini Go Client Integration** (`internal/modules/ai`)
  - [ ] Integrate official Google Gen AI SDK (`github.com/google/generative-ai-go`).
  - [ ] Setup streaming prompt pipelines (`GenerateContentStream`).
- [ ] **6.2 Progressive SSE Endpoint**
  - [ ] `POST /api/v1/ai/diagram/stream`: SSE response headers (`text/event-stream`).
  - [ ] Stream incremental tokens and parse completed Mermaid/element lines on the fly.
- [ ] **6.3 AI Entitlements & Rate Limiting**
  - [ ] Redis token bucket rate limiter: verify user tier and credit balance before invoking LLM.
  - [ ] Deduct user credit balance on completion.
- [ ] **6.4 Frontend Wiring**
  - [ ] Connect `useAIState.ts` to parse incoming SSE stream and progressively render on canvas.

---

### Phase 7 — Billing, webhooks, and entitlements

- [x] **7.1** Dodo checkout, customer portal, and checkout return synchronization via `/billing/checkout`, `/billing/portal`, and `/billing/sync`.
- [x] **7.2** Signature-verified Dodo webhooks, idempotent billing event processing, and subscription state stored in PostgreSQL.
- [x] **7.3** Frontend checkout and portal integration, return synchronization, and fresh account entitlement checks for Personal cloud canvases.
- [ ] **7.4** Verify configured Dodo checkout, portal, webhook delivery, entitlement changes and revocation, and return URLs end to end in staging and before production activation. Extend server-side guards as team and AI routes ship.

---

### Phase 8 — Feedback and admin operations

The feedback UI still stores submissions in the browser. The Go gateway needs feedback and admin routes, and the upload path needs an object storage integration.
*Goal: Migrate feedback submission and screenshot uploads from Firebase Storage to S3/R2.*

- [ ] **8.1 Presigned Screenshot Upload URL**
  - [ ] Endpoint `POST /api/v1/feedback/upload-url`: Returns presigned S3 upload URL.
- [ ] **8.2 Feedback Submission & Admin Review**
  - [ ] `POST /api/v1/feedback`: Save feedback record.
  - [ ] `GET /api/v1/admin/feedback`: Admin-only view of submissions.
- [ ] **8.3 Frontend Wiring**
  - [ ] Connect `src/services/feedback.ts` to Go endpoints.

---

### Phase 9: Production Hardening, CI/CD & Deployment
*Goal: Package into a rock-solid, production-grade Docker container ready for VPS/PaaS deployment.*

- [ ] **9.1 Multi-Stage Distroless Dockerfile**
  - [ ] Stage 1: Build Go binary.
  - [ ] Stage 2: Copy binary into minimal distroless/scratch container (~25MB total image size).
- [ ] **9.2 Observability & Health Checks**
  - [x] Existing `/health` liveness and `/ready` PostgreSQL and Redis readiness routes.
  - [ ] Wire the probes into the deployment and configure monitoring and alerts.
  - [ ] Prometheus metrics endpoint (`/metrics`).
- [ ] **9.3 Production Deployment Config**
  - [ ] `docker-compose.prod.yml` with Caddy (automatic HTTPS), Postgres, Redis, and Go app.
- [ ] **9.4 CI/CD and recovery drills**
  - [ ] Automate tests, migration checks, deploy and rollback, and database plus keyring backup/restore verification.
- [ ] **9.5 End-to-End Stress & Load Testing**
  - [ ] Run `k6` benchmark simulating 500 concurrent collaborative drawing sessions.
