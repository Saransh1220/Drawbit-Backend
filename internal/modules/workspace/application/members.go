package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/mail"
	"strings"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

type InviteInput struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (s *Service) Members(ctx context.Context, actor, id, after string, limit int) ([]domain.Member, error) {
	if _, err := s.Get(ctx, actor, id); err != nil {
		return nil, err
	}
	return s.store.Members(ctx, actor, id, after, limit)
}

func (s *Service) UpdateMember(ctx context.Context, actor, id, member, role string) (out domain.Member, err error) {
	if !domain.AssignableRole(role) {
		return out, api.NewBadRequest("Role must be admin or member")
	}
	err = s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		if member == ws.OwnerID {
			return api.NewConflict("The workspace owner’s role cannot be changed")
		}
		current, err := tx.Member(ctx, id, member)
		if err != nil {
			return err
		}
		if current.Role == role {
			out = current
			return nil
		}
		if err = tx.SetRole(ctx, id, member, role); err != nil {
			return err
		}
		if err = tx.Activity(ctx, ws, user, "member_role_updated", member, current.DisplayName, "member", true); err != nil {
			return err
		}
		out, err = tx.Member(ctx, id, member)
		return err
	})
	return
}

func removeMember(ctx context.Context, tx Store, user *auth.User, ws domain.Workspace, member string) error {
	if member == ws.OwnerID {
		return api.NewConflict("The workspace owner cannot leave or be removed")
	}
	target, err := tx.Member(ctx, ws.ID, member)
	if err != nil {
		return err
	}
	if err = tx.RemoveMember(ctx, ws.ID, member); err != nil {
		return err
	}
	return tx.Activity(ctx, ws, user, "member_removed", member, target.DisplayName, "member", true)
}

func (s *Service) RemoveMember(ctx context.Context, actor, id, member string) error {
	return s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		return removeMember(ctx, tx, user, ws, member)
	})
}

func (s *Service) Leave(ctx context.Context, actor, id string) error {
	return s.store.Transact(ctx, func(tx Store) error {
		user, err := account(ctx, tx, actor, true)
		if err != nil {
			return err
		}
		ws, err := tx.Workspace(ctx, actor, id, true)
		if err != nil {
			return err
		}
		return removeMember(ctx, tx, user, ws, actor)
	})
}

