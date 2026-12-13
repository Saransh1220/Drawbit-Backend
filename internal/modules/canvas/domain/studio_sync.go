package domain

const (
	StudioMaxUpdates        = 16_384
	StudioMaxUpdateBytes    = 128 * 1024
	StudioMaxLogBytes       = 24 * 1024 * 1024
	StudioMaxAwarenessBytes = 48 * 1024
)

type StudioUpdate struct {
	Sequence   int
	ID         string
	Ciphertext []byte
}

type StudioCheckpoint struct {
	Through    int
	Ciphertext []byte
}
