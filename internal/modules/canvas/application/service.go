package application

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

var ErrMissing = errors.New("canvas or account not found")

type Service struct {
	repo  Repository
	keys  Encryption
	store ObjectStore
}

func NewService(repo Repository, keys Encryption) *Service {
	return &Service{repo: repo, keys: keys}
}

func (s *Service) SetObjectStore(store ObjectStore) {
	s.store = store
}

func CheckEntitlement(user *auth.User, err error) error {
	if errors.Is(err, ErrMissing) || (err == nil && user == nil) {
		return appErrors.NewUnauthorized("Account session is no longer valid")
	}
	if err != nil {
		return err
	}
	if !domain.CanUsePersonalCloud(user) {
		return &appErrors.AppError{Code: "PLUS_REQUIRED", Message: "Personal cloud canvases require Plus", HTTPStatus: http.StatusPaymentRequired}
	}
	return nil
}

func aad(key, canvasID, versionID string, revision int64) []byte {
	// A null version slot denotes the live drawing. JSON preserves typed field boundaries.
	var version *string
	if versionID != "" {
		version = &versionID
	}
	data, _ := json.Marshal([]any{crypto.Format, key, canvasID, version, revision})
	return data
}

func fingerprintInput(operation, owner, id, title string, revision int64, mutation Mutation) []byte {
	data, _ := json.Marshal([]any{operation, owner, id, title, revision, mutation.ID, mutation.ClientID, mutation.Payload})
	return data
}

func mutationConflict() error {
	return &appErrors.AppError{Code: "CANVAS_MUTATION_CONFLICT", Message: "Canvas mutation conflicts with an existing operation", HTTPStatus: http.StatusConflict}
}

func revisionConflict(meta domain.Metadata) error {
	return &appErrors.AppError{
		Code: "CANVAS_REVISION_CONFLICT", Message: "Canvas was updated in another session", HTTPStatus: http.StatusConflict,
		Details: map[string]int64{"revision": meta.Revision, "updatedAt": meta.UpdatedAt.UnixMilli()},
	}
}

func (s *Service) authorizeWrite(ctx context.Context, tx Transaction, owner string) (*auth.User, error) {
	account, err := tx.LockAccount(ctx, owner)
	return account, CheckEntitlement(account, err)
}

func (s *Service) matches(receipt domain.Receipt, operation, owner string, input []byte) (bool, error) {
	if receipt.Operation != operation || receipt.ActorID != owner {
		return false, nil
	}
	mac, err := s.keys.Fingerprint(receipt.KeyID, input)
	return hmac.Equal(mac, receipt.MAC), err
}

func (s *Service) seal(d *domain.Drawing, operation, owner string, input []byte, mutation Mutation) error {
	d.KeyID = s.keys.ActiveID()
	sealed, err := s.keys.Seal(aad(d.KeyID, d.ID, "", d.PayloadRevision), mutation.Payload)
	if err != nil {
		return err
	}
	mac, err := s.keys.Fingerprint(d.KeyID, input)
	if err != nil {
		return err
	}
	d.Ciphertext = sealed
	d.Receipt = domain.Receipt{ID: mutation.ID, Operation: operation, ActorID: owner, KeyID: d.KeyID, MAC: mac}
	return nil
}

func (s *Service) snapshot(ctx context.Context, tx Transaction, meta domain.Metadata, reason domain.SnapshotReason, payload []byte) error {
	return s.snapshotScoped(ctx, tx, meta, nil, reason, payload, meta.OwnerID)
}

func (s *Service) snapshotScoped(ctx context.Context, tx Transaction, meta domain.Metadata, workspace *string, reason domain.SnapshotReason, payload []byte, actor string) error {
	version := domain.Version{
		ID: uuid.NewString(), DrawingID: meta.ID, Title: meta.Title, ActorID: actor,
		KeyID: s.keys.ActiveID(), SourceRevision: meta.Revision, Reason: reason, CreatedAt: meta.UpdatedAt, WorkspaceID: workspace,
	}
	if meta.EditorName != nil {
		version.ActorName = *meta.EditorName
	}
	return s.writeCheckpoint(ctx, tx, meta, version, payload)
}

func (s *Service) writeCheckpoint(ctx context.Context, tx Transaction, meta domain.Metadata, version domain.Version, payload []byte) error {
	var err error
	version.Ciphertext, err = s.keys.Seal(aad(version.KeyID, version.DrawingID, version.ID, version.SourceRevision), payload)
	if err != nil {
		return err
	}
	if err := tx.InsertSnapshot(ctx, version); err != nil {
		return err
	}
	return tx.ScheduleCheckpoint(ctx, meta, nil)
}

