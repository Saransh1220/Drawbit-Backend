package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const StudioMaxCiphertext = 1_200_028
const StudioRoomsPerHost = 5
const StudioGuestsPerRoom = 12

type StudioSource struct {
	CanvasID    string
	WorkspaceID *string
	Revision    int64
}

type StudioCreate struct {
	ID, HostID    string
	Source        StudioSource
	IncludesNotes bool
	Ciphertext    []byte
	HostDigest    []byte
	LinkDigest    [32]byte
}

type StudioManager struct {
	AccountID string
	Digest    []byte
}

type StudioRoom struct {
	ID             string    `json:"roomId"`
	LinkGeneration int       `json:"linkGeneration"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type StudioGuest struct {
	ID         string    `json:"participantId"`
	PresenceID string    `json:"presenceId,omitempty"`
	Name       string    `json:"displayName"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

type StudioJoin struct {
	RoomID                       string
	Name                         string
	PresenceID                   string
	ReplayRequested              bool
	LinkDigest, CredentialDigest [32]byte
}

type StudioGuestView struct {
	RoomID         string      `json:"roomId"`
	Guest          StudioGuest `json:"participant"`
	IncludesNotes  bool        `json:"includesNotes"`
	SealedSnapshot string      `json:"sealedSnapshot,omitempty"`
	ReplayFloor    int         `json:"-"`
}

func StudioSecretDigest(secret string) ([32]byte, bool) {
	var empty [32]byte
	if len(secret) != 43 {
		return empty, false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	if err != nil || len(decoded) != 32 {
		return empty, false
	}
	return sha256.Sum256(decoded), true
}

func DecodeStudioSnapshot(encoded string) ([]byte, bool) {
	if len(encoded) < base64.RawURLEncoding.EncodedLen(29) || len(encoded) > base64.RawURLEncoding.EncodedLen(StudioMaxCiphertext) {
		return nil, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	return data, err == nil && len(data) >= 29 && len(data) <= StudioMaxCiphertext
}

func StudioDisplayName(input string) (string, bool) {
	name := strings.TrimSpace(input)
	if !utf8.ValidString(name) || name == "" || utf8.RuneCountInString(name) > 60 {
		return "", false
	}
	return name, !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control)
	})
}
