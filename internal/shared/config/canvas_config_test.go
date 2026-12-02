package config

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestCanvasKeyringConfiguration(t *testing.T) {
	active := base64.StdEncoding.EncodeToString(make([]byte, 32))
	old := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	for _, test := range []struct {
		name, keyID, key, previous string
		enabled, wantError         bool
	}{
		{name: "disabled ignores sample", key: "placeholder"},
		{"enabled missing", "", "", "", true, true},
		{"valid", "canvas-v1", active, "", true, false},
		{"invalid id", "canvas/v1", active, "", true, true},
		{"invalid encoding", "canvas-v1", "bad-key-should-not-leak", "", true, true},
		{"invalid length", "canvas-v1", "AA==", "", true, true},
		{"valid old key", "canvas-v1", active, `{"old":"` + old + `"}`, true, false},
		{"valid active repeated once", "canvas-v1", active, `{"canvas-v1":"` + active + `"}`, true, false},
		{"duplicate", "canvas-v1", active, `{"old":"` + old + `","old":"` + old + `"}`, true, true},
		{"conflicting active", "canvas-v1", active, `{"canvas-v1":"` + old + `"}`, true, true},
		{"invalid previous JSON", "canvas-v1", active, `["secret"]`, true, true},
		{"trailing JSON", "canvas-v1", active, `{}{}`, true, true},
		{"partial JSON", "canvas-v1", active, `{"old":"` + old + `"`, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := CryptoConfig{CanvasEnabled: test.enabled, AtRestKeyID: test.keyID, AtRestKeyBase64: test.key, AtRestDecryptKeys: test.previous}
			ring, err := c.CanvasKeyring()
			if (err != nil) != test.wantError || (ring != nil) != (test.enabled && !test.wantError) {
				t.Fatalf("unexpected result: %v", err)
			}
			if err != nil && (strings.Contains(err.Error(), active) || strings.Contains(err.Error(), old) || strings.Contains(err.Error(), "bad-key-should-not-leak")) {
				t.Fatal("config diagnostic contained key material")
			}
		})
	}
}
