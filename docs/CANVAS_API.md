# Personal cloud canvas API

All routes are under `/api/v1/canvases` and require an Authorization bearer token. Signed-in non-anonymous Plus accounts with active or trialing subscriptions can access their private Personal canvases. Entitlement comes from the current database account. All responses are private and use `Cache-Control: no-store`.

| Request | Success data |
| --- | --- |
| `POST /canvases` | 201 `{ "canvas": Canvas }` |
| `PUT /canvases/{id}` | 200 `{ "canvas": Canvas }` |
| `PATCH /canvases/{id}/rename` | 200 `{ "canvas": Canvas }` |
| `PATCH /canvases/workspaces/{workspace}/{id}/rename` | 200 `{ "canvas": TeamCanvas }` |
| `PATCH /canvases/workspaces/{workspace}/{id}/access` | 200 `{ "canvas": TeamCanvas }` |
| `DELETE /canvases/{id}?expectedRevision=…&mutationId=…` | 200 `{ "id": UUID, "revision": number, "deletedAt": number }` |
| `GET /canvases/trash` | 200 with the same metadata and pagination shape as the canvas list |
| `GET /canvases/{id}/versions?limit=30&cursor=…` | 200 with `items` and `nextCursor` |
| `GET /canvases/{id}/versions/{versionId}` | 200 `{ "version": Checkpoint, "payload": Scene }` |
| `POST /canvases/{id}/versions` | 200 `{ "version": Checkpoint }` for a named checkpoint |
| `POST /canvases/{id}/versions/{versionId}/restore` | 200 `{ "canvas": Canvas, "payload": Scene }` |
| `GET /canvases/{id}` | 200 `{ "canvas": Canvas, "payload": Scene }` |
| `GET /canvases?limit=50&filter=all&q=&cursor=…` | 200 `{ "items": [Canvas], "nextCursor": null }` |

The standard envelope is `{ "success": true, "data": ... }` or `{ "success": false, "error": { "code": "...", "message": "...", "details": ... } }`.

A create command contains a client-generated UUID `id`, UUID `mutationId`, optional `clientId` (1–64 ASCII letters, digits, underscores or hyphens), optional `title` (100 Unicode code points after trimming, default “Untitled scene”), null or omitted `workspaceId` and `folderId`, and a scene. The server sets owner, creator, visibility and timestamps.

```json
{
  "id": "4af4322e-bd31-47d8-b51d-c41a72c42243",
  "mutationId": "df9bab64-4c7f-47b4-9c8a-c4b1cbb4326b",
  "clientId": "tab_42",
  "title": "Personal sketch",
  "workspaceId": null,
  "folderId": null,
  "payload": { "version": 1, "elements": [], "notes": [] }
}
```

A save command contains `expectedRevision`, `mutationId`, optional `clientId`, and `payload`. A scene has version 1 and two required arrays of editor objects. A scene may be up to 1,200,000 UTF-8 bytes and an HTTP JSON request body up to 1,300,000 bytes. Unknown command fields and multiple JSON values are invalid. Nested editor fields are retained.

Canvas metadata includes `id`, `title`, `userId`, `createdBy`, optional `createdByName` and `updatedByName`, null `workspaceId` and `folderId`, `visibility: "private"`, `encryptionMode: "rest"`, `revision`, `createdAt`, and `updatedAt`. Timestamps are UTC epoch milliseconds. Revisions are positive JavaScript safe integers and start at 1. List results contain metadata only. The maximum page size is 100. Order is most recently updated first, with descending ID to break ties. Search is a case-insensitive literal title substring of at most 100 code points. The recent filter covers the last three days. Cursors are opaque and valid for the same account, search, and filter only.

