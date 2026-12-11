package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	"image/png"
	"strings"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"testing"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/google/uuid"
)

type assetMemory struct {
	canvasMemory
	assets       map[string]domain.Asset
	allowPerson  bool
	allowTeam    bool
	assetCounter int
}

func newAssetMemory() *assetMemory {
	return &assetMemory{
		assets:      make(map[string]domain.Asset),
		allowPerson: true,
		allowTeam:   true,
	}
}

func (m *assetMemory) PublishAsset(_ context.Context, asset domain.Asset) error {
	key := asset.CanvasID + ":" + asset.FileID
	if _, exists := m.assets[key]; !exists {
		m.assets[key] = asset
		m.assetCounter++
	}
	return nil
}

func (m *assetMemory) ReadAsset(_ context.Context, canvasID, fileID string) (domain.Asset, error) {
	asset, ok := m.assets[canvasID+":"+fileID]
	if !ok {
		return domain.Asset{}, ErrMissing
	}
	return asset, nil
}

func (m *assetMemory) CountCanvasAssets(_ context.Context, _ string) (int, error) {
	return m.assetCounter, nil
}

func (m *assetMemory) CanAccessPersonalAsset(_ context.Context, _, _ string) (bool, error) {
	return m.allowPerson, nil
}

func (m *assetMemory) StageAssetObject(context.Context, string) error { return nil }

func (m *assetMemory) TransactAsset(_ context.Context, fn func(AssetTransaction) error) error {
	return fn(m)
}

func makePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewNRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func (m *assetMemory) CanReadTeamAsset(_ context.Context, _, _, _ string) (bool, error) {
	return m.allowTeam, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestValidateAssetPayload(t *testing.T) {
	pngBytes := makePNG(t, 320, 240)
	validID := sha256Hex(pngBytes)

	mime, err := ValidateAssetPayload(validID, pngBytes)
	if err != nil || mime != "image/png" {
		t.Fatalf("expected valid png, got mime=%q err=%v", mime, err)
	}

	if _, err := ValidateAssetPayload("bad-id", pngBytes); err == nil {
		t.Fatal("expected error for invalid fileId")
	}

	otherID := sha256Hex([]byte("different"))
	if _, err := ValidateAssetPayload(otherID, pngBytes); err == nil {
		t.Fatal("expected error for digest mismatch")
	}

	exeBytes := []byte("MZ\x90\x00not-an-image")
	if _, err := ValidateAssetPayload(sha256Hex(exeBytes), exeBytes); err == nil {
		t.Fatal("expected error for non-image payload")
	}

	badSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := ValidateAssetPayload(sha256Hex(badSVG), badSVG); err == nil {
		t.Fatal("expected error for SVG with script tag")
	}

	onloadSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	if _, err := ValidateAssetPayload(sha256Hex(onloadSVG), onloadSVG); err == nil {
		t.Fatal("expected error for SVG with onload attribute")
	}

	cleanSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10"/></svg>`)
	if mime, err := ValidateAssetPayload(sha256Hex(cleanSVG), cleanSVG); err != nil || mime != "image/svg+xml" {
		t.Fatalf("expected clean svg to pass, got mime=%q err=%v", mime, err)
	}
}

func testKeyring(t *testing.T) *crypto.Keyring {
	t.Helper()
	keys, err := crypto.NewKeyring("tests", base64.StdEncoding.EncodeToString(make([]byte, 32)), "")
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

type memoryObjectStore struct {
	objects map[string][]byte
}

func newMemoryObjectStore() *memoryObjectStore {
	return &memoryObjectStore{objects: make(map[string][]byte)}
}

func (s *memoryObjectStore) PutObject(_ context.Context, key string, data []byte, _ string) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	s.objects[key] = cp
	return nil
}

func (s *memoryObjectStore) GetObject(_ context.Context, key string) ([]byte, error) {
	data, ok := s.objects[key]
	if !ok {
		return nil, ErrMissing
	}
	return data, nil
}

func (s *memoryObjectStore) DeleteObject(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

func TestUploadAndGetAssetRoundTrip(t *testing.T) {
	repo := newAssetMemory()
	keys := testKeyring(t)
	store := newMemoryObjectStore()
	service := NewService(repo, keys)
	service.SetObjectStore(store)

	canvasID := uuid.NewString()
	repo.account = &auth.User{ID: "user-1", SubscriptionTier: "Plus", SubscriptionStatus: "active"}
	repo.row.Metadata = domain.Metadata{ID: canvasID, OwnerID: "user-1"}
	pngBytes := makePNG(t, 320, 240)
	fileID := sha256Hex(pngBytes)

	uploaded, err := service.UploadAsset(context.Background(), "user-1", "", canvasID, fileID, 320, 240, pngBytes)
	if err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	expectedPrefix := "canvases/" + canvasID + "/assets/" + fileID + "/"
	if uploaded.MimeType != "image/png" || uploaded.Width != 320 || uploaded.Height != 240 || !strings.HasPrefix(uploaded.StorageKey, expectedPrefix) {
		t.Fatalf("unexpected asset metadata: %+v", uploaded)
	}
	if _, storedInR2 := store.objects[uploaded.StorageKey]; !storedInR2 {
		t.Fatalf("expected encrypted object in R2 at %s", uploaded.StorageKey)
	}
	if uploaded.Ciphertext != "" {
		t.Fatalf("expected empty database ciphertext when using R2")
	}

	// Idempotent re-upload should not increment asset count
	if _, err := service.UploadAsset(context.Background(), "user-1", "", canvasID, fileID, 320, 240, pngBytes); err != nil {
		t.Fatalf("idempotent upload failed: %v", err)
	}
	if repo.assetCounter != 1 {
		t.Fatalf("expected deduplicated count 1, got %d", repo.assetCounter)
	}

	got, plaintext, err := service.GetAsset(context.Background(), "user-1", "", canvasID, fileID)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if got.FileID != fileID || !bytes.Equal(plaintext, pngBytes) {
		t.Fatalf("decrypted payload mismatch")
	}

	// Unauthorized access returns not found
	repo.allowPerson = false
	if _, _, err := service.GetAsset(context.Background(), "other-user", "", canvasID, fileID); err == nil {
		t.Fatal("expected error for unauthorized asset access")
	}

	// Missing object store returns ASSET_STORAGE_UNAVAILABLE
	service.SetObjectStore(nil)
	repo.allowPerson = true
	_, _, err = service.GetAsset(context.Background(), "user-1", "", canvasID, fileID)
	codeIs(t, err, "ASSET_STORAGE_UNAVAILABLE")
}
