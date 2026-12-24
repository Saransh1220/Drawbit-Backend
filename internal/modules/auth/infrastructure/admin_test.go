package infrastructure

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSetAdminByEmailAndListAdmins(t *testing.T) {
	url := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("requires migrated test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	realID, anonID := uuid.NewString(), uuid.NewString()
	realEmail := "qa-admin-" + uuid.NewString()[:8] + "@example.test"
	anonEmail := "qa-anon-" + uuid.NewString()[:8] + "@example.test"
	_, err = pool.Exec(ctx, `
		INSERT INTO users (id, email, is_admin, is_anonymous) VALUES
			($1, $2, false, false),
			($3, $4, false, true)
	`, realID, realEmail, anonID, anonEmail)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id IN ($1,$2)", realID, anonID)

	repo := NewPostgresUserRepository(pool)

	found, isAnon, err := repo.SetAdminByEmail(ctx, "missing-"+realEmail, true)
	if err != nil || found || isAnon {
		t.Fatalf("expected missing user, got found=%v isAnon=%v err=%v", found, isAnon, err)
	}
	found, isAnon, err = repo.SetAdminByEmail(ctx, anonEmail, true)
	if err != nil || !found || !isAnon {
		t.Fatalf("expected anonymous refusal, got found=%v isAnon=%v err=%v", found, isAnon, err)
	}
	found, isAnon, err = repo.SetAdminByEmail(ctx, "  "+realEmail+" ", true)
	if err != nil || !found || isAnon {
		t.Fatalf("expected promote success, got found=%v isAnon=%v err=%v", found, isAnon, err)
	}
	admins, err := repo.ListAdmins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sawReal bool
	for _, a := range admins {
		if a.ID == realID {
			sawReal = true
		}
		if a.ID == anonID {
			t.Fatal("anonymous account must never be listed as admin")
		}
	}
	if !sawReal {
		t.Fatal("expected promoted admin in ListAdmins")
	}
	if found, isAnon, err := repo.SetAdminByEmail(ctx, realEmail, false); err != nil || !found || isAnon {
		t.Fatalf("expected revoke success, got found=%v isAnon=%v err=%v", found, isAnon, err)
	}
}
