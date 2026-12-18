package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

const emptyScene = `{"version":1,"elements":[],"notes":[]}`

func TestPrivateViewerScopeValidation(t *testing.T) {
	service := &Service{}
	ctx := context.Background()
	actor, workspace, canvas := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err := service.ListPrivateViewers(ctx, actor, workspace, "bad-id")
	codeIs(t, err, "NOT_FOUND")
	codeIs(t, service.SetPrivateViewer(ctx, actor, workspace, canvas, actor, true), "NOT_FOUND")
	codeIs(t, service.SetPrivateViewer(ctx, actor, workspace, canvas, "bad-id", false), "NOT_FOUND")
}

func codeIs(t *testing.T, err error, code string) {
	t.Helper()
	var public *appErrors.AppError
	if !errors.As(err, &public) || public.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestSceneValidation(t *testing.T) {
	m := Mutation{ID: uuid.NewString(), Payload: json.RawMessage(emptyScene)}
	cmd := CreateCommand{CanvasID: uuid.NewString(), Mutation: m}
	normalized, err := NormalizeCreate(cmd)
	if err != nil || normalized.Title != "Untitled scene" {
		t.Fatalf("%+v: %v", normalized, err)
	}
	cmd.Title = "  " + strings.Repeat("🖍", 100) + "  "
	normalized, err = NormalizeCreate(cmd)
	if err != nil || normalized.Title != strings.TrimSpace(cmd.Title) {
		t.Fatal("Unicode title was rejected")
	}
	cmd.Title += "x"
	_, err = NormalizeCreate(cmd)
	codeIs(t, err, "CANVAS_VALIDATION")
	placement := "personal"
	cmd.WorkspaceID = &placement
	_, err = NormalizeCreate(cmd)
	codeIs(t, err, "CANVAS_VALIDATION")

	for _, jsonScene := range []string{
		`{}`, `{"version":2,"elements":[],"notes":[]}`, `{"version":1,"elements":null,"notes":[]}`,
		`{"version":1,"elements":[]}`, `{"version":1,"elements":[],"notes":[null]}`,
		emptyScene + "{}", `{"version":1,"elements":[],"notes":[],"other":true}`,
	} {
		m.Payload = json.RawMessage(jsonScene)
		_, err := normalizeMutation(m)
		codeIs(t, err, "CANVAS_VALIDATION")
	}
	m.Payload = json.RawMessage(emptyScene)
	for _, rev := range []int64{-1, 0, domain.MaxRevision + 1} {
		_, err = NormalizeSave(SaveCommand{CanvasID: cmd.CanvasID, ExpectedRevision: rev, Mutation: m})
		codeIs(t, err, "CANVAS_VALIDATION")
	}
	_, err = NormalizeSave(SaveCommand{CanvasID: "bad", ExpectedRevision: 1, Mutation: m})
	codeIs(t, err, "NOT_FOUND")
	m.ClientID = "bad client"
	_, err = normalizeMutation(m)
	codeIs(t, err, "CANVAS_VALIDATION")
	m.ClientID = "tab-1_ok"
	m.ID = "bad id"
	_, err = normalizeMutation(m)
	codeIs(t, err, "CANVAS_VALIDATION")

	m.ID = uuid.NewString()
	prefix, suffix := `{"version":1,"elements":[],"notes":[{"id":"note","text":"`, `"}]}`
	rest := MaxSceneBytes - len(prefix) - len(suffix)
	m.Payload = json.RawMessage(prefix + strings.Repeat("🖍", rest/4) + strings.Repeat("x", rest%4) + suffix)
	if len(m.Payload) != MaxSceneBytes {
		t.Fatal("bad boundary fixture")
	}
	if _, err := normalizeMutation(m); err != nil {
		t.Fatal(err)
	}
	m.Payload = append(m.Payload, ' ')
	_, err = normalizeMutation(m)
	codeIs(t, err, "CANVAS_PAYLOAD_TOO_LARGE")
}

type canvasMemory struct {
	TeamRepository
	TeamWriteTransaction
	AssetRepository
	account      *auth.User
	row          domain.Drawing
	versions     []domain.Version
	now          time.Time
	failSnapshot bool
	teamID       string
	folders      map[string]string
	activity     []string
	failActivity bool
	due          *time.Time
}

func (r *canvasMemory) LockStudioResult(context.Context, string, string, string, *string, int64) (bool, error) {
	return false, ErrMissing
}

func (r *canvasMemory) LastCheckpoint(context.Context, string) (time.Time, error) {
	if len(r.versions) == 0 {
		return time.Time{}, nil
	}
	return r.versions[len(r.versions)-1].CreatedAt, nil
}

func (r *canvasMemory) ScheduleCheckpoint(_ context.Context, _ domain.Metadata, due *time.Time) error {
	r.due = due
	return nil
}

func (r *canvasMemory) DueCheckpoints(context.Context, int) ([]domain.DueCheckpoint, error) {
	if r.due == nil || r.due.After(r.now) {
		return nil, nil
	}
	return []domain.DueCheckpoint{{OwnerID: r.row.OwnerID, CanvasID: r.row.ID}}, nil
}

func (r *canvasMemory) LockDueDrawing(ctx context.Context, account, id string) (domain.Drawing, error) {
	if r.due == nil || r.due.After(r.now) {
		return domain.Drawing{}, ErrMissing
	}
	return r.Open(ctx, account, id)
}

func (r *canvasMemory) Transact(ctx context.Context, fn func(Transaction) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	working := *r
	if err := fn(&working); err != nil {
		return err
	}
	*r = working
	return nil
}
func (r *canvasMemory) Open(_ context.Context, owner, id string) (domain.Drawing, error) {
	if r.row.OwnerID != owner || r.row.ID != id {
		return domain.Drawing{}, ErrMissing
	}
	return r.row, nil
}
func (r *canvasMemory) List(_ context.Context, owner string, _ domain.PageQuery) ([]domain.Metadata, error) {
	if r.row.OwnerID != owner {
		return nil, nil
	}
	return []domain.Metadata{r.row.Metadata}, nil
}
func (r *canvasMemory) LockAccount(context.Context, string) (*auth.User, error) {
	return r.account, nil
}
func (r *canvasMemory) LockDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return r.Open(ctx, owner, id)
}