func (s *Service) Create(ctx context.Context, owner string, cmd CreateCommand) (domain.Metadata, error) {
	cmd, err := NormalizeCreate(cmd)
	if err != nil {
		return domain.Metadata{}, err
	}
	input := fingerprintInput("create", owner, cmd.CanvasID, cmd.Title, 0, cmd.Mutation)
	var ack domain.Metadata
	err = s.repo.Transact(ctx, func(tx Transaction) error {
		user, err := s.authorizeWrite(ctx, tx, owner)
		if err != nil {
			return err
		}
		d := domain.Drawing{Metadata: domain.Metadata{
			ID: cmd.CanvasID, OwnerID: owner, CreatorID: owner, Title: cmd.Title,
			Revision: 1, CreatorName: user.DisplayName, EditorName: user.DisplayName,
		}, PayloadRevision: 1, Visibility: "private", EncryptionMode: "rest"}
		if err := requireCanvasAssets(ctx, tx, d.ID, cmd.Payload); err != nil {
			return err
		}
		if err := s.seal(&d, "create", owner, input, cmd.Mutation); err != nil {
			return err
		}
		saved, err := tx.Insert(ctx, d, cmd.ClientID)
		if errors.Is(err, ErrMissing) {
			existing, err := tx.LockDrawing(ctx, owner, cmd.CanvasID)
			if errors.Is(err, ErrMissing) {
				return mutationConflict()
			}
			if err != nil {
				return err
			}
			if !domain.CanAccessPersonal(owner, existing) || existing.Receipt.ID != cmd.ID {
				return mutationConflict()
			}
			matches, err := s.matches(existing.Receipt, "create", owner, input)
			if err != nil {
				return err
			}
			if !matches {
				return mutationConflict()
			}
			ack = existing.Metadata
			return nil
		}
		if err != nil {
			return err
		}
		ack = saved.Metadata
		return s.snapshot(ctx, tx, ack, domain.Created, cmd.Payload)
	})
	if err != nil {
		return domain.Metadata{}, err
	}
	return ack, nil
}

func (s *Service) Save(ctx context.Context, owner string, cmd SaveCommand) (domain.Metadata, error) {
	cmd, err := NormalizeSave(cmd)
	if err != nil {
		return domain.Metadata{}, err
	}
	input := fingerprintInput("save", owner, cmd.CanvasID, cmd.StudioRoomID, cmd.ExpectedRevision, cmd.Mutation)
	var ack domain.Metadata
	err = s.repo.Transact(ctx, func(tx Transaction) error {
		user, err := s.authorizeWrite(ctx, tx, owner)
		if err != nil {
			return err
		}
		d, err := tx.LockDrawing(ctx, owner, cmd.CanvasID)
		if errors.Is(err, ErrMissing) || (err == nil && !domain.CanAccessPersonal(owner, d)) {
			return appErrors.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		if d.Receipt.ID == cmd.ID {
			matches, err := s.matches(d.Receipt, "save", owner, input)
			if err != nil {
				return err
			}
			if !matches {
				return mutationConflict()
			}
			ack = d.Metadata
			return nil
		}
		if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
			return revisionConflict(d.Metadata)
		}
		previous, err := s.keys.Open(d.KeyID, d.Ciphertext, aad(d.KeyID, d.ID, "", d.PayloadRevision), MaxSceneBytes)
		if err != nil {
			return err
		}
		if cmd.StudioRoomID != "" {
			if err := prepareStudioResult(ctx, tx, owner, nil, &cmd, previous); err != nil {
				return err
			}
		}
		d.Revision++
		d.PayloadRevision = d.Revision
		d.EditorName = user.DisplayName
		if err := requireCanvasAssets(ctx, tx, d.ID, cmd.Payload); err != nil {
			return err
		}
		if err := s.seal(&d, "save", owner, input, cmd.Mutation); err != nil {
			return err
		}
		changed := !bytes.Equal(previous, cmd.Payload)
		ack, err = tx.Save(ctx, d, cmd.ExpectedRevision, cmd.ClientID, changed)
		if err != nil {
			return err
		}
		if cmd.StudioRoomID != "" {
			return s.snapshotStudioResult(ctx, tx, ack, nil, cmd.Payload, owner)
		}
		if !changed {
			return nil
		}
		last, err := tx.LastCheckpoint(ctx, ack.ID)
		if err != nil {
			return err
		}
		if ack.UpdatedAt.Sub(last) >= domain.ActiveCheckpointInterval {
			return s.snapshot(ctx, tx, ack, domain.Autosaved, cmd.Payload)
		}
		return nil
	})
	if err != nil {
		return domain.Metadata{}, err
	}
	return ack, nil
}

func (s *Service) Open(ctx context.Context, owner, id string) (domain.Metadata, json.RawMessage, error) {
	if !UUID(id) {
		return domain.Metadata{}, nil, appErrors.NewNotFound("Canvas")
	}
	d, err := s.repo.Open(ctx, owner, id)
	if errors.Is(err, ErrMissing) || (err == nil && !domain.CanAccessPersonal(owner, d)) {
		return domain.Metadata{}, nil, appErrors.NewNotFound("Canvas")
	}
	if err != nil {
		return domain.Metadata{}, nil, err
	}
	payload, err := s.openPayload(d)
	if err != nil {
		return domain.Metadata{}, nil, err
	}
	return d.Metadata, payload, nil
}

func (s *Service) openPayload(d domain.Drawing) (json.RawMessage, error) {
	payload, err := s.keys.Open(d.KeyID, d.Ciphertext, aad(d.KeyID, d.ID, "", d.PayloadRevision), MaxSceneBytes)
	if err != nil || !json.Valid(payload) {
		return nil, errors.New("canvas payload unreadable")
	}
	return payload, nil
}

func (s *Service) List(ctx context.Context, owner string, query domain.PageQuery) ([]domain.Metadata, error) {
	return s.repo.List(ctx, owner, query)
}
