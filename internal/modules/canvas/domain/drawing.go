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
	FolderVisibility           string
	DeletedAt                  *time.Time
	PayloadRevision            int64
	TeamSharedSinceRevision    int64
	Ciphertext, KeyID          string
	Receipt                    Receipt
}

type Receipt struct {
	ID, Operation, ActorID, KeyID string
	MAC                           []byte
}

type TeamMetadata struct {
	Metadata
	WorkspaceID, FolderID, Visibility string
}

type PageQuery struct {
	Deleted     bool
	Limit       int
	Search      string
	RecentSince *time.Time
	Before      *Position
}

type Position struct {
	UpdatedAt time.Time
	ID        string
}

func (d Drawing) LastEditorID() string {
	if d.Receipt.ActorID != "" {
		return d.Receipt.ActorID
	}
	return d.OwnerID
}
