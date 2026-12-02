package domain

import "time"

type SnapshotReason string

const (
	Created   SnapshotReason = "create"
	Autosaved SnapshotReason = "autosave"
)

func (r SnapshotReason) Label() string {
	if r == Created {
		return "Created"
	}
	return "Autosaved"
}

type Version struct {
	ID, DrawingID, Title, ActorID, ActorName string
	KeyID, Ciphertext                        string
	SourceRevision                           int64
	Reason                                   SnapshotReason
	CreatedAt                                time.Time
}

func SnapshotDue(last, current time.Time) bool {
	return current.Sub(last) >= 30*time.Second
}
