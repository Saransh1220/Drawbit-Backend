# Drawbit Production Migration Tracker: Firebase to Go Backend

This document tracks the end-to-end production software development life cycle (SDLC) for migrating **Drawbit** from Firebase (Firestore, Cloud Functions, Firebase Auth, Storage) to a high-performance **custom Go backend** (Go 1.24+, PostgreSQL, Redis, WebSockets, Cloudflare R2).

---

## Migration Dashboard

| Phase | Description | Status | Progress | Target |
| :--- | :--- | :---: | :---: | :--- |
| **Phase 0** | Architecture, Decoupling & Scaffolding | **COMPLETED** | 100% | Frontend decoupled, backend scaffolded |
| **Phase 1** | Core Foundation & Infrastructure | **COMPLETED** | 100% | Config, DB Pool, Redis, Router, Migrations |
| **Phase 2** | Authentication & User Management | **COMPLETED** | 100% | JWT, Google OAuth2, Guest Mode, Auth Context |
| **Phase 3** | Canvas & Drawing Lifecycle Engine | **NEXT UP** | 0% | REST API, Postgres JSONB/Blob Storage, Versions |
| **Phase 4** | Workspaces, Folders & Team RBAC | **TODO** | 0% | Workspaces, Folders, Invites, Activity Log |
| **Phase 5** | High-Frequency Realtime Collaboration | **TODO** | 0% | WebSockets, Live Cursors, Presence, Redis Pub/Sub |
| **Phase 6** | Progressive AI Diagram Streaming | **TODO** | 0% | SSE Stream, Gemini 2.5/Pro, Token Bucket Limits |
| **Phase 7** | Billing, Webhooks & Entitlements | **TODO** | 0% | Dodo Payments/Stripe, HMAC Webhooks, Tier Guards |
| **Phase 8** | Feedback & Admin Operations | **TODO** | 0% | Presigned S3 screenshots, Admin Review Portal |
| **Phase 9** | Production Hardening, CI/CD & Deploy | **TODO** | 0% | Docker Distroless, Healthchecks, k6 Load Tests |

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

### Phase 2: Authentication & User Management Domain (COMPLETED)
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
  - [x] 100% pass on TokenService, StrategyFactory, and AuthMiddleware test suites.

---

### Phase 3: Canvas & Drawing Lifecycle Domain
*Goal: Replace Firestore drawing document operations with optimized relational queries, JSONB storage, and versioning snapshots.*

- [ ] **3.1 Canvas REST CRUD Endpoints** (`internal/modules/canvas`)
  - [ ] `POST /api/v1/canvases`: Create canvas (supports encrypted and rest payloads).
  - [ ] `GET /api/v1/canvases`: List user's canvases (paginated, with workspace & folder filtering).
  - [ ] `GET /api/v1/canvases/{id}`: Fetch single canvas metadata & elements payload.
  - [ ] `PUT /api/v1/canvases/{id}`: Debounced autosave update.
  - [ ] `PATCH /api/v1/canvases/{id}/rename`: Fast metadata-only rename.
  - [ ] `DELETE /api/v1/canvases/{id}`: Soft delete canvas.
- [ ] **3.2 Canvas Versioning Engine**
  - [ ] `POST /api/v1/canvases/{id}/versions`: Record snapshot (with reasons: autosave, restore, manual).
  - [ ] `GET /api/v1/canvases/{id}/versions`: List version history with pagination.
  - [ ] `POST /api/v1/canvases/{id}/versions/{versionId}/restore`: Point-in-time restore.
- [ ] **3.3 Large Blob Storage Integration** (`internal/shared/storage`)
  - [ ] Store payloads < 2MB in Postgres `JSONB`.
  - [ ] Offload payloads > 2MB to Cloudflare R2, returning presigned URLs.
- [ ] **3.4 Frontend Wiring**
  - [ ] Replace `drawingAtRest.ts`, `drawingRename.ts`, and `drawingVersioning.ts` calls with Go API client.

---

### Phase 4: Workspaces, Folders & Team RBAC Domain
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

### Phase 5: High-Frequency Realtime Collaboration Engine
*Goal: Replace Firestore 50ms cursor polling with zero-database-cost WebSockets and in-memory Redis Pub/Sub broadcast.*

- [ ] **5.1 WebSocket Gateway & Upgrade Handler** (`internal/modules/collaboration`)
  - [ ] Authenticated WebSocket handshake: `GET /ws/canvas/{drawingId}?token=...`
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
  - [ ] Connect `useLiveCursors.ts`, `usePresence.ts`, `useRealtimeDrawing.ts`.

---

### Phase 6: Progressive AI Diagram Streaming Engine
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

### Phase 7: Billing, Webhooks & Entitlements Gateway
*Goal: Replace Firebase Cloud Functions billing webhooks with HMAC-verified Go handlers.*

- [ ] **7.1 Checkout & Customer Portal** (`internal/modules/billing`)
  - [ ] `POST /api/v1/billing/checkout`: Create subscription checkout session.
  - [ ] `POST /api/v1/billing/portal`: Customer portal link for cancellations/upgrades.
- [ ] **7.2 HMAC Webhook Verification**
  - [ ] `POST /api/v1/billing/webhook`: Verify cryptographic signatures (Dodo Payments / Stripe).
  - [ ] Process idempotently: log raw event in `billing_events` table before applying changes.
- [ ] **7.3 Entitlements Enforcement**
  - [ ] Middleware checking `user.subscription_tier` for Plus-only features (cloud sync, team workspaces).
- [ ] **7.4 Frontend Wiring**
  - [ ] Connect `useBillingState.ts` and `billing.ts` to backend billing endpoints.

---

### Phase 8: Feedback & Admin Operations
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
  - [ ] `/healthz` (liveness probe) and `/readyz` (readiness probe verifying DB & Redis connectivity).
  - [ ] Prometheus metrics endpoint (`/metrics`).
- [ ] **9.3 Production Deployment Config**
  - [ ] `docker-compose.prod.yml` with Caddy (automatic HTTPS), Postgres, Redis, and Go app.
- [ ] **9.4 End-to-End Stress & Load Testing**
  - [ ] Run `k6` benchmark simulating 500 concurrent collaborative drawing sessions.
