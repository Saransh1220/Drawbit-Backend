package domain

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MinAudioBytes           = 256
	MaxSTTLanguageBytes     = 16
	MaxSTTProviderBodyBytes = 64 << 10 // 64 KiB
	MaxSTTMultipartOverhead = 64 << 10 // 64 KiB for boundaries & small fields
	MaxTranscriptRunes      = MaxPromptRunes
)

var languageTagPattern = regexp.MustCompile(`^[a-z]{2}$`)

// AudioFormat represents a verified audio container detected from magic bytes.
type AudioFormat struct {
	Name      string
	Extension string
	MimeType  string
}

var (
	AudioFormatWebM = AudioFormat{Name: "webm", Extension: ".webm", MimeType: "audio/webm"}
	AudioFormatOgg  = AudioFormat{Name: "ogg", Extension: ".ogg", MimeType: "audio/ogg"}
	AudioFormatMP4  = AudioFormat{Name: "mp4", Extension: ".mp4", MimeType: "audio/mp4"}
	AudioFormatWAV  = AudioFormat{Name: "wav", Extension: ".wav", MimeType: "audio/wav"}
	AudioFormatFLAC = AudioFormat{Name: "flac", Extension: ".flac", MimeType: "audio/flac"}
	AudioFormatMP3  = AudioFormat{Name: "mp3", Extension: ".mp3", MimeType: "audio/mpeg"}
)

// TranscribeRequest is the validated input passed from the handler to TranscribeService.
type TranscribeRequest struct {
	Audio    []byte
	Format   AudioFormat
	Language string
}

// TranscribeResponse is returned inside the standard Drawbit success envelope.
type TranscribeResponse struct {
	Text     string `json:"text"`
	Language string `json:"language,omitempty"`
}

// CapabilitiesResponse reports server-side AI feature availability to authenticated clients.
type CapabilitiesResponse struct {
	AIEnabled          bool     `json:"aiEnabled"`
	STTEnabled         bool     `json:"sttEnabled"`
	NibEnabled         bool     `json:"nibEnabled"`
	PlaygroundEnabled  bool     `json:"playgroundEnabled,omitempty"`
	InterviewEnabled   bool     `json:"interviewEnabled,omitempty"`
	InterviewModes     []string `json:"interviewModes,omitempty"`
	AIProvider         string   `json:"aiProvider,omitempty"`
	PlaygroundProvider string   `json:"playgroundProvider,omitempty"`
}

// SniffAudioFormat verifies the container signature from leading magic bytes
// rather than trusting client-supplied filenames or MIME headers.
func SniffAudioFormat(data []byte) (AudioFormat, bool) {
	if len(data) < 12 {
		return AudioFormat{}, false
	}
	// WebM / Matroska EBML header
	if bytes.HasPrefix(data, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return AudioFormatWebM, true
	}
	// Ogg container
	if bytes.HasPrefix(data, []byte("OggS")) {
		return AudioFormatOgg, true
	}
	// MP4 / M4A ISO BMFF ("ftyp" at byte offset 4)
	if bytes.Equal(data[4:8], []byte("ftyp")) {
		return AudioFormatMP4, true
	}
	// WAV RIFF container
	if bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
		return AudioFormatWAV, true
	}
	// FLAC lossless stream
	if bytes.HasPrefix(data, []byte("fLaC")) {
		return AudioFormatFLAC, true
	}
	// MP3 with ID3 tag or MPEG frame sync
	if bytes.HasPrefix(data, []byte("ID3")) || (data[0] == 0xFF && (data[1]&0xE0) == 0xE0) {
		return AudioFormatMP3, true
	}
	return AudioFormat{}, false
}

// NormalizeLanguage validates an optional ISO 639-1 2-letter code.
// Returns "" when omitted; returns ok=false when malformed.
func NormalizeLanguage(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", true
	}
	if len(trimmed) > MaxSTTLanguageBytes {
		return "", false
	}
	// Accept BCP-47 region tags like "en-US" by normalizing to the base language subtag.
	if idx := strings.IndexAny(trimmed, "-_"); idx > 0 {
		trimmed = trimmed[:idx]
	}
	if !languageTagPattern.MatchString(trimmed) {
		return "", false
	}
	return trimmed, true
}

// SanitizeTranscript strips unsafe control characters, trims whitespace, and bounds length.
func SanitizeTranscript(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == ' ' {
			return r
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if utf8.RuneCountInString(cleaned) > MaxTranscriptRunes {
		cleaned = string([]rune(cleaned)[:MaxTranscriptRunes])
	}
	return cleaned
}
