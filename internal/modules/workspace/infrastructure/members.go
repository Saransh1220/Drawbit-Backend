package infrastructure

import (
	"context"
	"errors"

	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/jackc/pgx/v5"
)

const memberColumns = "target.user_id,target.workspace_id,target.user_id,"
const memberIdentity = "coalesce(nullif(u.display_name,''),'Workspace member'),target.role,target.status," +
	"(extract(epoch FROM target.created_at)*1000)::bigint,(extract(epoch FROM target.updated_at)*1000)::bigint"

func scanMember(row pgx.Row) (m domain.Member, err error) {
	err = row.Scan(&m.ID, &m.WorkspaceID, &m.UserID, &m.Email, &m.DisplayName, &m.Role, &m.Status, &m.CreatedAt, &m.UpdatedAt)
	return
}
func (r Repository) Members(ctx context.Context, actor, id, after string, limit int) ([]domain.Member, error) {
	rows, err := r.db.Query(ctx, "SELECT "+memberColumns+"CASE WHEN w.owner_id=$1 OR target.user_id=$1 THEN coalesce(u.email,'') ELSE '' END,"+memberIdentity+
		" FROM workspaces w JOIN workspace_members target ON target.workspace_id=w.id JOIN users u ON u.id=target.user_id "+membership+
		" WHERE w.id=$2 AND "+visible+" AND target.status='active' AND target.user_id>$3 ORDER BY target.user_id LIMIT $4", actor, id, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Member, error) { return scanMember(row) })
}
func (r Repository) Member(ctx context.Context, id, user string) (domain.Member, error) {
	item, err := scanMember(r.db.QueryRow(ctx, "SELECT "+memberColumns+"coalesce(u.email,''),"+memberIdentity+
		" FROM workspace_members target JOIN users u ON u.id=target.user_id WHERE target.workspace_id=$1 AND target.user_id=$2 AND target.status='active'", id, user))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, api.NewNotFound("Workspace member")
	}
	return item, err
}
func (r Repository) SetRole(ctx context.Context, id, user, role string) error {
	_, err := r.db.Exec(ctx, "UPDATE workspace_members SET role=$3,updated_at=clock_timestamp() WHERE workspace_id=$1 AND user_id=$2", id, user, role)
	return err
}
func (r Repository) RemoveMember(ctx context.Context, id, user string) error {
	_, err := r.db.Exec(ctx, "DELETE FROM workspace_members WHERE workspace_id=$1 AND user_id=$2", id, user)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, "UPDATE drawings SET private_member_ids=private_member_ids - $2::text,collaborator_ids=collaborator_ids - $2::text"+
		" WHERE workspace_id=$1 AND (private_member_ids ? $2::text OR collaborator_ids ? $2::text)", id, user)
	return err
}
func (r Repository) AddMember(ctx context.Context, id, user, role string) (bool, error) {
	cmd, err := r.db.Exec(ctx, "INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", id, user, role)
	return cmd.RowsAffected() == 1, err
}
func (r Repository) HasWorkspaceEmail(ctx context.Context, id, email string) (bool, error) {
	var found bool
	err := r.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM workspaces w JOIN users u ON lower(u.email)=$2 "+
		"WHERE w.id=$1 AND (w.owner_id=u.id OR EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id=w.id AND m.user_id=u.id)))", id, email).Scan(&found)
	return found, err
}

const verifiedEmail = "recipient.google_subject IS NOT NULL AND recipient.password_hash IS NULL AND NOT recipient.is_anonymous"

func (r Repository) HasVerifiedEmail(ctx context.Context, actor string) (bool, error) {
	var found bool
	err := r.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users recipient WHERE id=$1 AND "+verifiedEmail+")", actor).Scan(&found)
	return found, err
}

const inviteColumns = "i.id,i.workspace_id,w.name,i.email,i.email_normalized,i.role,i.status,i.invited_by," +
	"(extract(epoch FROM i.created_at)*1000)::bigint,(extract(epoch FROM i.updated_at)*1000)::bigint," +
	"(extract(epoch FROM i.expires_at)*1000)::bigint,w.owner_id,coalesce(i.responded_by,''),i.expires_at<=clock_timestamp()"
