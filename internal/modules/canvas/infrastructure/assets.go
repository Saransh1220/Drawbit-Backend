package infrastructure

import (
	"context"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/jackc/pgx/v5"
)

func (t transaction) PublishAsset(ctx context.Context, asset domain.Asset) error {
	_, err := t.tx.Exec(ctx, `
		INSERT INTO canvas_assets (canvas_id, file_id, mime_type, byte_size, width, height, storage_key, rest_key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		asset.CanvasID, asset.FileID, asset.MimeType, asset.ByteSize, asset.Width, asset.Height, asset.StorageKey, asset.KeyID)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx, "DELETE FROM canvas_asset_object_cleanup WHERE storage_key = $1", asset.StorageKey)
	return err
}

func (r *Repository) TransactAsset(ctx context.Context, fn func(application.AssetTransaction) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error { return fn(transaction{tx: tx}) })
}

func (r *Repository) StageAssetObject(ctx context.Context, key string) error {
	_, err := r.pool.Exec(ctx, "INSERT INTO canvas_asset_object_cleanup (storage_key, eligible_at) VALUES ($1, now() + interval '1 hour')", key)
	return err
}

func (r *Repository) CleanupAssetObject(ctx context.Context, remove func(context.Context, string) error) (found bool, err error) {
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var key string
		err := tx.QueryRow(ctx, `SELECT storage_key FROM canvas_asset_object_cleanup
			WHERE eligible_at <= now() ORDER BY eligible_at, storage_key LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&key)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if err := remove(ctx, key); err != nil {
			// Move a failing object to the back of the queue without losing the cleanup record.
			_, updateErr := tx.Exec(ctx, "UPDATE canvas_asset_object_cleanup SET eligible_at = now() + interval '5 minutes' WHERE storage_key = $1", key)
			return updateErr
		}
		_, err = tx.Exec(ctx, "DELETE FROM canvas_asset_object_cleanup WHERE storage_key = $1", key)
		return err
	})
	return found, err
}

func (r *Repository) ReadAsset(ctx context.Context, canvasID, fileID string) (domain.Asset, error) {
	return readAsset(ctx, r.pool, canvasID, fileID)
}

func (t transaction) ReadAsset(ctx context.Context, canvasID, fileID string) (domain.Asset, error) {
	return readAsset(ctx, t.tx, canvasID, fileID)
}

func readAsset(ctx context.Context, db queryer, canvasID, fileID string) (domain.Asset, error) {
	var asset domain.Asset
	err := db.QueryRow(ctx, `
		SELECT canvas_id, file_id, mime_type, byte_size, width, height, storage_key, coalesce(payload_encrypted, ''), rest_key_id, created_at
		FROM canvas_assets WHERE canvas_id = $1 AND file_id = $2`, canvasID, fileID).Scan(
		&asset.CanvasID, &asset.FileID, &asset.MimeType, &asset.ByteSize,
		&asset.Width, &asset.Height, &asset.StorageKey, &asset.Ciphertext, &asset.KeyID, &asset.CreatedAt)
	return asset, translate(err)
}

func (t transaction) CountCanvasAssets(ctx context.Context, canvasID string) (int, error) {
	var count int
	err := t.tx.QueryRow(ctx, `SELECT count(*) FROM canvas_assets WHERE canvas_id = $1`, canvasID).Scan(&count)
	return count, err
}

func (r *Repository) CanAccessPersonalAsset(ctx context.Context, owner, canvasID string) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM drawings WHERE "+personal+" AND id = $2)", owner, canvasID).Scan(&ok)
	return ok, err
}

func (r *Repository) CanReadTeamAsset(ctx context.Context, actor, workspaceID, canvasID string) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+teamCanvas+` AND d.id=$3
	 AND (w.owner_id=$1 OR (`+teamCanvasPublic+`)))`, actor, workspaceID, canvasID).Scan(&ok)
	return ok, err
}

func (t transaction) HasCanvasAssets(ctx context.Context, canvasID string, ids []string) (bool, error) {
	var count int
	err := t.tx.QueryRow(ctx, "SELECT count(*) FROM canvas_assets WHERE canvas_id=$1 AND file_id = ANY($2)", canvasID, ids).Scan(&count)
	return count == len(ids), err
}