func (r *canvasMemory) LockLifecycleDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return r.Open(ctx, owner, id)
}

func (r *canvasMemory) History(_ context.Context, owner, _, id, _ string, _ int) ([]domain.Version, error) {
	if owner != r.row.OwnerID || id != r.row.ID {
		return nil, ErrMissing
	}
	return r.versions, nil
}

func (r *canvasMemory) FindVersion(_ context.Context, drawingID, versionID string) (domain.Version, error) {
	for _, v := range r.versions {
		if v.ID == versionID && v.DrawingID == drawingID {
			return v, nil
		}
	}
	return domain.Version{}, ErrMissing
}

func (r *canvasMemory) ReadVersion(ctx context.Context, owner, _, drawingID, versionID string) (domain.Version, error) {
	if owner != r.row.OwnerID || drawingID != r.row.ID {
		return domain.Version{}, ErrMissing
	}
	return r.FindVersion(ctx, drawingID, versionID)
}

func (r *canvasMemory) RestoreDrawing(ctx context.Context, d domain.Drawing, prior int64) (domain.Metadata, error) {
	d.DeletedAt = nil
	return r.Save(ctx, d, prior, "", false)
}

func (r *canvasMemory) ChangeLifecycle(_ context.Context, d domain.Drawing, prior int64, deleting bool) (domain.Drawing, error) {
	if r.row.Revision != prior || r.row.DeletedAt != nil {
		return domain.Drawing{}, ErrMissing
	}
	d.UpdatedAt = r.now
	if deleting {
		d.DeletedAt = &d.UpdatedAt
	}
	r.row = d
	return d, nil
}
func (r *canvasMemory) Insert(_ context.Context, v domain.Drawing, _ string) (domain.Drawing, error) {
	if r.row.ID != "" {
		return domain.Drawing{}, ErrMissing
	}
	v.CreatedAt, v.UpdatedAt = r.now, r.now
	r.row = v
	return v, nil
}
func (r *canvasMemory) Save(_ context.Context, v domain.Drawing, prior int64, _ string, changed bool) (domain.Metadata, error) {
	if r.row.Revision != prior || r.row.OwnerID != v.OwnerID {
		return domain.Metadata{}, ErrMissing
	}
	v.UpdatedAt = r.now
	if changed {
		due := r.now.Add(domain.IdleCheckpointDelay)
		r.due = &due
	}
	r.row = v
	return v.Metadata, nil
}
func (r *canvasMemory) InsertSnapshot(_ context.Context, v domain.Version) error {
	if r.failSnapshot {
		return errors.New("snapshot error")
	}
	r.versions = append(r.versions, v)
	return nil
}