func (s *Service) Invites(ctx context.Context, actor, id, after string, limit int) ([]domain.Invite, error) {
	ws, err := s.Get(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if ws.OwnerID != actor {
		return nil, api.NewForbidden("Only the workspace owner can see outgoing invites")
	}
	return s.store.Invites(ctx, actor, id, after, limit)
}

func (s *Service) CreateInvite(ctx context.Context, actor, id string, input InviteInput) (out domain.Invite, err error) {
	email := strings.ToLower(strings.TrimSpace(input.Email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 255 || !domain.AssignableRole(input.Role) {
		return out, api.NewBadRequest("Provide an email address and an admin or member role")
	}
	err = s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		existing, err := tx.HasWorkspaceEmail(ctx, ws.ID, email)
		if err != nil {
			return err
		}
		if existing {
			return api.NewConflict("This email already belongs to the owner or an existing member")
		}
		invite, inserted, err := tx.CreateInvite(ctx, domain.Invite{
			ID: uuid.NewString(), WorkspaceID: ws.ID, Email: email, EmailNormalized: email, Role: input.Role, InvitedBy: actor,
		})
		if err != nil {
			return err
		}
		if invite.Role != input.Role {
			return api.NewConflict("A pending invitation already exists with a different role")
		}
		if inserted {
			if err = tx.Activity(ctx, ws, user, "invite_created", invite.ID, email, "invite", false); err != nil {
				return err
			}
		}
		out = invite
		return nil
	})
	return
}

func (s *Service) RevokeInvite(ctx context.Context, actor, id, inviteID string) error {
	return s.manage(ctx, actor, id, func(tx Store, user *auth.User, ws domain.Workspace) error {
		invite, err := tx.WorkspaceInvite(ctx, ws.ID, inviteID)
		if err != nil {
			return err
		}
		if invite.Status == "revoked" {
			return nil
		}
		if invite.Status != "pending" || invite.Expired {
			return api.NewConflict("This invitation is no longer pending")
		}
		if err = tx.SetInviteStatus(ctx, invite.ID, "revoked", actor); err != nil {
			return err
		}
		return tx.Activity(ctx, ws, user, "invite_revoked", invite.ID, invite.Email, "invite", false)
	})
}

func (s *Service) Inbox(ctx context.Context, actor, after string, limit int) ([]domain.Invite, error) {
	if _, err := account(ctx, s.store, actor, false); err != nil {
		return nil, err
	}
	return s.store.Inbox(ctx, actor, after, limit)
}

func (s *Service) Respond(ctx context.Context, actor, inviteID string, accept bool) (out domain.Invite, err error) {
	return s.respond(ctx, actor, inviteID, accept, nil)
}

func (s *Service) CreateInviteLink(ctx context.Context, actor, workspace, inviteID string) (string, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	hash := sha256.Sum256(nonce[:])
	err := s.manage(ctx, actor, workspace, func(tx Store, _ *auth.User, ws domain.Workspace) error {
		invite, err := tx.WorkspaceInvite(ctx, ws.ID, inviteID)
		if err != nil {
			return err
		}
		if invite.Status != "pending" || invite.Expired {
			return api.NewConflict("This invitation is no longer pending")
		}
		return tx.SetInviteLink(ctx, invite.ID, hash[:])
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(nonce[:]), nil
}

func (s *Service) AcceptInviteLink(ctx context.Context, actor, inviteID, token string) (domain.Invite, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return domain.Invite{}, api.NewNotFound("Invitation")
	}
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return domain.Invite{}, api.NewNotFound("Invitation")
	}
	hash := sha256.Sum256(nonce)
	return s.respond(ctx, actor, inviteID, true, hash[:])
}

func (s *Service) respond(ctx context.Context, actor, inviteID string, accept bool, tokenHash []byte) (out domain.Invite, err error) {
	err = s.store.Transact(ctx, func(tx Store) error {
		user, err := account(ctx, tx, actor, false)
		if err != nil {
			return err
		}
		if tokenHash == nil {
			verified, err := tx.HasVerifiedEmail(ctx, actor)
			if err != nil {
				return err
			}
			if !verified {
				return &api.AppError{Code: "VERIFIED_EMAIL_REQUIRED", Message: "Sign in with Google using the invited email address, or ask the owner for an invite link.", HTTPStatus: http.StatusForbidden}
			}
		}
		first, err := tx.RecipientInvite(ctx, actor, inviteID, tokenHash)
		if err != nil {
			return err
		}
		// Match owner-management lock order: owner account, workspace, then invite.
		owner, err := account(ctx, tx, first.OwnerID, true)
		if err != nil {
			return err
		}
		ws, err := tx.Workspace(ctx, owner.ID, first.WorkspaceID, true)
		if err != nil {
			return err
		}
		invite, err := tx.RecipientInvite(ctx, actor, inviteID, tokenHash)
		if err != nil {
			return err
		}
		if tokenHash != nil && invite.Expired {
			return api.NewConflict("This invitation has expired")
		}
		status := "declined"
		if accept {
			status = "accepted"
		}
		if invite.Status == status && invite.RespondedBy == actor {
			if accept {
				if _, err = tx.Member(ctx, ws.ID, actor); err != nil {
					return err
				}
			}
			out = invite
			return nil
		}
		if invite.Status != "pending" || invite.Expired || !domain.AssignableRole(invite.Role) {
			return api.NewConflict("This invitation is no longer pending")
		}
		if accept {
			if err = plus(owner); err != nil {
				return err
			}
			inserted, err := tx.AddMember(ctx, ws.ID, actor, invite.Role)
			if err != nil {
				return err
			}
			if !inserted {
				return api.NewConflict("This account already has workspace membership")
			}
			if err = tx.Activity(ctx, ws, user, "member_joined", actor, "Workspace member", "member", true); err != nil {
				return err
			}
		} else if err = tx.Activity(ctx, ws, user, "invite_declined", invite.ID, invite.Email, "invite", false); err != nil {
			return err
		}
		if err = tx.SetInviteStatus(ctx, invite.ID, status, actor); err != nil {
			return err
		}
		out, err = tx.RecipientInvite(ctx, actor, inviteID, tokenHash)
		return err
	})
	return
}
