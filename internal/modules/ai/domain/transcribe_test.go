package domain

import (
	"strings"
	"testing"
)

func TestSniffAudioFormat(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want AudioFormat
		ok   bool
	}{
		{"webm", append([]byte{0x1A, 0x45, 0xDF, 0xA3}, make([]byte, 16)...), AudioFormatWebM, true},
		{"ogg", append([]byte("OggS"), make([]byte, 16)...), AudioFormatOgg, true},
		{"mp4", []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}, AudioFormatMP4, true},
		{"wav", []byte{'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'A', 'V', 'E'}, AudioFormatWAV, true},
		{"flac", append([]byte("fLaC"), make([]byte, 16)...), AudioFormatFLAC, true},
		{"mp3_id3", append([]byte("ID3"), make([]byte, 16)...), AudioFormatMP3, true},
		{"mp3_sync", append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 16)...), AudioFormatMP3, true},
		{"spoofed_text", []byte("not an audio file at all"), AudioFormat{}, false},
		{"html", []byte("<html><body>hi</body></html>"), AudioFormat{}, false},
		{"too_short", []byte{0x1A, 0x45, 0xDF, 0xA3}, AudioFormat{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SniffAudioFormat(tc.data)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("SniffAudioFormat() = (%v, %v), want (%v, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestNormalizeLanguage(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{"   ", "", true},
		{"en", "en", true},
		{"EN-US", "en", true},
		{"hi_IN", "hi", true},
		{"pa", "pa", true},
		{"eng", "", false},
		{"123", "", false},
		{"en;rm -rf", "", false},
		{strings.Repeat("a", 30), "", false},
	}

	for _, tc := range cases {
		got, ok := NormalizeLanguage(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("NormalizeLanguage(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSanitizeTranscript(t *testing.T) {
	got := SanitizeTranscript("  Draw\x00 a\x07 flow\nwith Redis  ")
	if got != "Draw a flow\nwith Redis" {
		t.Fatalf("unexpected sanitized transcript: %q", got)
	}
	long := strings.Repeat("é", MaxTranscriptRunes+50)
	trimmed := SanitizeTranscript(long)
	if len([]rune(trimmed)) != MaxTranscriptRunes {
		t.Fatalf("expected %d runes, got %d", MaxTranscriptRunes, len([]rune(trimmed)))
	}
}
