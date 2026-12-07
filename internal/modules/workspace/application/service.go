package application

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

type Store interface {
	Transact(context.Context, func(Store) error) error
	Account(context.Context, string, bool) (*auth.User, error)
	Workspace(context.Context, string, string, bool) (domain.Workspace, error)
	List(context.Context, string, string, int) ([]domain.Workspace, error)
	Folders(context.Context, string, string, string, int) ([]domain.Folder, error)
	InsertWorkspace(context.Context, domain.Workspace) (bool, error)
	InsertOwner(context.Context, string, string) error
	UpdateWorkspace(context.Context, domain.Workspace) error
	Folder(context.Context, string, string) (domain.Folder, error)
	InsertFolder(context.Context, domain.Folder) (bool, error)
	UpdateFolder(context.Context, domain.Folder) error
	DeleteFolder(context.Context, string, string) (bool, error)
	FolderImpact(context.Context, domain.Folder, string) (domain.FolderImpact, error)
	ApplyFolderPlacement(context.Context, domain.Folder, domain.Folder, *auth.User, int) error
	Activity(context.Context, domain.Workspace, *auth.User, string, string, string, string, bool) error
	Activities(context.Context, string, string, domain.ActivityPosition, int) ([]domain.Activity, error)
	Members(context.Context, string, string, string, int) ([]domain.Member, error)
	Member(context.Context, string, string) (domain.Member, error)
	SetRole(context.Context, string, string, string) error
	RemoveMember(context.Context, string, string) error
	AddMember(context.Context, string, string, string) (bool, error)
	HasWorkspaceEmail(context.Context, string, string) (bool, error)
	HasVerifiedEmail(context.Context, string) (bool, error)
	Invites(context.Context, string, string, string, int) ([]domain.Invite, error)
	Inbox(context.Context, string, string, int) ([]domain.Invite, error)
	CreateInvite(context.Context, domain.Invite) (domain.Invite, bool, error)
	WorkspaceInvite(context.Context, string, string) (domain.Invite, error)
	RecipientInvite(context.Context, string, string, []byte) (domain.Invite, error)
	SetInviteLink(context.Context, string, []byte) error
	SetInviteStatus(context.Context, string, string, string) error
}

type Service struct{ store Store }

func New(store Store) *Service { return &Service{store: store} }

