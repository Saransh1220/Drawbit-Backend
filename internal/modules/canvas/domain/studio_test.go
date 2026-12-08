package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestStudioCapabilityAndSnapshotFraming(t *testing.T) {
	raw := bytes.Repeat([]byte{7}, 32)
	text := base64.RawURLEncoding.EncodeToString(raw)
	if digest, ok := StudioSecretDigest(text); !ok || digest != sha256.Sum256(raw) {
		t.Fatal("canonical guest capability did not round-trip")
	}
	for _, invalid := range []string{"", text + "=", "!" + text[1:], text[:42] + "B"} {
		if _, ok := StudioSecretDigest(invalid); ok {
			t.Fatal("accepted an invalid capability")
		}
	}
	for _, size := range []int{28, 29, StudioMaxCiphertext, StudioMaxCiphertext + 1} {
		ciphertext := bytes.Repeat([]byte{7}, size)
		decoded, ok := DecodeStudioSnapshot(base64.RawURLEncoding.EncodeToString(ciphertext))
		if ok != (size >= 29 && size <= StudioMaxCiphertext) || (ok && !bytes.Equal(ciphertext, decoded)) {
			t.Fatalf("unexpected encrypted payload acceptance for length %d", size)
		}
	}
	if _, ok := DecodeStudioSnapshot(strings.Repeat("*", 39)); ok {
		t.Fatal("accepted malformed snapshot encoding")
	}
}

func TestStudioDisplayName(t *testing.T) {
	if name, ok := StudioDisplayName("  ദീപ  "); !ok || name != "ദീപ" {
		t.Fatal("display name was not normalized")
	}
	for _, name := range []string{"", "   ", "a\nb", "hello\u202E", strings.Repeat("字", 61), "\xff"} {
		if _, ok := StudioDisplayName(name); ok {
			t.Fatal("accepted invalid display name")
		}
	}
}
