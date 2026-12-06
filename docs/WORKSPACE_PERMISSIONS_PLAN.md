# Local workspace and folder permissions

## Scope

Move team workspace metadata, folder visibility, membership, and workspace activity from browser storage into the Go API and PostgreSQL. Build and test through the existing Drawbit frontend at `http://localhost:3001`. The deployed Firebase app is outside this work.

The first implementation slice covers workspace create, list, and edit, plus folder list and management. It creates the owner membership, General folder, and Private folder atomically. The next slice adds invitations, membership management, and visible activity. Team canvas persistence, sharing, live collaboration, and ownership transfer have separate implementation scopes. Existing Personal CRUD, notes, history, and thumbnails continue to use their current Go routes.

The initial schema already has `workspaces`, `workspace_members`, `workspace_invites`, `folders`, and `workspace_activities`. The workspace Go module is scaffolded, and the gateway currently registers auth, billing, and canvas routes. The React workspace hook reads and writes the team model in browser storage. PostgreSQL will become the authority for Go-backed teams.

## Access policy

| Action | Owner | Active admin or member | Guest, suspended member, outsider |
| --- | --- | --- | --- |
| List and open a workspace | Yes | Yes | No |
| See General and other team-visible folders | Yes | Yes | No |
| See private folders | Yes | No | No |
| Edit workspace metadata or manage folders | With active Plus | No | No |
| Invite members, revoke invites, change roles, or remove members | With active Plus | No | No |
| Read activity | All workspace activity | Team-visible activity | No |

- Use the existing `owner`, `admin`, and `member` roles. Admin membership grants the same actions as member membership in this slice, consistent with the current owner-only management UI. Exclude `owner` from assignable roles. Reject removal or demotion of the owner. Use `workspaces.owner_id` as the canonical ownership record and maintain its active owner membership in the same transaction.
- Treat stored folder visibility `public` as **Visible to team** in the UI. Team-visible folders still require active workspace membership. A private folder is owner-only in this slice. Shared access to a private folder needs an explicit access model before a later release.
- Require a current database-verified Plus entitlement for workspace creation and owner management. Proposed downgrade behavior preserves access to existing workspace metadata for active members while owner changes and new invite acceptance pause. Invite acceptance requires the workspace owner's active Plus entitlement and a signed-in, eligible recipient. Confirm this product decision before implementing invitations.
- Use an in-app invite inbox tied to a verified account email. Confirm which auth providers can attest the recipient's email before implementing acceptance, especially email/password. If the existing provider has no verified-email signal, add proof of email ownership or keep that provider's invite acceptance disabled until it has one. Email delivery and public invitation links are separate work.

## Architecture and API

Use `HTTP handler → application use case → PostgreSQL repository`. Keep permission rules in the workspace domain and expose scoped queries and transactions through narrow application interfaces. Register the module with the existing gateway auth and API error handling. On the frontend, add typed API requests and response adapters, then wire the current dashboard and sidebar through `useWorkspaceCollab`.

| Slice | Proposed routes | Persistence |
| --- | --- | --- |
| Workspace and folder foundation | `POST/GET /api/v1/workspaces`, `GET/PATCH /api/v1/workspaces/{id}`, `GET/POST /api/v1/workspaces/{id}/folders`, `PATCH/DELETE /api/v1/workspaces/{id}/folders/{folderId}` | Existing tables. Add only the constraints and indexes justified by the data audit and queries. |
| Membership and invitations | Workspace member list, role update and removal. Workspace invite create, list and revoke. Signed-in recipient inbox and accept/decline routes. | Reuse membership and invite tables. Add an expiry field and enforce one pending invitation per workspace and normalized recipient. |
| Activity | Paginated `GET /api/v1/workspaces/{id}/activity`. | Write server-derived events in the same transaction as each mutation. Record whether the event can be shown to the team or only the owner. |

