package application

import (
	"context"
	"encoding/json"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

// A room can publish only against its start revision and persisted source.
func prepareStudioResult(ctx context.Context, tx Transaction, actor string, workspace *string, cmd *SaveCommand, prior []byte) error {
	includesNotes, err := tx.LockStudioResult(ctx, cmd.StudioRoomID, actor, cmd.CanvasID, workspace, cmd.ExpectedRevision)
	if err != nil {
		return err
	}
	if includesNotes {
		return nil
	}
	payload, err := preserveStudioPrivateNotes(prior, cmd.Payload)
	if err != nil {
		return err
	}
	cmd.Payload = payload
	return nil
}

func preserveStudioPrivateNotes(prior, incoming []byte) ([]byte, error) {
	type scene struct {
		Version  int               `json:"version"`
		Elements []json.RawMessage `json:"elements"`
		Notes    []json.RawMessage `json:"notes"`
	}
	var original, result scene
	if err := json.Unmarshal(prior, &original); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(incoming, &result); err != nil {
		return nil, err
	}
	type element struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	private := make(map[string]bool)
	for _, raw := range original.Notes {
		var note element
		if err := json.Unmarshal(raw, &note); err != nil {
			return nil, err
		}
		if note.ID != "" {
			private[note.ID] = true
		}
	}
	links := make(map[string]map[string]json.RawMessage)
	privateElements := make([]json.RawMessage, 0)
	isPrivate := func(item element) bool {
		return private[item.ID] || item.Type == "note" || item.Subtype == "code" || item.Subtype == "note"
	}
	linkFields := []string{"linkedNoteId", "linkedHeading", "codeLanguage", "codeBlockMissing"}
	for _, raw := range original.Elements {
		var item element
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if isPrivate(item) {
			private[item.ID] = true
			privateElements = append(privateElements, raw)
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		for _, field := range linkFields {
			if len(fields[field]) != 0 && string(fields[field]) != "null" && string(fields[field]) != `""` && string(fields[field]) != "false" {
				links[item.ID] = fields
				break
			}
		}
	}
	elements := make([]json.RawMessage, 0, len(result.Elements)+len(privateElements))
	for _, raw := range result.Elements {
		var item element
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, api.NewBadRequest("Invalid Studio scene")
		}
		if isPrivate(item) {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		originalFields := links[item.ID]
		for _, field := range linkFields {
			delete(fields, field)
			if value, ok := originalFields[field]; ok {
				fields[field] = value
			}
		}
		if originalFields != nil {
			for _, field := range []string{"text", "assetId"} {
				delete(fields, field)
				if value, ok := originalFields[field]; ok {
					fields[field] = value
				}
			}
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		elements = append(elements, encoded)
	}
	result.Elements = append(elements, privateElements...)
	result.Notes = original.Notes
	if result.Notes == nil {
		result.Notes = []json.RawMessage{}
	}
	payload, err := json.Marshal(result)
	if len(payload) > MaxSceneBytes {
		return nil, PayloadTooLarge(MaxSceneBytes)
	}
	return payload, err
}

func (s *Service) snapshotStudioResult(ctx context.Context, tx Transaction, meta domain.Metadata, workspace *string, payload []byte, actor string) error {
	version := domain.Version{ID: uuid.NewString(), DrawingID: meta.ID, Title: meta.Title,
		ActorID: actor, KeyID: s.keys.ActiveID(), SourceRevision: meta.Revision, Reason: domain.Named,
		CreatedAt: meta.UpdatedAt, WorkspaceID: workspace, Label: "Studio session"}
	if meta.EditorName != nil {
		version.ActorName = *meta.EditorName
	}
	return s.writeCheckpoint(ctx, tx, meta, version, payload)
}
