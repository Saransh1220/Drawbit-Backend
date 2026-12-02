package application

import (
	"context"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
)

type Repository interface {
	Open(context.Context, string, string) (domain.Drawing, error)
	List(context.Context, string, domain.PageQuery) ([]domain.Metadata, error)
	Transact(context.Context, func(Transaction) error) error
}

type Transaction interface {
	LockAccount(context.Context, string) (*auth.User, error)
	LockDrawing(context.Context, string, string) (domain.Drawing, error)
	Insert(context.Context, domain.Drawing, string) (domain.Drawing, error)
	Save(context.Context, domain.Drawing, int64, string) (domain.Metadata, error)
	LastSnapshot(context.Context, string) (time.Time, error)
	InsertSnapshot(context.Context, domain.Version) error
}

type Encryption interface {
	ActiveID() string
	Seal(aad, plaintext []byte) (string, error)
	Open(keyID, ciphertext string, aad []byte, maxPlaintext int) ([]byte, error)
	Fingerprint(keyID string, input []byte) ([]byte, error)
}
