ALTER TABLE drawings ADD COLUMN checkpoint_due_at timestamptz;
CREATE INDEX idx_drawings_due_checkpoint ON drawings (checkpoint_due_at, id)
    WHERE checkpoint_due_at IS NOT NULL AND deleted_at IS NULL;
