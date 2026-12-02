package domain

import "time"

const MaxRevision int64 = 1<<53 - 1

type Metadata struct {
	ID, OwnerID, CreatorID, Title string
	CreatorName, EditorName       *string
	Revision                      int64
	CreatedAt, UpdatedAt          time.Time
}

type Drawing struct {
	Metadata
	WorkspaceID, FolderID      *string
	Visibility, EncryptionMode string
	DeletedAt                  *time.Time
	PayloadRevision            int64
	Ciphertext, KeyID          string
	Receipt                    Receipt
}

type Receipt struct {
	ID, Operation, ActorID, KeyID string
	MAC                           []byte
}

type PageQuery struct {
	Limit       int
	Search      string
	RecentSince *time.Time
	Before      *Position
}

type Position struct {
	UpdatedAt time.Time
	ID        string
}
