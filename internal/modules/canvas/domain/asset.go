package domain

import "time"

const (
	MaxAssetBytes      = 4 << 20 // 4 MiB per compressed image asset
	MaxAssetsPerCanvas = 64
)

type Asset struct {
	CanvasID   string
	FileID     string
	MimeType   string
	ByteSize   int
	Width      int
	Height     int
	StorageKey string
	Ciphertext string
	KeyID      string
	CreatedAt  time.Time
}

func IsAllowedAssetMimeType(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/svg+xml":
		return true
	default:
		return false
	}
}

func IsValidFileID(fileID string) bool {
	if len(fileID) != 64 {
		return false
	}
	for i := 0; i < len(fileID); i++ {
		c := fileID[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
