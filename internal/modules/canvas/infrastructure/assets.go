package infrastructure

import (
	"context"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
)

func (r *Repository) UpsertAsset(ctx context.Context, asset domain.Asset) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO canvas_assets (canvas_id, file_id, mime_type, byte_size, width, height, payload_encrypted, rest_key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (canvas_id, file_id) DO NOTHING`,
		asset.CanvasID, asset.FileID, asset.MimeType, asset.ByteSize, asset.Width, asset.Height, asset.Ciphertext, asset.KeyID,
	)
	return err
}

func (r *Repository) ReadAsset(ctx context.Context, canvasID, fileID string) (domain.Asset, error) {
	var asset domain.Asset
	err := r.pool.QueryRow(ctx, `
		SELECT canvas_id, file_id, mime_type, byte_size, width, height, payload_encrypted, rest_key_id, created_at
		FROM canvas_assets
		WHERE canvas_id = $1 AND file_id = $2`,
		canvasID, fileID,
	).Scan(
		&asset.CanvasID, &asset.FileID, &asset.MimeType, &asset.ByteSize,
		&asset.Width, &asset.Height, &asset.Ciphertext, &asset.KeyID, &asset.CreatedAt,
	)
	return asset, translate(err)
}

func (r *Repository) CountCanvasAssets(ctx context.Context, canvasID string) (int, error) {
	var count int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM canvas_assets WHERE canvas_id = $1`, canvasID).Scan(&count)
	return count, err
}

func (r *Repository) CanAccessPersonalAsset(ctx context.Context, owner, canvasID string) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM drawings
			WHERE user_id = $1 AND id = $2 AND workspace_id IS NULL AND folder_id IS NULL
				AND visibility = 'private' AND encryption_mode = 'rest' AND rest_cipher_format = '`+crypto.Format+`'
				AND deleted_at IS NULL
		)`, owner, canvasID).Scan(&ok)
	return ok, err
}

func (r *Repository) CanWriteTeamAsset(ctx context.Context, actor, workspaceID, canvasID string) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+teamCanvas+` AND d.id = $3)`, actor, workspaceID, canvasID).Scan(&ok)
	return ok, err
}

func (r *Repository) CanReadTeamAsset(ctx context.Context, actor, workspaceID, canvasID string) (bool, error) {
	return r.CanWriteTeamAsset(ctx, actor, workspaceID, canvasID)
}