type WorkspaceInput struct {
	ID          string  `json:"id,omitempty"`
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Color       *string `json:"color,omitempty"`
}
type FolderInput struct {
	ID         string  `json:"id,omitempty"`
	Name       *string `json:"name,omitempty"`
	Color      *string `json:"color,omitempty"`
	Visibility *string `json:"visibility,omitempty"`
	Review     string  `json:"review,omitempty"`
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var palette = []string{"#2563eb", "#7c3aed", "#0891b2", "#059669", "#be185d", "#b45309"}

func ValidID(id string) bool {
	value, err := uuid.Parse(id)
	return err == nil && value != uuid.Nil && value.String() == id
}
func title(input *string, current string) (string, error) {
	if input == nil {
		return current, nil
	}
	value := strings.TrimSpace(*input)
	if value == "" || utf8.RuneCountInString(value) > 100 || strings.ContainsFunc(value, unicode.IsControl) {
		return "", api.NewBadRequest("Name must contain 1–100 characters and no control characters")
	}
	return value, nil
}
func color(input *string, current string) (string, error) {
	if input == nil {
		return current, nil
	}
	if !colorPattern.MatchString(*input) {
		return "", api.NewBadRequest("Color must be a six-digit hex color")
	}
	return strings.ToLower(*input), nil
}
func description(input *string, current string) (string, error) {
	if input == nil {
		return current, nil
	}
	value := strings.TrimSpace(*input)
	if utf8.RuneCountInString(value) > 1000 || strings.ContainsRune(value, 0) {
		return "", api.NewBadRequest("Description must be at most 1000 characters")
	}
	return value, nil
}
func account(ctx context.Context, s Store, id string, write bool) (*auth.User, error) {
	user, err := s.Account(ctx, id, write)
	if err != nil {
		return nil, err
	}
	if user == nil || user.IsAnonymous {
		return nil, api.NewForbidden("Sign in with an account to use team workspaces")
	}
	return user, nil
}
func plus(user *auth.User) error {
	if !user.HasActivePlus() {
		return &api.AppError{Code: "PLUS_REQUIRED", Message: "Workspace management requires active Plus", HTTPStatus: http.StatusPaymentRequired}
	}
	return nil
}
func (s *Service) List(ctx context.Context, actor, after string, limit int) ([]domain.Workspace, error) {
	if _, err := account(ctx, s.store, actor, false); err != nil {
		return nil, err
	}
	return s.store.List(ctx, actor, after, limit)
}
func (s *Service) Get(ctx context.Context, actor, id string) (domain.Workspace, error) {
	if _, err := account(ctx, s.store, actor, false); err != nil {
		return domain.Workspace{}, err
	}
	return s.store.Workspace(ctx, actor, id, false)
}
func (s *Service) Folders(ctx context.Context, actor, id, after string, limit int) ([]domain.Folder, error) {
	if _, err := s.Get(ctx, actor, id); err != nil {
		return nil, err
	}
	return s.store.Folders(ctx, actor, id, after, limit)
}
func (s *Service) Create(ctx context.Context, actor string, input WorkspaceInput) (out domain.Workspace, err error) {
	if !ValidID(input.ID) || input.Name == nil {
		return out, api.NewBadRequest("Provide a workspace UUID and name")
	}
	name, err := title(input.Name, "")
	if err != nil {
		return out, err
	}
	desc, err := description(input.Description, "")
	if err != nil {
		return out, err
	}
	seed := uuid.MustParse(input.ID)
	accent, err := color(input.Color, palette[int(seed[0])%len(palette)])
	if err != nil {
		return out, err
	}
	err = s.store.Transact(ctx, func(tx Store) error {
		user, err := account(ctx, tx, actor, true)
		if err != nil {
			return err
		}
		if err = plus(user); err != nil {
			return err
		}
		item := domain.Workspace{ID: input.ID, Name: name, OwnerID: actor, Color: accent, Description: desc}
		inserted, err := tx.InsertWorkspace(ctx, item)
		if err != nil {
			return err
		}
		if !inserted {
			existing, err := tx.Workspace(ctx, actor, item.ID, true)
			if err != nil || existing.OwnerID != actor || existing.Name != name ||
				(input.Color != nil && existing.Color != accent) || (input.Description != nil && existing.Description != desc) {
				return api.NewConflict("Workspace create request conflicts with an existing workspace")
			}
			out = existing
			return nil
		}
		if err = tx.InsertOwner(ctx, item.ID, actor); err != nil {
			return err
		}
		for _, f := range []domain.Folder{
			{ID: uuid.NewString(), WorkspaceID: item.ID, Name: "General", Visibility: "public", Color: item.Color, CreatedBy: actor},
			{ID: uuid.NewString(), WorkspaceID: item.ID, Name: "Private", Visibility: "private", Color: "#64748b", CreatedBy: actor},
		} {
			ok, err := tx.InsertFolder(ctx, f)
			if err != nil {
				return err
			}
			if !ok {
				return api.NewConflict("Could not allocate default folder")
			}
		}
		if err = tx.Activity(ctx, item, user, "workspace_created", item.ID, item.Name, "workspace", true); err != nil {
			return err
		}
		out, err = tx.Workspace(ctx, actor, item.ID, true)
		return err
	})
	return out, err
}

func (s *Service) manage(ctx context.Context, actor, id string, apply func(Store, *auth.User, domain.Workspace) error) error {
	return s.store.Transact(ctx, func(tx Store) error {
		user, err := account(ctx, tx, actor, true)
		if err != nil {
			return err
		}
		item, err := tx.Workspace(ctx, actor, id, true)
		if err != nil {
			return err
		}
		if item.OwnerID != user.ID {
			return api.NewForbidden("Only the workspace owner can do this")
		}
		if err = plus(user); err != nil {
			return err
		}
		return apply(tx, user, item)
	})
}
func (s *Service) Update(ctx context.Context, actor, id string, input WorkspaceInput) (out domain.Workspace, err error) {
	if input.ID != "" || (input.Name == nil && input.Description == nil && input.Color == nil) {
		return out, api.NewBadRequest("Provide workspace fields to update")
	}
	err = s.manage(ctx, actor, id, func(tx Store, user *auth.User, item domain.Workspace) error {
		old := item
		var err error
		if item.Name, err = title(input.Name, item.Name); err != nil {
			return err
		}
		if item.Color, err = color(input.Color, item.Color); err != nil {
			return err
		}
		if item.Description, err = description(input.Description, item.Description); err != nil {
			return err
		}
		if old == item {
			out = item
			return nil
		}
		if err = tx.UpdateWorkspace(ctx, item); err != nil {
			return err
		}
		if err = tx.Activity(ctx, item, user, "workspace_updated", item.ID, item.Name, "workspace", true); err != nil {
			return err
		}
		out, err = tx.Workspace(ctx, actor, id, true)
		return err
	})
	return out, err
}
func (s *Service) SaveFolder(ctx context.Context, actor, id, folderID string, input FolderInput) (out domain.Folder, err error) {
	creating := folderID == ""
	if creating {
		if !ValidID(input.ID) || input.Name == nil || input.Visibility == nil || input.Review != "" {
			return out, api.NewBadRequest("Provide a folder UUID, name, and visibility")
		}
		folderID = input.ID
	} else if input.ID != "" || (input.Name == nil && input.Visibility == nil && input.Color == nil) {
		return out, api.NewBadRequest("Provide folder fields to update")
	}
	err = s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		folder := domain.Folder{ID: folderID, WorkspaceID: id, CreatedBy: actor, Color: ws.Color}
		var err error
		if !creating {
			folder, err = tx.Folder(ctx, id, folderID)
			if err != nil {
				return err
			}
		}
		old := folder
		if folder.Name, err = title(input.Name, folder.Name); err != nil {
			return err
		}
		if folder.Color, err = color(input.Color, folder.Color); err != nil {
			return err
		}
		if input.Visibility != nil {
			folder.Visibility = *input.Visibility
			if folder.Visibility != "private" && folder.Visibility != "public" {
				return api.NewBadRequest("Invalid folder visibility")
			}
		}
		if folder == old {
			out = folder
			return nil
		}
		event := "folder_updated"
		if creating {
			event = "folder_created"
			inserted, err := tx.InsertFolder(ctx, folder)
			if err != nil {
				return err
			}
			if !inserted {
				existing, err := tx.Folder(ctx, id, folderID)
				if err != nil || existing.Name != folder.Name || existing.Visibility != folder.Visibility || existing.Color != folder.Color {
					return api.NewConflict("Folder create request conflicts with an existing folder")
				}
				out = existing
				return nil
			}
		} else {
			if old.Visibility != folder.Visibility {
				if err := applyFolderPlacement(ctx, tx, user, old, folder, input.Review); err != nil {
					return err
				}
			}
			if err = tx.UpdateFolder(ctx, folder); err != nil {
				return err
			}
		}
		shared := folder.Visibility == "public"
		if err = tx.Activity(ctx, ws, user, event, folderID, folder.Name, "folder", shared); err != nil {
			return err
		}
		out, err = tx.Folder(ctx, id, folderID)
		return err
	})
	return out, err
}
func (s *Service) DeleteFolder(ctx context.Context, actor, id, folderID string, input FolderDeleteInput) error {
	return s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		folder, err := tx.Folder(ctx, id, folderID)
		if err != nil {
			return err
		}
		if input.DestinationFolderID != "" {
			if !ValidID(input.DestinationFolderID) || input.DestinationFolderID == folderID ||
				(input.ExpectedVisibility != "public" && input.ExpectedVisibility != "private") || input.Review == "" {
				return api.NewBadRequest("Choose a different destination folder and review its visibility")
			}
			destination, err := tx.Folder(ctx, id, input.DestinationFolderID)
			if err != nil {
				return err
			}
			if destination.Visibility != input.ExpectedVisibility {
				return folderImpactConflict("The destination visibility changed. Review the destination and try again.")
			}
			if err := applyFolderPlacement(ctx, tx, user, folder, destination, input.Review); err != nil {
				return err
			}
		} else if input.Review != "" || input.ExpectedVisibility != "" {
			return api.NewBadRequest("Provide a destination folder")
		}
		deleted, err := tx.DeleteFolder(ctx, id, folderID)
		if err != nil {
			return err
		}
		if !deleted {
			return &api.AppError{Code: "FOLDER_NOT_EMPTY", Message: "This folder contains canvases and cannot be deleted", HTTPStatus: http.StatusConflict}
		}
		return tx.Activity(ctx, ws, user, "folder_deleted", folderID, folder.Name, "folder", folder.Visibility == "public")
	})
}