const inviteFrom = " FROM workspace_invites i JOIN workspaces w ON w.id=i.workspace_id "
const recipientJoin = " JOIN users recipient ON recipient.id=$1 AND lower(recipient.email)=i.email_normalized AND NOT recipient.is_anonymous "

func scanInvite(row pgx.Row) (i domain.Invite, err error) {
	err = row.Scan(&i.ID, &i.WorkspaceID, &i.WorkspaceName, &i.Email, &i.EmailNormalized, &i.Role, &i.Status, &i.InvitedBy, &i.CreatedAt, &i.UpdatedAt, &i.ExpiresAt, &i.OwnerID, &i.RespondedBy, &i.Expired)
	return
}
func displayInvite(row pgx.CollectableRow) (domain.Invite, error) {
	item, err := scanInvite(row)
	if item.Status == "pending" && item.Expired {
		item.Status = "expired"
	}
	return item, err
}
func (r Repository) Invites(ctx context.Context, actor, id, after string, limit int) ([]domain.Invite, error) {
	rows, err := r.db.Query(ctx, "SELECT "+inviteColumns+inviteFrom+" WHERE w.owner_id=$1 AND w.id=$2 AND i.id>$3 ORDER BY i.id LIMIT $4", actor, id, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, displayInvite)
}
func (r Repository) Inbox(ctx context.Context, actor, after string, limit int) ([]domain.Invite, error) {
	rows, err := r.db.Query(ctx, "SELECT "+inviteColumns+inviteFrom+recipientJoin+
		" WHERE "+verifiedEmail+" AND i.status='pending' AND i.expires_at>clock_timestamp() AND i.id>$2 ORDER BY i.id LIMIT $3", actor, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, displayInvite)
}
func (r Repository) WorkspaceInvite(ctx context.Context, id, invite string) (domain.Invite, error) {
	item, err := scanInvite(r.db.QueryRow(ctx, "SELECT "+inviteColumns+inviteFrom+" WHERE w.id=$1 AND i.id=$2", id, invite))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, api.NewNotFound("Invitation")
	}
	return item, err
}
func (r Repository) RecipientInvite(ctx context.Context, actor, invite string, tokenHash []byte) (domain.Invite, error) {
	item, err := scanInvite(r.db.QueryRow(ctx, "SELECT "+inviteColumns+inviteFrom+recipientJoin+
		" WHERE i.id=$2 AND (($3::bytea IS NULL AND "+verifiedEmail+") OR i.link_token_hash=$3)", actor, invite, tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, api.NewNotFound("Invitation")
	}
	return item, err
}
func (r Repository) SetInviteLink(ctx context.Context, id string, tokenHash []byte) error {
	_, err := r.db.Exec(ctx, "UPDATE workspace_invites SET link_token_hash=$2 WHERE id=$1", id, tokenHash)
	return err
}
func (r Repository) CreateInvite(ctx context.Context, i domain.Invite) (domain.Invite, bool, error) {
	_, err := r.db.Exec(ctx, "UPDATE workspace_invites SET status='expired',updated_at=clock_timestamp()"+
		" WHERE workspace_id=$1 AND email_normalized=$2 AND status='pending' AND expires_at<=clock_timestamp()", i.WorkspaceID, i.EmailNormalized)
	if err != nil {
		return i, false, err
	}
	cmd, err := r.db.Exec(ctx, "INSERT INTO workspace_invites (id,workspace_id,email,email_normalized,role,invited_by,expires_at)"+
		" VALUES ($1,$2,$3,$4,$5,$6,clock_timestamp()+interval '7 days')"+
		" ON CONFLICT (workspace_id,email_normalized) WHERE status='pending' DO NOTHING", i.ID, i.WorkspaceID, i.Email, i.EmailNormalized, i.Role, i.InvitedBy)
	if err != nil {
		return i, false, err
	}
	saved, err := scanInvite(r.db.QueryRow(ctx, "SELECT "+inviteColumns+inviteFrom+
		" WHERE w.id=$1 AND i.email_normalized=$2 AND i.status='pending'", i.WorkspaceID, i.EmailNormalized))
	return saved, cmd.RowsAffected() == 1, err
}
func (r Repository) SetInviteStatus(ctx context.Context, id, status, actor string) error {
	_, err := r.db.Exec(ctx, "UPDATE workspace_invites SET status=$2,responded_by=$3,updated_at=clock_timestamp() WHERE id=$1", id, status, actor)
	return err
}
