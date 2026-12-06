package domain

import "time"

type SnapshotReason string

const (
	Created       SnapshotReason = "create"
	Autosaved     SnapshotReason = "autosave"
	Renamed       SnapshotReason = "rename"
	Deleted       SnapshotReason = "delete"
	BeforeRestore SnapshotReason = "before_restore"
	Restored      SnapshotReason = "restore"
	Named         SnapshotReason = "named"
	Moved         SnapshotReason = "move"
)

func (r SnapshotReason) Label() string {
	if r == Created {
		return "Created"
	}
	if r == Moved {
		return "Moved"
	}
	if r == Renamed {
		return "Renamed"
	}
	if r == Deleted {
		return "Before delete"
	}
	if r == BeforeRestore {
		return "Before restore"
	}
	if r == Restored {
		return "Restored"
	}
	return "Autosaved"
}

type Version struct {
	ID, DrawingID, Title, ActorID, ActorName string
	KeyID, Ciphertext                        string
	SourceRevision                           int64
	Reason                                   SnapshotReason
	CreatedAt                                time.Time
	Label                                    string
	WorkspaceID                              *string
}

func (v Version) DisplayLabel() string {
	if v.Label != "" {
		return v.Label
	}
	return v.Reason.Label()
}

type DueCheckpoint struct {
	OwnerID, CanvasID string
	WorkspaceID       *string
}

const RetainedVersion = "retained"

const ActiveCheckpointInterval = 5 * time.Minute
const IdleCheckpointDelay = time.Minute
