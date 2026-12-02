package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestCanvasEnvelope(t *testing.T) {
	key := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	old, err := NewKeyring("old", key(1), "")
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := NewKeyring("new", key(2), `{"old":"`+key(1)+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	clear, aad := []byte("notes and elements"), []byte("format|old|canvas|revision|slot")
	sealed, err := old.Seal(aad, clear)
	if err != nil {
		t.Fatal(err)
	}
	other, err := old.Seal(aad, clear)
	if err != nil || other == sealed {
		t.Fatal("fresh nonce was not used")
	}
	if output, err := rotated.Open("old", sealed, aad, len(clear)); err != nil || !bytes.Equal(output, clear) {
		t.Fatalf("rotation round trip: %q %v", output, err)
	}
	for _, variant := range []struct {
		name, key, ciphertext string
		aad                   []byte
		max                   int
	}{
		{"wrong key", "new", sealed, aad, len(clear)},
		{"missing key", "missing", sealed, aad, len(clear)},
		{"wrong canvas", "old", sealed, []byte("format|old|other|revision|slot"), len(clear)},
		{"wrong revision", "old", sealed, []byte("format|old|canvas|other|slot"), len(clear)},
		{"wrong slot", "old", sealed, []byte("format|old|canvas|revision|other"), len(clear)},
		{"invalid base64", "old", "@@@@", aad, len(clear)},
		{"truncated", "old", "AA==", aad, len(clear)},
		{"oversize", "old", sealed, aad, len(clear) - 1},
	} {
		t.Run(variant.name, func(t *testing.T) {
			if _, err := rotated.Open(variant.key, variant.ciphertext, variant.aad, variant.max); err == nil {
				t.Fatal("accepted invalid envelope")
			}
		})
	}
	raw, _ := base64.StdEncoding.DecodeString(sealed)
	for _, index := range []int{0, 13, len(raw) - 1} {
		raw[index] ^= 1
		if _, err := rotated.Open("old", base64.StdEncoding.EncodeToString(raw), aad, len(clear)); err == nil {
			t.Fatal("tampering was accepted")
		}
		raw[index] ^= 1
	}
	oldMAC, err := old.Fingerprint("old", clear)
	if err != nil {
		t.Fatal(err)
	}
	replayMAC, _ := rotated.Fingerprint("old", clear)
	newMAC, _ := rotated.Fingerprint("new", clear)
	if !bytes.Equal(oldMAC, replayMAC) || bytes.Equal(oldMAC, newMAC) {
		t.Fatal("mutation key rotation lost or reused a fingerprint")
	}
	if _, err := rotated.Fingerprint("removed", clear); err == nil {
		t.Fatal("fingerprint used a missing key")
	}
}

func TestAES256GCMVector(t *testing.T) {
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := gcm.Seal(nil, make([]byte, 12), nil, nil)
	if hex.EncodeToString(encrypted) != "530f8afbc74536b9a963b4f1c4cb738b" {
		t.Fatalf("unexpected AES-256-GCM tag: %x", encrypted)
	}
}
