package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/google/uuid"
)

func (r *canvasMemory) LockOwnedWorkspace(_ context.Context, actor, workspace string) error {
	if actor != "owner" || workspace != r.teamID {
		return ErrMissing
	}
	return nil
}

func (r *canvasMemory) TeamWorkspaceOwner(_ context.Context, actor, workspace string) (string, error) {
	if workspace != r.teamID || (actor != "owner" && actor != "member") {
		return "", ErrMissing
	}
	return "owner", nil
}

func (r *canvasMemory) TeamEditorName(ctx context.Context, actor, workspace string) (*string, error) {
	if _, err := r.TeamWorkspaceOwner(ctx, actor, workspace); err != nil {
		return nil, err
	}
	return &actor, nil
}

func (r *canvasMemory) LockTeamFolder(_ context.Context, workspace, folder string) (string, error) {
	visibility, ok := r.folders[folder]
	if workspace != r.teamID || !ok {
		return "", ErrMissing
	}
	return visibility, nil
}

func (r *canvasMemory) LockTeamLifecycleDrawing(ctx context.Context, actor, workspace, id string) (domain.Drawing, error) {
	row, err := r.Open(ctx, actor, id)
	if err != nil || row.WorkspaceID == nil || *row.WorkspaceID != workspace {
		return domain.Drawing{}, ErrMissing
	}
	return row, nil
}

func (r *canvasMemory) LockTeamDrawing(ctx context.Context, actor, workspace, id string) (domain.Drawing, error) {
	row, err := r.LockTeamLifecycleDrawing(ctx, actor, workspace, id)
	if err != nil || row.DeletedAt != nil {
		return domain.Drawing{}, ErrMissing
	}
	return row, nil
}

func (r *canvasMemory) SaveTeamDrawing(ctx context.Context, row domain.Drawing, prior int64, client string) (domain.Metadata, error) {
	return r.Save(ctx, row, prior, client, false)
}

func (r *canvasMemory) MoveTeamDrawing(ctx context.Context, row domain.Drawing, prior int64, from string) (domain.Drawing, error) {
	if r.row.FolderID == nil || *r.row.FolderID != from {
		return domain.Drawing{}, ErrMissing
	}
	row.FolderVisibility = row.Visibility
	if _, err := r.Save(ctx, row, prior, "", false); err != nil {
		return domain.Drawing{}, err
	}
	return r.row, nil
}

func (r *canvasMemory) RecordTeamCanvasActivity(_ context.Context, _ domain.TeamMetadata, actor, event string) error {
	if r.failActivity {
		return errors.New("activity unavailable")
	}
	r.activity = append(r.activity, event+":"+actor)
	return nil
}

func TestTeamMoveProtectsOlderNotesAndCommitsWithActivity(t *testing.T) {
	ctx := t.Context()
	workspace, private, shared, id := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	r := &canvasMemory{teamID: workspace, folders: map[string]string{private: "private", shared: "public"}, now: time.Unix(12345, 0),
		account: &auth.User{ID: "owner", SubscriptionTier: auth.TierPlus, SubscriptionStatus: auth.StatusActive}}
	keys, err := crypto.NewKeyring("test", base64.StdEncoding.EncodeToString(make([]byte, 32)), "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(r, keys)
	create := CreateCommand{CanvasID: id, Title: "Roadmap", WorkspaceID: &workspace, FolderID: &private,
		Mutation: Mutation{ID: uuid.NewString(), Payload: json.RawMessage(emptyScene)}}
	_, err = s.CreateTeam(ctx, "member", workspace, create)
	codeIs(t, err, "NOT_FOUND")
	_, err = s.CreateTeam(ctx, "owner", workspace, create)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateTeam(ctx, "owner", workspace, create); err != nil {
		t.Fatal(err)
	}
	prior := r.versions[0].ID
	notes := json.RawMessage(`{"version":1,"elements":[],"notes":[{"id":"n1","text":"Keep these notes"}]}`)
	save := SaveCommand{CanvasID: id, ExpectedRevision: 1, Mutation: Mutation{ID: uuid.NewString(), Payload: notes}}
	_, err = s.SaveTeam(ctx, "member", workspace, save)
	codeIs(t, err, "NOT_FOUND")
	if _, err = s.SaveTeam(ctx, "owner", workspace, save); err != nil {
		t.Fatal(err)
	}
	cmd := MoveCommand{RevisionCommand: RevisionCommand{CanvasID: id, ExpectedRevision: 2, MutationID: uuid.NewString()}, FolderID: shared, ExpectedVisibility: "public"}
	_, err = s.MoveTeam(ctx, "member", workspace, cmd)
	codeIs(t, err, "NOT_FOUND")
	wrongVisibility := cmd
	wrongVisibility.ExpectedVisibility = "private"
	_, err = s.MoveTeam(ctx, "owner", workspace, wrongVisibility)
	codeIs(t, err, "CANVAS_FOLDER_VISIBILITY_CONFLICT")
	stale := cmd
	stale.ExpectedRevision = 1
	_, err = s.MoveTeam(ctx, "owner", workspace, stale)
	codeIs(t, err, "CANVAS_REVISION_CONFLICT")
	r.failActivity = true
	if _, err = s.MoveTeam(ctx, "owner", workspace, cmd); err == nil || r.row.Revision != 2 || len(r.versions) != 1 {
		t.Fatal("failed activity committed a placement or checkpoint")
	}
	r.failActivity = false
	moved, err := s.MoveTeam(ctx, "owner", workspace, cmd)
	if err != nil || moved.Revision != 3 || *moved.FolderID != shared || moved.TeamSharedSinceRevision != 3 || moved.PayloadRevision != 2 {
		t.Fatalf("wrong move result: %+v %v", moved, err)
	}
	if _, err = s.MoveTeam(ctx, "owner", workspace, cmd); err != nil || len(r.versions) != 2 || len(r.activity) != 3 {
		t.Fatalf("move retry duplicated writes: %v", err)
	}
	_, _, err = s.ScopedRestore(ctx, "owner", workspace, RevisionCommand{CanvasID: id, ExpectedRevision: 3, MutationID: uuid.NewString()}, prior)
	codeIs(t, err, "CANVAS_RESTORE_PRIVATE_VERSION")
	renamed, err := s.RenameScoped(ctx, "owner", workspace, RevisionCommand{CanvasID: id, ExpectedRevision: 3, MutationID: uuid.NewString()}, " Plans ")
	if err != nil || renamed.Title != "Plans" || r.versions[2].Reason != domain.Renamed {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	_, scene, err := s.ScopedPreviewVersion(ctx, "owner", workspace, id, r.versions[2].ID)
	if err != nil || string(scene) != string(notes) {
		t.Fatal("rename did not checkpoint the notes")
	}
	cmd.FolderID, cmd.ExpectedVisibility, cmd.ExpectedRevision, cmd.MutationID = private, "private", 4, uuid.NewString()
	if _, err = s.MoveTeam(ctx, "owner", workspace, cmd); err != nil {
		t.Fatal(err)
	}
	_, scene, err = s.ScopedRestore(ctx, "owner", workspace, RevisionCommand{CanvasID: id, ExpectedRevision: 5, MutationID: uuid.NewString()}, prior)
	if err != nil || string(scene) != emptyScene {
		t.Fatalf("private restore: %s %v", scene, err)
	}
}
