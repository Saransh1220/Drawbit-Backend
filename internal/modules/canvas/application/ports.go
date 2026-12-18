package application

import (
	"context"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
)

type Repository interface {
	TeamRepository
	AssetRepository
	Open(context.Context, string, string) (domain.Drawing, error)
	List(context.Context, string, domain.PageQuery) ([]domain.Metadata, error)
	History(context.Context, string, string, string, string, int) ([]domain.Version, error)
	ReadVersion(context.Context, string, string, string, string) (domain.Version, error)
	DueCheckpoints(context.Context, int) ([]domain.DueCheckpoint, error)
	Transact(context.Context, func(Transaction) error) error
}

type TeamRepository interface {
	ListPrivateViewers(context.Context, string, string, string) ([]string, error)
	SetPrivateViewer(context.Context, string, string, string, string, bool) error
	OpenTeam(context.Context, string, string, string) (domain.TeamMetadata, domain.Drawing, error)
	ListTeam(context.Context, string, string, string, domain.PageQuery) ([]domain.TeamMetadata, error)
	TeamHistoryDrawing(context.Context, string, string, string) (domain.Drawing, error)
}

type AssetRepository interface {
	ReadAsset(context.Context, string, string) (domain.Asset, error)
	CanAccessPersonalAsset(context.Context, string, string) (bool, error)
	CanReadTeamAsset(context.Context, string, string, string) (bool, error)
	StageAssetObject(context.Context, string) error
	TransactAsset(context.Context, func(AssetTransaction) error) error
}

type AssetTransaction interface {
	Transaction
	ReadAsset(context.Context, string, string) (domain.Asset, error)
	CountCanvasAssets(context.Context, string) (int, error)
	PublishAsset(context.Context, domain.Asset) error
}

type Transaction interface {
	TeamWriteTransaction
	LockStudioResult(context.Context, string, string, string, *string, int64) (bool, error)
	HasCanvasAssets(context.Context, string, []string) (bool, error)
	LockAccount(context.Context, string) (*auth.User, error)
	LockDrawing(context.Context, string, string) (domain.Drawing, error)
	LockLifecycleDrawing(context.Context, string, string) (domain.Drawing, error)
	ChangeLifecycle(context.Context, domain.Drawing, int64, bool) (domain.Drawing, error)
	FindVersion(context.Context, string, string) (domain.Version, error)
	RestoreDrawing(context.Context, domain.Drawing, int64) (domain.Metadata, error)
	Insert(context.Context, domain.Drawing, string) (domain.Drawing, error)
	Save(context.Context, domain.Drawing, int64, string, bool) (domain.Metadata, error)
	InsertSnapshot(context.Context, domain.Version) error
	LastCheckpoint(context.Context, string) (time.Time, error)
	ScheduleCheckpoint(context.Context, domain.Metadata, *time.Time) error
	LockDueDrawing(context.Context, string, string) (domain.Drawing, error)
}

type TeamWriteTransaction interface {
	RecordTeamCanvasActivity(context.Context, domain.TeamMetadata, string, string) error
	LockOwnedWorkspace(context.Context, string, string) error
	TeamWorkspaceOwner(context.Context, string, string) (string, error)
	TeamEditorName(context.Context, string, string) (*string, error)
	LockTeamFolder(context.Context, string, string) (string, error)
	LockTeamDrawing(context.Context, string, string, string) (domain.Drawing, error)
	LockTeamLifecycleDrawing(context.Context, string, string, string) (domain.Drawing, error)
	LockDueTeamDrawing(context.Context, string, string, string) (domain.Drawing, error)
	DeleteTeamDrawing(context.Context, domain.Drawing, int64) (domain.Drawing, error)
	MoveTeamDrawing(context.Context, domain.Drawing, int64, string) (domain.Drawing, error)
	SaveTeamDrawing(context.Context, domain.Drawing, int64, string) (domain.Metadata, error)
}

type ObjectStore interface {
	PutObject(ctx context.Context, key string, data []byte, contentType string) error
	GetObject(ctx context.Context, key string) ([]byte, error)
	DeleteObject(ctx context.Context, key string) error
}

type Encryption interface {
	ActiveID() string
	Seal(aad, plaintext []byte) (string, error)
	Open(keyID, ciphertext string, aad []byte, maxPlaintext int) ([]byte, error)
	Fingerprint(keyID string, input []byte) ([]byte, error)
}
