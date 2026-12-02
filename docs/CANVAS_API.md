# Personal cloud canvas API

All routes are under `/api/v1/canvases` and require an Authorization bearer token. Signed-in non-anonymous Plus accounts with active or trialing subscriptions can access their private Personal canvases. Entitlement comes from the current database account. All responses are private and use `Cache-Control: no-store`.

| Request | Success data |
| --- | --- |
| `POST /canvases` | 201 `{ "canvas": Canvas }` |
| `PUT /canvases/{id}` | 200 `{ "canvas": Canvas }` |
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

On transport failure, replay the exact command and mutation ID. The most recent identical mutation returns its committed acknowledgment. A later intervening change makes an old save conflict. Reopen or save the local edit as a separate canvas after conflict.

Create and periodic saves write encrypted snapshots atomically with the drawing. The first save snapshot is eligible 30 seconds after creation, and subsequent autosave snapshots are spaced at least 30 seconds apart. Notes are part of the encrypted scene. The legacy notes relation stays in place. Rename, delete, share, workspace placement and history routes are deferred.

Enable the backend with `DRAWBIT_CLOUD_CANVAS_ENABLED=true`, `DRAWBIT_AT_REST_KEY_ID`, and `DRAWBIT_AT_REST_KEY_B64` (canonical padded standard Base64 of 32 random bytes). `DRAWBIT_AT_REST_DECRYPT_KEYS_JSON` optionally maps previous identifiers to keys. Distribute reader keys before promoting a new active key. Retain keys while live data, snapshots, or backups still require them, and rotate well before 2^32 AES-GCM operations per key. Back up the keyring independently of the database. Deploy over HTTPS. Before activating in a shared environment, audit existing rows and confirm snapshot retention. Roll back by turning the feature off and keeping migration 000005 and its keyring in place.