| Status | Code and meaning |
| --- | --- |
| 400 | `BAD_REQUEST` for malformed requests and list parameters |
| 401 | `UNAUTHORIZED` for an invalid or missing account session |
| 402 | `PLUS_REQUIRED` for missing active or trialing Plus entitlement |
| 404 | `NOT_FOUND` for missing, deleted, unsupported, or inaccessible canvas IDs |
| 409 | `CANVAS_REVISION_CONFLICT` with `details.revision` and `details.updatedAt` on a stale save |
| 409 | `CANVAS_MUTATION_CONFLICT` for reused IDs with different data or an occupied create ID |
| 413 | `CANVAS_PAYLOAD_TOO_LARGE` for excess request or scene bytes |
| 415 | `UNSUPPORTED_MEDIA_TYPE` when a write omits JSON content type |
| 422 | `CANVAS_VALIDATION` for invalid command or scene values |
| 429 | `RATE_LIMIT_EXCEEDED` when throttled |
| 503 | `CLOUD_CANVAS_UNAVAILABLE` while the feature is off |
| 500 | `INTERNAL_SERVER_ERROR` for an unreadable envelope or storage error |

Rename accepts only `title`, `expectedRevision`, and `mutationId` in its JSON body. A title must contain 1–100 Unicode code points after trimming. Delete accepts only revision and mutation ID in its query. Both advance the document revision and retain the existing encrypted payload revision. Rename creates a snapshot with the resulting title. A team rename requires the current Plus workspace owner and a canvas owned by that workspace owner in a folder of the same workspace. The rename checkpoint and activity event are written in the same transaction. Rename activity follows the canvas and folder visibility rules. Delete keeps a snapshot of the last live revision and removes the canvas from ordinary reads and lists.

On transport failure, replay the exact command and mutation ID. The most recent identical mutation returns its committed acknowledgment. Only an identical delete by the same eligible owner can replay from a tombstone. A later intervening change makes an old save conflict. Reopen or save the local edit as a separate canvas after conflict.

Autosave keeps the live title, drawing, and notes durable. During continuous editing, the first changed save at least five minutes after the previous checkpoint creates an automatic snapshot. Other changed saves schedule a durable checkpoint for one minute after the last changed save. A server worker checks every ten seconds and locks the canvas before recording the pending snapshot, so a restart, multiple API processes, or a closed browser do not create duplicates. Identical retries and unchanged saves do not advance the checkpoint schedule.

Create, rename, move, delete, and restore create their own checkpoints. Name a saved version with `name`, `expectedRevision`, and `mutationId`; the name must contain 1–80 Unicode code points after trimming. An identical retry returns the same checkpoint. Naming leaves the live revision unchanged. Existing snapshots are retained. All checkpoints preserve scene elements and the complete notes payload, including Markdown and rich-text Markdown equivalents.

Version pages return checkpoint ID, title, label, actor name, source revision, and creation time. The default page size is 30 and the maximum is 50. Supply the returned cursor only for the same canvas. Owners with active Plus can read versions for their live and deleted Personal canvases. Restore accepts only `expectedRevision` and `mutationId`. It replaces the live scene and title with a selected checkpoint, advances the revision, and clears the tombstone if present. A live canvas's preceding scene is captured before the restore so it can be recovered independently of the autosave schedule.

Enable the backend with `DRAWBIT_CLOUD_CANVAS_ENABLED=true`, `DRAWBIT_AT_REST_KEY_ID`, and `DRAWBIT_AT_REST_KEY_B64` (canonical padded standard Base64 of 32 random bytes). `DRAWBIT_AT_REST_DECRYPT_KEYS_JSON` optionally maps previous identifiers to keys. Distribute reader keys before promoting a new active key. Retain keys while live data, snapshots, or backups still require them, and rotate well before 2^32 AES-GCM operations per key. Back up the keyring independently of the database. Deploy over HTTPS. Before activating in a shared environment, audit existing rows and confirm snapshot retention. Roll back by turning the feature off and retaining the installed migrations and keyring.

## Hosted staging rollout

### Prepare the release

1. Record the frontend and backend revisions, the staging frontend and API origins, and the intended PostgreSQL and Redis instances. Use staging credentials, a staging Google OAuth client configuration, and Dodo test mode if the rehearsal includes checkout.
2. Set the frontend build's `VITE_API_BASE_URL` to the staging API's HTTPS origin followed by `/api/v1`. Set `VITE_GOOGLE_CLIENT_ID` to the same client ID as backend `GOOGLE_CLIENT_ID`, and authorize the staging frontend origin with Google. Rebuild the frontend after changing its Vite settings.
3. Set backend `APP_URL` and `CORS_ALLOWED_ORIGINS` for the staging frontend. Inject `DATABASE_URL`, `REDIS_URL`, `JWT_SECRET`, and the canvas keyring through the host's secret store. Keep the feature flag off during initial readiness checks.
4. Confirm the deployment can restore a PostgreSQL backup and its matching keyring into an isolated database. Record the backup reference and key IDs separately from the key material. If the schema predates `000005`, run that migration against a restored copy to check legacy row compatibility before applying it to staging.

