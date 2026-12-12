package application

import (
	"encoding/json"
	"testing"
)

func TestPreserveStudioPrivateNotes(t *testing.T) {
	prior := []byte(`{"version":1,"elements":[{"id":"source-note","type":"note"},{"id":"shape","type":"rectangle","linkedNoteId":"source-note","text":"private label","x1":0}],"notes":[{"id":"source-note","text":"Private Markdown"}]}`)
	incoming := []byte(`{"version":1,"elements":[{"id":"source-note","type":"rectangle"},{"id":"shape","type":"rectangle","x1":12,"text":"Guest text"},{"id":"added","type":"rectangle","linkedNoteId":"source-note"}],"notes":[{"id":"guest","text":"Wrong note"}]}`)
	payload, err := preserveStudioPrivateNotes(prior, incoming)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Elements []map[string]any
		Notes    []map[string]any
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Notes) != 1 || result.Notes[0]["text"] != "Private Markdown" ||
		len(result.Elements) != 3 || result.Elements[0]["x1"] != float64(12) ||
		result.Elements[0]["linkedNoteId"] != "source-note" || result.Elements[0]["text"] != "private label" ||
		result.Elements[1]["linkedNoteId"] != nil || result.Elements[2]["type"] != "note" {
		t.Fatalf("unexpected merged scene: %s", payload)
	}
}
