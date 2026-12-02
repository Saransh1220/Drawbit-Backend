package domain

import (
	"testing"
	"time"
)

func TestPersonalOwnership(t *testing.T) {
	for _, tc := range []struct {
		owner, actor string
		want         bool
	}{
		{"owner", "owner", true}, {"owner", "other", false}, {"owner", "", false}, {"", "", false},
	} {
		if CanAccessPersonal(tc.actor, Drawing{Metadata: Metadata{OwnerID: tc.owner}, Visibility: "private", EncryptionMode: "rest"}) != tc.want {
			t.Fatalf("unexpected policy for %+v", tc)
		}
	}
	placement := "workspace"
	now := time.Now()
	for _, d := range []Drawing{
		{WorkspaceID: &placement, Visibility: "private", EncryptionMode: "rest"},
		{FolderID: &placement, Visibility: "private", EncryptionMode: "rest"},
		{Visibility: "private", EncryptionMode: "share"},
		{Visibility: "public", EncryptionMode: "rest"},
		{Visibility: "private", EncryptionMode: "rest", DeletedAt: &now},
	} {
		d.OwnerID = "owner"
		if CanAccessPersonal("owner", d) {
			t.Fatalf("out-of-scope row was accepted: %+v", d)
		}
	}
}

func TestSnapshotWindow(t *testing.T) {
	now := time.Unix(12345, 0)
	for _, delay := range []time.Duration{0, time.Second, 30*time.Second - time.Millisecond, 30 * time.Second, time.Minute} {
		if SnapshotDue(now, now.Add(delay)) != (delay >= 30*time.Second) {
			t.Fatalf("unexpected decision at %v", delay)
		}
	}
}
