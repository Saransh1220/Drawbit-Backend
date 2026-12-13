package domain

import "errors"

const (
	StudioMaxUpdates        = 16_384
	StudioMaxSequence       = 65_536
	StudioMaxUpdateBytes    = 128 * 1024
	StudioMaxLogBytes       = 24 * 1024 * 1024
	StudioMaxAwarenessBytes = 48 * 1024
)

var ErrStudioReplayPosition = errors.New("studio replay position requires a checkpoint")
var ErrStudioReplayUpgrade = errors.New("studio editor must support trimmed replay")

type StudioUpdate struct {
	Sequence   int
	ID         string
	Ciphertext []byte
}

type StudioCheckpoint struct {
	Through    int
	Ciphertext []byte
	Base       int
	BaseDigest []byte
}