Use server-generated timestamps and canonical role and visibility enums. Bound names and descriptions, validate color values, and reject unknown write fields. Use project-standard error codes and bounded cursor pagination where lists can grow. Reject nonempty folder deletion with a conflict instead of relying on the existing foreign key's `ON DELETE SET NULL`. Keep folder deletion and the occupancy check safe against concurrent canvas placement when team canvas writes are introduced.

Before adding schema changes, audit existing workspace owners, membership roles and statuses, folder values, and references to drawings. Add a forward migration after the verified current head `000007` where schema changes are necessary. Rehearse it locally against fixtures and preserve existing records.

## Authorization and data handling

- Resolve identity from the verified request and membership from PostgreSQL. Scope each lookup by both parent and child IDs, and apply access filtering before pagination, counts, and search. Return the same missing result for unknown workspaces and inaccessible resources. Use a forbidden result for a visible workspace action the caller cannot perform.
- Recheck authority inside write transactions. Lock in a consistent order and make create and invite transitions safe to retry. Concurrent accept and revoke operations must produce one consistent outcome. An accepted invite must never overwrite an owner's role or revive a removed member through stale browser state.
- Keep invitation email addresses and private folder names out of activity visible to ordinary members. Apply the same privacy rules to counts, errors, and operation summaries. Use private, non-cacheable responses and clear scoped frontend data on account or workspace change. Avoid logging recipient addresses, tokens, or raw request payloads.
- Keep the Personal workspace synthetic in the UI. Preserve older browser data as local data and keep it out of server-backed lists. Never infer membership or import records from unscoped browser storage.

## Interface

Reuse the existing workspace switcher, folder navigation, compact canvas dashboard, and action menus. Render server-approved folders and actions, with separate loading, empty, and retry states. Label folder visibility as **Visible to team** or **Owner only**. Show a nonempty-folder explanation inline when deletion is blocked. On switching workspace, cancel outstanding list requests and discard responses belonging to the previous workspace or account. Team canvas save and history capabilities become available when their own Go routes and placement rules are implemented.

## Verification and delivery order

1. **Foundation:** Test owner creation of General and Private, owner and member folder visibility, cross-workspace child IDs, tier changes with an existing token, and workspace creation retries. Exercise the dashboard at `localhost:3001` using an owner, an invited-member fixture, and an unrelated account.
2. **Membership:** Test recipient identity, expired and revoked invites, duplicate acceptance, suspension, owner protection, and immediate loss of access after removal. Test simultaneous actions against PostgreSQL.
3. **Activity and regression:** Verify that private names and invite addresses never appear to other members, including via counts and pagination. Re-run Personal save and reload, Markdown history and restore, and thumbnail checks. Run frontend type checks and tests, Go tests with PostgreSQL integration, and `go vet`.

The first coding task is the workspace and folder foundation, from the database policy through the current dashboard. Membership workflows and activity follow against the same access rules.

## Shared canvas editing

| Action | Workspace owner | Active admin or member |
| --- | --- | --- |
| Read a shared canvas | Allowed | Allowed |
| Create or save in a shared folder | Workspace owner has active Plus | Workspace owner has active Plus |
| Read, create, or save in a private folder | Owner access with Plus required for writes | Denied |
| Name or restore a version, delete, or recover | Owner access with active Plus | Denied |

Shared canvas rows are owned by the workspace owner. The creator, last editor, and activity actor identify the signed-in user who made the change. A shared save requires all stored canvas and folder visibility flags to allow team access.

The write transaction first finds the workspace through the caller's active membership or ownership. It locks the owner's account, verifies ownership under the workspace lock, and rechecks caller access before locking and validating the target canvas and folder. Billing changes, member removal, and folder changes therefore take effect on subsequent writes. The workspace response exposes only a boolean for canvas editing eligibility. The mutation still checks authorization and entitlement independently.

Saves use the existing revision and idempotency protocol. When another editor has already saved, the stale request fails and the local draft stays available. Realtime merging is tracked separately.
