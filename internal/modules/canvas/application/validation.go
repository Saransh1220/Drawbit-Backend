package application

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

const MaxSceneBytes = 1_200_000
const MaxRequestBytes = 1_300_000

var clientIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

type Mutation struct {
	ID, ClientID string
	Payload      json.RawMessage
}

type CreateCommand struct {
	Mutation
	CanvasID, Title       string
	WorkspaceID, FolderID *string
}

type SaveCommand struct {
	Mutation
	CanvasID         string
	ExpectedRevision int64
	StudioRoomID     string
}

func Validation(message string) *appErrors.AppError {
	return &appErrors.AppError{Code: "CANVAS_VALIDATION", Message: message, HTTPStatus: http.StatusUnprocessableEntity}
}

func PayloadTooLarge(limit int) *appErrors.AppError {
	return &appErrors.AppError{
		Code: "CANVAS_PAYLOAD_TOO_LARGE", Message: "Canvas exceeds the allowed size",
		HTTPStatus: http.StatusRequestEntityTooLarge, Details: map[string]int{"maxBytes": limit},
	}
}

func UUID(id string) bool {
	value, err := uuid.Parse(id)
	return err == nil && value != uuid.Nil && value.String() == id
}

func normalizeMutation(m Mutation) (Mutation, error) {
	if !UUID(m.ID) {
		return m, Validation("mutationId must be a UUID")
	}
	if m.ClientID != "" && !clientIDPattern.MatchString(m.ClientID) {
		return m, Validation("clientId must contain 1–64 letters, digits, underscores or hyphens")
	}
	if len(m.Payload) > MaxSceneBytes {
		return m, PayloadTooLarge(MaxSceneBytes)
	}
	if !utf8.Valid(m.Payload) {
		return m, Validation("Canvas scene must be UTF-8")
	}

	scene := struct {
		Version  int               `json:"version"`
		Elements []json.RawMessage `json:"elements"`
		Notes    []json.RawMessage `json:"notes"`
	}{}
	decoder := json.NewDecoder(bytes.NewReader(m.Payload))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&scene) != nil || scene.Version != 1 || scene.Elements == nil || scene.Notes == nil {
		return m, Validation("payload must contain version 1, elements and notes")
	}
	for _, list := range [][]json.RawMessage{scene.Elements, scene.Notes} {
		for _, item := range list {
			if len(item) == 0 || item[0] != '{' {
				return m, Validation("Canvas elements and notes must be objects")
			}
		}
	}
	var compact bytes.Buffer
	if json.Compact(&compact, m.Payload) != nil {
		return m, Validation("payload must contain one valid scene")
	}
	m.Payload = compact.Bytes()
	return m, nil
}

func NormalizeCreate(cmd CreateCommand) (CreateCommand, error) {
	if !UUID(cmd.CanvasID) || cmd.WorkspaceID != nil || cmd.FolderID != nil {
		return cmd, Validation("A Personal canvas requires a UUID and null workspaceId and folderId")
	}
	return normalizeCreateContent(cmd)
}

func normalizeCreateContent(cmd CreateCommand) (CreateCommand, error) {
	cmd.Title = strings.TrimSpace(cmd.Title)
	if cmd.Title == "" {
		cmd.Title = "Untitled scene"
	}
	if utf8.RuneCountInString(cmd.Title) > 100 || strings.ContainsRune(cmd.Title, 0) {
		return cmd, Validation("Title must contain at most 100 characters and no null character")
	}
	var err error
	cmd.Mutation, err = normalizeMutation(cmd.Mutation)
	return cmd, err
}

func NormalizeSave(cmd SaveCommand) (SaveCommand, error) {
	if !UUID(cmd.CanvasID) {
		return cmd, appErrors.NewNotFound("Canvas")
	}
	if cmd.StudioRoomID != "" && !UUID(cmd.StudioRoomID) {
		return cmd, Validation("studioRoomId must be a UUID")
	}
	if cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision {
		return cmd, Validation("expectedRevision must be a positive safe integer")
	}
	var err error
	cmd.Mutation, err = normalizeMutation(cmd.Mutation)
	return cmd, err
}