func TestSaveTransactionAndReplay(t *testing.T) {
	r := &canvasMemory{now: time.Unix(12345, 0)}
	keys, err := crypto.NewKeyring("tests", base64.StdEncoding.EncodeToString(make([]byte, 32)), "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(r, keys)
	create := CreateCommand{CanvasID: uuid.NewString(), Title: "Draft", Mutation: Mutation{ID: uuid.NewString(), Payload: json.RawMessage(emptyScene)}}
	_, err = s.Create(t.Context(), "owner", create)
	codeIs(t, err, "UNAUTHORIZED")
	name := "Owner"
	r.account = &auth.User{ID: "owner", DisplayName: &name, SubscriptionTier: auth.TierPlus, SubscriptionStatus: auth.StatusTrialing}
	r.failSnapshot = true
	if ack, err := s.Create(t.Context(), "owner", create); err == nil || ack.Revision != 0 || r.row.ID != "" {
		t.Fatal("failed snapshot committed a create")
	}
	r.failSnapshot = false
	created, err := s.Create(t.Context(), "owner", create)
	if err != nil || created.Revision != 1 || len(r.versions) != 1 {
		t.Fatalf("create: %+v %v", created, err)
	}
	if repeat, err := s.Create(t.Context(), "owner", create); err != nil || repeat != created {
		t.Fatal("create retry changed metadata")
	}
	_, err = s.Create(t.Context(), "other", create)
	codeIs(t, err, "CANVAS_MUTATION_CONFLICT")
	_, _, err = s.Open(t.Context(), "other", create.CanvasID)
	codeIs(t, err, "NOT_FOUND")
	_, _, err = s.Open(t.Context(), "owner", "bad")
	codeIs(t, err, "NOT_FOUND")
	opened, clear, err := s.Open(t.Context(), "owner", create.CanvasID)
	if err != nil || opened != created || string(clear) != emptyScene {
		t.Fatal("open did not round trip")
	}
	rows, err := s.List(t.Context(), "owner", domain.PageQuery{Limit: 50})
	if err != nil || len(rows) != 1 || rows[0] != created {
		t.Fatal("list did not return metadata")
	}

	scene2 := `{"version":1,"elements":[],"notes":[{"id":"n1","text":"note"}]}`
	save := SaveCommand{CanvasID: create.CanvasID, ExpectedRevision: 1, Mutation: Mutation{ID: uuid.NewString(), Payload: json.RawMessage(scene2)}}
	_, err = s.Save(t.Context(), "other", save)
	codeIs(t, err, "NOT_FOUND")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Save(ctx, "owner", save); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
	r.now = r.now.Add(time.Millisecond)
	updated, err := s.Save(t.Context(), "owner", save)
	if err != nil || updated.Revision != 2 || len(r.versions) != 1 || r.due == nil {
		t.Fatalf("rapid save should update the live scene and schedule an idle checkpoint: %+v %v", updated, err)
	}
	if repeat, err := s.Save(t.Context(), "owner", save); err != nil || repeat != updated {
		t.Fatal("save retry changed metadata")
	}
	sameID := save
	sameID.Payload = json.RawMessage(emptyScene)
	_, err = s.Save(t.Context(), "owner", sameID)
	codeIs(t, err, "CANVAS_MUTATION_CONFLICT")
	sameID.ID = uuid.NewString()
	_, err = s.Save(t.Context(), "owner", sameID)
	codeIs(t, err, "CANVAS_REVISION_CONFLICT")

	r.now = r.now.Add(domain.ActiveCheckpointInterval)
	sameID.ExpectedRevision = 2
	r.failSnapshot = true
	if _, err := s.Save(t.Context(), "owner", sameID); err == nil || r.row.Revision != 2 {
		t.Fatal("failed version did not roll back")
	}
	r.failSnapshot = false
	if ack, err := s.Save(t.Context(), "owner", sameID); err != nil || ack.Revision != 3 || len(r.versions) != 2 || r.due != nil {
		t.Fatalf("interval save missed its snapshot: %+v %v", ack, err)
	}
	r.now = r.now.Add(time.Minute)
	noOp := sameID
	noOp.ID, noOp.ExpectedRevision = uuid.NewString(), 3
	if ack, err := s.Save(t.Context(), "owner", noOp); err != nil || ack.Revision != 4 || len(r.versions) != 2 {
		t.Fatalf("no-op snapshot: %+v %v", ack, err)
	}
	r.account.SubscriptionStatus = auth.StatusCanceled
	_, err = s.Save(t.Context(), "owner", sameID)
	codeIs(t, err, "PLUS_REQUIRED")
	r.row.Ciphertext = r.versions[0].Ciphertext
	if _, _, err := s.Open(t.Context(), "owner", create.CanvasID); err == nil {
		t.Fatal("snapshot authenticated as live payload")
	}
}

func TestLifecycleRollsBackWhenSnapshotFails(t *testing.T) {
	keys, err := crypto.NewKeyring("tests", base64.StdEncoding.EncodeToString(make([]byte, 32)), "")
	if err != nil {
		t.Fatal(err)
	}
	repo := &canvasMemory{
		now:     time.Unix(12345, 0),
		account: &auth.User{ID: "owner", SubscriptionTier: auth.TierPlus, SubscriptionStatus: auth.StatusActive},
	}
	service := NewService(repo, keys)
	canvas, err := service.Create(t.Context(), "owner", CreateCommand{
		CanvasID: uuid.NewString(), Title: "Original",
		Mutation: Mutation{ID: uuid.NewString(), Payload: json.RawMessage(emptyScene)},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := RevisionCommand{CanvasID: canvas.ID, MutationID: uuid.NewString(), ExpectedRevision: 1}
	originalReceipt := repo.row.Receipt.ID
	repo.failSnapshot = true
	if _, err := service.Rename(t.Context(), "owner", cmd, "Updated"); err == nil ||
		repo.row.Title != "Original" || repo.row.Revision != 1 || repo.row.Receipt.ID != originalReceipt {
		t.Fatal("failed rename changed the canvas")
	}
	if _, err := service.Delete(t.Context(), "owner", cmd); err == nil ||
		repo.row.DeletedAt != nil || repo.row.Revision != 1 || repo.row.Receipt.ID != originalReceipt {
		t.Fatal("failed delete changed the canvas")
	}
	repo.failSnapshot = false
	deleted, err := service.Delete(t.Context(), "owner", cmd)
	if err != nil || deleted.DeletedAt == nil || deleted.Revision != 2 || len(repo.versions) != 2 {
		t.Fatalf("delete after rollback did not succeed: %v", err)
	}
}

func (r *canvasMemory) HasCanvasAssets(context.Context, string, []string) (bool, error) {
	return true, nil
}
