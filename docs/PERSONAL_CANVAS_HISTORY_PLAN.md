# Personal canvas version history and restore

## User workflow

An owner can open Version history from a Personal cloud canvas and restore a listed checkpoint. Deleted canvases appear separately under Recently deleted. The owner can open a deleted canvas’s history and choose a checkpoint to bring the canvas back under its original ID. Existing library and open routes continue to exclude deleted canvases.

## Architecture and API

- Serve bounded, newest-first metadata pages through `GET /canvases/{id}/versions` and `GET /canvases/trash`. Scope cursors and version lookups to the authenticated account and their requested collection. The history endpoint returns metadata, with the decoded scene available from the restore response.
- Use `POST /canvases/{id}/versions/{versionId}/restore` with `expectedRevision` and `mutationId`. Return the canonical canvas and scene in the normal API envelope.
- Keep validation and response mapping in HTTP, policy and transaction orchestration in the application, and parameterized queries in the PostgreSQL adapter. Use migration 000006 to extend the mutation receipt constraint for restore.
- Take the existing account and canvas locks in order. Check the expected revision, authenticate the selected snapshot using its canvas and version identifiers, and create a new revision. Clear a deletion marker only as part of that transaction. Save the current live scene as a recovery checkpoint before replacing it, including edits that fell inside the autosave window. Keep the previous versions and append a restored checkpoint.
- Use the existing typed, account-scoped React API client and canvas save queue. An active canvas must finish saving before restore. A stale restore leaves the editor intact. Edits made during the request remain available, and the editor offers recovery after a conflict. Keep scene payloads out of persistent browser storage and keep title rendering as escaped React text.

## Security and data integrity

| Risk | Design control |
| --- | --- |
| Cross-account reads, guessed version IDs, and workspace scope bypass | Enforce account ownership, private Personal scope, and the canvas-to-version relationship in PostgreSQL. A missing or inaccessible canvas or snapshot has the same response. |
| Stale subscriptions, session changes, and cross-site requests | Reuse bearer authentication, current Plus checks, write-time entitlement locking, account-bound API requests, and request-generation checks. |
| Lost updates, retries, and deleted canvas resurrection | Use compare-and-swap and a keyed mutation receipt. Only the explicit restore command clears a tombstone. A matching latest mutation can replay its original result. |
| Partial writes and corrupted snapshots | Authenticate encrypted data before committing. Store the live data, receipt, and new snapshots atomically. Keep snapshot IDs in authenticated associated data. |
| Disclosure or unbounded resource use | Use private no-store responses, bounded request sizes and pagination, generic storage errors, and no payloads or storage secrets in logs. |

## Implementation and verification

1. Add the restore receipt migration, owner-scoped queries, restore transaction, and API contract.
2. Test authorized reads, stale revisions, cross-account isolation, replay, ciphertext validation, and deleted canvas recovery on disposable PostgreSQL.
3. Wire history, confirmation, and recently deleted recovery into the existing Personal library and editor. Verify version switches, autosave, and deleted-canvas recovery on `localhost:3001`.

Purge, retention policy changes, and workspace history are separate decisions.
