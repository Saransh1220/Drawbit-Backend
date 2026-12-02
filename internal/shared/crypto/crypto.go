package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

const Format = "rest-aes-gcm-v1"

var (
	keyIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	errEnvelope  = errors.New("invalid canvas envelope")
)

type Keyring struct {
	active string
	keys   map[string][]byte
}

func decodeKey(id, value string) ([]byte, error) {
	if !keyIDPattern.MatchString(id) {
		return nil, errors.New("canvas key identifier must contain 1–64 letters, digits, underscores or hyphens")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(key) != 32 || base64.StdEncoding.EncodeToString(key) != value {
		return nil, errors.New("canvas key must be canonical standard Base64 encoding of 32 bytes")
	}
	return key, nil
}

func NewKeyring(active, encoded, previous string) (*Keyring, error) {
	key, err := decodeKey(active, encoded)
	if err != nil {
		return nil, err
	}
	ring := &Keyring{active: active, keys: map[string][]byte{active: key}}
	if previous == "" {
		return ring, nil
	}
	invalid := errors.New("DRAWBIT_AT_REST_DECRYPT_KEYS_JSON must be an object without duplicate or conflicting keys")
	decoder := json.NewDecoder(strings.NewReader(previous))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, invalid
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		id, ok := token.(string)
		if err != nil || !ok || seen[id] {
			return nil, invalid
		}
		seen[id] = true
		var value string
		if decoder.Decode(&value) != nil {
			return nil, invalid
		}
		old, err := decodeKey(id, value)
		if err != nil {
			return nil, err
		}
		if id == active && !bytes.Equal(key, old) {
			return nil, invalid
		}
		ring.keys[id] = old
	}
	if _, err := decoder.Token(); err != nil {
		return nil, invalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid
	}
	return ring, nil
}

func (r *Keyring) ActiveID() string { return r.active }

func (r *Keyring) gcm(id string) (cipher.AEAD, error) {
	b, err := aes.NewCipher(r.keys[id])
	if err != nil {
		return nil, errEnvelope
	}
	return cipher.NewGCMWithRandomNonce(b)
}

func (r *Keyring) Seal(aad, plaintext []byte) (string, error) {
	c, err := r.gcm(r.active)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(c.Seal(nil, nil, plaintext, aad)), nil
}

func (r *Keyring) Open(id, encoded string, aad []byte, maxPlaintext int) ([]byte, error) {
	c, err := r.gcm(id)
	if err != nil || len(encoded) > base64.StdEncoding.EncodedLen(maxPlaintext+c.Overhead()) {
		return nil, errEnvelope
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) < c.Overhead() || len(raw)-c.Overhead() > maxPlaintext {
		return nil, errEnvelope
	}
	plaintext, err := c.Open(nil, nil, raw, aad)
	if err != nil {
		return nil, errEnvelope
	}
	return plaintext, nil
}

func (r *Keyring) Fingerprint(id string, input []byte) ([]byte, error) {
	key := r.keys[id]
	if key == nil {
		return nil, errEnvelope
	}
	derive := hmac.New(sha256.New, key)
	derive.Write([]byte("drawbit:canvas:mutation-key:v1"))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	mac.Write(input)
	return mac.Sum(nil), nil
}