### Migrate and enable

Run the migration CLI once as a release step from the backend checkout, using the staging `DATABASE_URL` injected into the process environment.

```sh
go run ./cmd/migrate version
go run ./cmd/migrate up
go run ./cmd/migrate version
```

For the release described here, the expected schema is `000007` with `dirty: false`. After migration, use a read-only query to account for keys used by current data, snapshots, and the latest mutation receipts.

```sql
SELECT source, key_id, count(*) AS records
FROM (
    SELECT 'live scene' AS source, rest_key_id AS key_id FROM drawings
    UNION ALL
    SELECT 'snapshot', rest_key_id FROM drawing_versions
    UNION ALL
    SELECT 'mutation receipt', last_mutation_key_id FROM drawings
) AS key_usage
WHERE key_id IS NOT NULL
GROUP BY source, key_id
ORDER BY source, key_id;
```

The active key or reader keyring must cover every returned identifier. Check `/health` and `/ready` through the staging HTTPS endpoint. Enable `DRAWBIT_CLOUD_CANVAS_ENABLED=true` and roll the API processes with the same keyring before promoting the matching frontend build.

### Accept the rollout

- Create a private canvas with drawing content and a Markdown note. Reopen it on a second physical device with the same account and verify the drawing, notes, and library thumbnail. Use a different eligible account to verify that neither the canvas nor its history is accessible.
- Edit the same canvas on both devices. Confirm that the stale save produces the conflict prompt and that **Save as new** preserves those edits separately.
- Make a note edit and restart the API while the idle checkpoint is pending. After the idle window, confirm that exactly one checkpoint contains that edit. Verify named history, note comparison, and recovery of a deleted canvas under its original ID.
- Restore the staging backup into a separate database with its matching keyring. Read back a live canvas and saved versions, including older versions if the key has rotated. Record the release revisions, schema state, key IDs, and acceptance results in the migration tracker.

If the rollout fails, set `DRAWBIT_CLOUD_CANVAS_ENABLED=false` on all API instances and confirm an authenticated canvas request returns `503 CLOUD_CANVAS_UNAVAILABLE`. Keep the forward schema, backup, and keys in place. Re-enable the feature after resolving the failure and verifying readiness.

## Team canvas placement

The current Plus workspace owner can move an owned at-rest canvas to a different folder in the same workspace. The PATCH body contains `folderId`, `expectedVisibility` (`public` or `private`), `expectedRevision`, and `mutationId`. The server verifies the destination's current visibility before applying it. Ownership, identity, scene, and Markdown notes stay with the canvas. Both visibility flags follow the destination and legacy per-canvas private member IDs are cleared. The transaction also writes the Moved checkpoint and activity event.

Publishing a private canvas sets a revision boundary. Owners can still browse earlier checkpoints, but restoring a version from before that boundary requires the canvas to be private. Publishing it again establishes a new boundary. Activity follows both event-time and current visibility. The move API does not change an entire folder's visibility or support moves between workspaces.

Migration 000011 adds the revision boundary and permits move receipts. Its down migration refuses to drop an active history boundary.

## Occupied folders

An eligible owner can read `GET /workspaces/{workspace}/folders/{folder}/impact` to see live, trashed, and unsupported canvas counts. The response's review value identifies the current folder and canvas revisions. Send it with a visibility PATCH. For deletion of an occupied folder, send `destinationFolderId`, `expectedVisibility`, and `review` in the DELETE body. The destination must belong to the same workspace. Empty folders also support bodyless deletion.

The write transaction rechecks the contents and destination. Moving rows or changing scope advances their revisions so older saves fail safely. Publication establishes the same restore boundary as individual canvas moves. Existing trash stays owner-only even when relocated into a shared folder. A blocked count indicates legacy or unsupported canvases that require individual handling. A stale review requires a new preview and confirmation.
