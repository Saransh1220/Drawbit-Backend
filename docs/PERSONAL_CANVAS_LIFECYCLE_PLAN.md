# Personal canvas rename and soft delete

## Scope and behavior

Owners can rename and delete their private Personal cloud canvases from the existing library. This milestone retains the last saved scene for recovery through a later history and restore feature. It builds on migration 000005, which already provides document revisions, tombstones, mutation receipts, and encrypted version storage.

## Architecture and design principles

- Keep handlers thin. Parse request DTOs, pass the authenticated account to the canvas application service, and map domain outcomes to HTTP.
- Keep policy and transaction orchestration in the application. Reuse the fresh entitlement check, Personal scope, revision conflict response, receipt fingerprinting, and snapshot encryption.
- Give the PostgreSQL adapter responsibility for atomic row changes and row locks. Use the established account-then-canvas lock order and parameterized statements.
- Separate the document revision from the payload revision. Rename advances the document revision and changes title, timestamp, attribution, and receipt. The live ciphertext, encryption key, and payload revision stay stable. Delete advances the revision and records a tombstone. Each successful action stores a separately encrypted snapshot in the same transaction.
- Route React writes through the existing account-scoped API client. Use the current editor queue for active-canvas coordination and the library refresh path for authoritative metadata. Keep the existing menus, confirmation dialog, and theme.

## API contract

| Action | Request | Success |
| --- | --- | --- |
| Rename | `PATCH /api/v1/canvases/{id}/rename` with JSON containing `title`, `expectedRevision`, and `mutationId` | Canonical canvas metadata |
| Delete | `DELETE /api/v1/canvases/{id}?expectedRevision=…&mutationId=…` | The canvas ID, final revision, and deletion time |

Validate canonical UUIDs, positive safe-integer revisions, and a trimmed title of 1–100 Unicode code points. Use the strict JSON decoder for rename and require exactly one value for each delete parameter. Both commands check the current entitlement inside the write transaction.

The latest identical mutation replays its original result. Rename replays from the live row. Delete replays only from a tombstone owned by the caller, with matching operation, actor, and fingerprint. A different command against a tombstone receives the same response as a missing canvas. A stale write to a live canvas returns the current revision and timestamp to its authorized owner. Failed or rolled-back writes leave the editor and library intact.

## Security and integrity review

| Failure mode | Control |
| --- | --- |
| Broken object-level authorization or workspace scope bypass | Select by authenticated owner and require a private Personal REST canvas. Keep tombstones outside ordinary reads, saves, and listings. |
| Stale entitlement, CSRF, or session crossover | Use the existing bearer-only route middleware. Check live Plus eligibility under lock. Bind UI requests to the originating account across retries and ignore stale acknowledgments. |
| Lost updates, replay, or accidental resurrection | Require revision checks and stable mutation IDs. Serialize active-editor metadata changes with autosave. Keep delete tombstones in the database and reject subsequent saves. |
| Mass assignment, injection, and unsafe rendering | Accept only operation-specific fields. Validate input lengths and types. Bind every database input and render titles as ordinary React text. |
| Partial writes or recovery loss | Persist metadata and the encrypted snapshot in one transaction. Validate live ciphertext before taking either action. Keep the last saved title and scene in the pre-delete snapshot. |
| Disclosure through caches, errors, or logs | Reuse `no-store`, generic storage failures, and existing request logging. Return no scene, ciphertext, key, or actor data with the delete receipt. |
| Accidental deletion or local data loss | Confirm delete in the UI. Require the active editor to finish saving first. Preserve edits if the editor changes while a request is pending. Refresh the library on acknowledgment or conflict. |

## Implementation order and verification

1. Extend the backend domain, transaction port, service, and handlers. Reuse migration 000005.
2. Test rename and delete on PostgreSQL, including fresh entitlement, cross-account denial, stale revisions, replay, snapshot retention, and save attempts against a tombstone.
3. Add typed React requests and connect the existing menus and dialogs. Verify active-canvas rename updates the queue revision, and acknowledged deletion closes the editor and clears account-scoped device metadata.
4. Run backend and UI checks and test the live frontend at `localhost:3001` with a disposable local account. Keep the active checkout’s existing edits in place.
