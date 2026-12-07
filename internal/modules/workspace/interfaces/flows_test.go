package interfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/workspace/application"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
)

const (
	testOwner     = "10000000-0000-4000-8000-000000000001"
	testMember    = "10000000-0000-4000-8000-000000000002"
	testOutsider  = "10000000-0000-4000-8000-000000000003"
	testWorkspace = "10000000-0000-4000-8000-000000000004"
	testFolder    = "10000000-0000-4000-8000-000000000005"
)

type workspaceMemory struct {
	application.Store
	workspace domain.Workspace
	folders   map[string]domain.Folder
	members   map[string]domain.Member
	invites   map[string]domain.Invite
	links     map[string][]byte
	users     map[string]*auth.User
	verified  map[string]bool
	events    []domain.Activity
	occupied  bool
	impact    domain.FolderImpact
}

func newWorkspaceMemory() *workspaceMemory {
	return &workspaceMemory{
		folders: map[string]domain.Folder{}, members: map[string]domain.Member{},
		invites: map[string]domain.Invite{}, links: map[string][]byte{}, verified: map[string]bool{},
		users: map[string]*auth.User{
			testOwner:    {ID: testOwner, Email: new("owner@example.test"), SubscriptionTier: auth.TierPlus, SubscriptionStatus: auth.StatusActive},
			testMember:   {ID: testMember, Email: new("member@example.test")},
			testOutsider: {ID: testOutsider, Email: new("outsider@example.test")},
		},
	}
}

func (m *workspaceMemory) Transact(_ context.Context, run func(application.Store) error) error {
	return run(m)
}
func (m *workspaceMemory) Account(_ context.Context, id string, _ bool) (*auth.User, error) {
	return m.users[id], nil
}
func (m *workspaceMemory) Workspace(_ context.Context, actor, id string, _ bool) (domain.Workspace, error) {
	ws := m.workspace
	member, ok := m.members[actor]
	if id != ws.ID || (actor != ws.OwnerID && !ok) {
		return domain.Workspace{}, api.NewNotFound("Workspace")
	}
	ws.Role = member.Role
	ws.MemberCount = len(m.members)
	return ws, nil
}
func (m *workspaceMemory) List(ctx context.Context, actor, after string, _ int) ([]domain.Workspace, error) {
	ws, err := m.Workspace(ctx, actor, m.workspace.ID, false)
	if err != nil || ws.ID <= after {
		return []domain.Workspace{}, nil
	}
	return []domain.Workspace{ws}, nil
}
func (m *workspaceMemory) InsertWorkspace(_ context.Context, ws domain.Workspace) (bool, error) {
	if m.workspace.ID != "" {
		return false, nil
	}
	m.workspace = ws
	return true, nil
}
func (m *workspaceMemory) UpdateWorkspace(_ context.Context, ws domain.Workspace) error {
	m.workspace = ws
	return nil
}
func (m *workspaceMemory) InsertOwner(ctx context.Context, id, actor string) error {
	_, err := m.AddMember(ctx, id, actor, "owner")
	return err
}
func (m *workspaceMemory) Folder(_ context.Context, workspace, id string) (domain.Folder, error) {
	folder, ok := m.folders[id]
	if !ok || folder.WorkspaceID != workspace {
		return domain.Folder{}, api.NewNotFound("Folder")
	}
	return folder, nil
}
func (m *workspaceMemory) Folders(_ context.Context, actor, workspace, after string, _ int) ([]domain.Folder, error) {
	out := []domain.Folder{}
	for _, folder := range m.folders {
		if folder.WorkspaceID == workspace && folder.ID > after && (actor == m.workspace.OwnerID || folder.Visibility == "public") {
			out = append(out, folder)
		}
	}
	return out, nil
}
func (m *workspaceMemory) InsertFolder(_ context.Context, folder domain.Folder) (bool, error) {
	if _, exists := m.folders[folder.ID]; exists {
		return false, nil
	}
	m.folders[folder.ID] = folder
	return true, nil
}
func (m *workspaceMemory) UpdateFolder(_ context.Context, folder domain.Folder) error {
	m.folders[folder.ID] = folder
	return nil
}
func (m *workspaceMemory) FolderImpact(_ context.Context, _ domain.Folder, _ string) (domain.FolderImpact, error) {
	return m.impact, nil
}
func (m *workspaceMemory) ApplyFolderPlacement(_ context.Context, source, destination domain.Folder, _ *auth.User, expected int) error {
	if expected != m.impact.CanvasCount+m.impact.TrashCount {
		return api.NewConflict("wrong count")
	}
	if source.ID != destination.ID {
		m.occupied = false
	}
	return nil
}
func (m *workspaceMemory) DeleteFolder(_ context.Context, _, folder string) (bool, error) {
	if m.occupied {
		return false, nil
	}
	delete(m.folders, folder)
	return true, nil
}
func (m *workspaceMemory) Activity(_ context.Context, w domain.Workspace, u *auth.User, event, id, name, kind string, _ bool) error {
	now := time.Unix(12345, 0).Add(time.Duration(len(m.events)) * time.Millisecond)
	m.events = append(m.events, domain.Activity{ID: fmt.Sprint(len(m.events) + 1), WorkspaceID: w.ID, ActorID: u.ID, Type: event, TargetID: id, TargetName: name, TargetType: kind, CreatedAt: now.UnixMilli()})
	return nil
}
func (m *workspaceMemory) Activities(_ context.Context, actor, _ string, _ domain.ActivityPosition, _ int) ([]domain.Activity, error) {
	if _, ok := m.members[actor]; !ok {
		return nil, nil
	}
	return m.events, nil
}
func (m *workspaceMemory) Members(_ context.Context, _, workspace, after string, _ int) ([]domain.Member, error) {
	out := []domain.Member{}
	for _, member := range m.members {
		if member.WorkspaceID == workspace && member.ID > after {
			out = append(out, member)
		}
	}
	return out, nil
}
func (m *workspaceMemory) Member(_ context.Context, workspace, id string) (domain.Member, error) {
	member, ok := m.members[id]
	if !ok || member.WorkspaceID != workspace {
		return domain.Member{}, api.NewNotFound("Member")
	}
	return member, nil
}
func (m *workspaceMemory) AddMember(_ context.Context, workspace, id, role string) (bool, error) {
	if _, ok := m.members[id]; ok {
		return false, nil
	}
	m.members[id] = domain.Member{ID: id, UserID: id, WorkspaceID: workspace, DisplayName: id, Email: *m.users[id].Email, Role: role, Status: "active"}
	return true, nil
}
func (m *workspaceMemory) SetRole(_ context.Context, _, id, role string) error {
	member := m.members[id]
	member.Role = role
	m.members[id] = member
	return nil
}
func (m *workspaceMemory) RemoveMember(_ context.Context, _, id string) error {
	delete(m.members, id)
	return nil
}
func (m *workspaceMemory) HasWorkspaceEmail(_ context.Context, _ string, email string) (bool, error) {
	for _, member := range m.members {
		if member.Email == email {
			return true, nil
		}
	}
	return false, nil
}
func (m *workspaceMemory) HasVerifiedEmail(_ context.Context, actor string) (bool, error) {
	return m.verified[actor], nil
}
func (m *workspaceMemory) CreateInvite(_ context.Context, invite domain.Invite) (domain.Invite, bool, error) {
	for _, existing := range m.invites {
		if existing.Email == invite.Email && existing.Status == "pending" {
			return existing, false, nil
		}
	}
	invite.Status, invite.OwnerID = "pending", m.workspace.OwnerID
	m.invites[invite.ID] = invite
	return invite, true, nil
}
func (m *workspaceMemory) WorkspaceInvite(_ context.Context, workspace, id string) (domain.Invite, error) {
	item, ok := m.invites[id]
	if !ok || item.WorkspaceID != workspace {
		return domain.Invite{}, api.NewNotFound("Invite")
	}
	return item, nil
}
func (m *workspaceMemory) RecipientInvite(ctx context.Context, actor, id string, hash []byte) (domain.Invite, error) {
	item, err := m.WorkspaceInvite(ctx, m.workspace.ID, id)
	if err != nil {
		return item, err
	}
	if item.Email != *m.users[actor].Email || (hash != nil && !bytes.Equal(m.links[id], hash)) {
		return domain.Invite{}, api.NewNotFound("Invite")
	}
	return item, nil
}
func (m *workspaceMemory) SetInviteLink(_ context.Context, id string, hash []byte) error {
	m.links[id] = bytes.Clone(hash)
	return nil
}
func (m *workspaceMemory) SetInviteStatus(_ context.Context, id, status, actor string) error {
	item := m.invites[id]
	item.Status, item.RespondedBy = status, actor
	m.invites[id] = item
	return nil
}
func (m *workspaceMemory) Invites(_ context.Context, _, workspace, after string, _ int) ([]domain.Invite, error) {
	out := []domain.Invite{}
	for _, invite := range m.invites {
		if invite.WorkspaceID == workspace && invite.ID > after {
			out = append(out, invite)
		}
	}
	return out, nil
}
func (m *workspaceMemory) Inbox(ctx context.Context, actor, after string, limit int) ([]domain.Invite, error) {
	items, err := m.Invites(ctx, actor, m.workspace.ID, after, limit)
	out := []domain.Invite{}
	for _, invite := range items {
		if invite.Email == *m.users[actor].Email && invite.Status == "pending" && m.verified[actor] {
			out = append(out, invite)
		}
	}
	return out, err
}

type workspaceRequest func(method, path, user, body string, status int) json.RawMessage

func workspaceFixture(t *testing.T) (*workspaceMemory, workspaceRequest) {
	t.Helper()
	memory := newWorkspaceMemory()
	router := chi.NewRouter()
	New(application.New(memory)).RegisterRoutes(router, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authHTTP.ContextKeyUserID, r.Header.Get("X-Test-Account"))))
		})
	})
	return memory, func(method, path, user, body string, status int) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Test-Account", user)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: wanted HTTP %d, got %d %s", method, path, status, res.Code, res.Body)
		}
		var out struct{ Data json.RawMessage }
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatalf("invalid response: %v", err)
		}
		return out.Data
	}
}

func TestWorkspaceAndFolderRoutes(t *testing.T) {
	memory, request := workspaceFixture(t)
	path := "/workspaces/" + testWorkspace
	create := `{"id":"` + testWorkspace + `","name":"  Roadmap  ","color":"#ABCDEF"}`
	request("POST", "/workspaces", testMember, create, 402)
	request("POST", "/workspaces", testOwner, `{"id":"bad","name":"Roadmap"}`, 400)
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":" "}`, 400)
	request("POST", "/workspaces", testOwner, `{"unexpected":true}`, 400)
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":"Roadmap","color":"blue"}`, 400)
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":"Roadmap","description":"`+strings.Repeat("x", 1001)+`"}`, 400)
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":"`+strings.Repeat("x", 8192)+`"}`, 413)
	request("GET", "/workspaces/invalid", testOwner, "", 404)
	result := request("POST", "/workspaces", testOwner, create, 201)
	if !bytes.Contains(result, []byte(`"name":"Roadmap"`)) || !bytes.Contains(result, []byte(`"color":"#abcdef"`)) {
		t.Fatalf("expected normalized workspace: %s", result)
	}
	request("POST", "/workspaces", testOwner, create, 201)
	request("POST", "/workspaces", testOwner, strings.Replace(create, "Roadmap", "Other", 1), 409)
	if len(memory.folders) != 2 || len(memory.events) != 1 {
		t.Fatal("workspace retry duplicated defaults or activity")
	}
	request("GET", "/workspaces", testOwner, "", 200)
	request("GET", "/workspaces?cursor=one&cursor=two", testOwner, "", 400)
	request("GET", path, testOwner, "", 200)
	request("GET", path, testOutsider, "", 404)
	request("GET", path, "", "", 403)
	request("PATCH", path, testOwner, `{}`, 400)
	request("PATCH", path, testOwner, `{"name":"Roadmap"}`, 200)
	request("PATCH", path, testOwner, `{"description":"Team plans"}`, 200)
	folders := path + "/folders"
	request("GET", folders, testOwner, "", 200)
	request("POST", folders, testOwner, `{"id":"`+testFolder+`","name":"Drafts"}`, 400)
	input := `{"id":"` + testFolder + `","name":"Drafts","visibility":"private"}`
	request("POST", folders, testOwner, input, 201)
	request("POST", folders, testOwner, input, 201)
	request("POST", folders, testOwner, strings.Replace(input, "Drafts", "Duplicate", 1), 409)
	request("PATCH", folders+"/"+testFolder, testOwner, `{"visibility":"secret"}`, 400)
	request("PATCH", folders+"/"+testFolder, testOwner, `{"name":"Drafts"}`, 200)
	request("PATCH", folders+"/"+testFolder, testOwner, `{"name":"Archive"}`, 200)
	memory.occupied = true
	request("DELETE", folders+"/"+testFolder, testOwner, "", 409)
	memory.occupied = false
	request("DELETE", folders+"/"+testFolder, testOwner, "", 200)
	request("GET", path+"/activity", testOwner, "", 200)
	request("GET", path+"/activity", testOutsider, "", 404)
	request("GET", path+"/activity?cursor=bad", testOwner, "", 400)
}

func TestInviteAndMemberRoutes(t *testing.T) {
	memory, request := workspaceFixture(t)
	path := "/workspaces/" + testWorkspace
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":"Team"}`, 201)
	createInvite := func(email string) string {
		t.Helper()
		raw := request("POST", path+"/invites", testOwner, fmt.Sprintf(`{"email":%q,"role":"member"}`, email), 201)
		var invite domain.Invite
		if err := json.Unmarshal(raw, &invite); err != nil || invite.ID == "" {
			t.Fatalf("bad invite: %s", raw)
		}
		return invite.ID
	}
	request("POST", path+"/invites", testOwner, `{"email":"not email","role":"member"}`, 400)
	request("POST", path+"/invites", testOwner, `{"email":"owner@example.test","role":"member"}`, 409)
	id := createInvite(" Member@Example.Test ")
	if createInvite("member@example.test") != id {
		t.Fatal("invite retry created another invitation")
	}
	request("POST", path+"/invites", testOwner, `{"email":"member@example.test","role":"admin"}`, 409)
	request("GET", path+"/invites", testOwner, "", 200)
	request("GET", "/me/invites", testMember, "", 200)
	request("POST", "/invites/"+id+"/accept", testMember, "", 403)
	request("POST", "/invites/"+id+"/accept-link", testMember, `{"token":"invalid"}`, 404)
	raw := request("POST", path+"/invites/"+id+"/link", testOwner, "", 200)
	var link struct{ Token string }
	if err := json.Unmarshal(raw, &link); err != nil || link.Token == "" {
		t.Fatalf("bad link response: %s", raw)
	}
	linkBody := fmt.Sprintf(`{"token":%q}`, link.Token)
	request("POST", "/invites/"+id+"/accept-link", testOutsider, linkBody, 404)
	request("POST", "/invites/"+id+"/accept-link", testMember, linkBody, 200)
	request("POST", "/invites/"+id+"/accept-link", testMember, linkBody, 200)
	if len(memory.members) != 2 || memory.members[testMember].Role != "member" {
		t.Fatal("acceptance did not grant one membership")
	}
	request("GET", path+"/invites", testMember, "", 403)
	request("GET", path+"/members", testMember, "", 200)
	request("PATCH", path, testMember, `{"name":"No"}`, 403)
	request("PATCH", path+"/members/"+testOwner, testOwner, `{"role":"member"}`, 409)
	request("PATCH", path+"/members/"+testMember, testOwner, `{"role":"owner"}`, 400)
	request("PATCH", path+"/members/"+testMember, testOwner, `{"role":"member"}`, 200)
	request("PATCH", path+"/members/"+testMember, testOwner, `{"role":"admin"}`, 200)
	request("DELETE", path+"/members/"+testOwner, testOwner, "", 409)
	request("DELETE", path+"/members/"+testMember, testOwner, "", 200)
	request("POST", "/invites/"+id+"/accept-link", testMember, linkBody, 404)
	request("POST", path+"/leave", testOwner, "", 409)

	id = createInvite("outsider@example.test")
	memory.verified[testOutsider] = true
	request("GET", "/me/invites", testOutsider, "", 200)
	request("POST", "/invites/"+id+"/decline", testOutsider, "", 200)
	request("POST", "/invites/"+id+"/accept", testOutsider, "", 409)
	revoked := createInvite("outsider@example.test")
	request("DELETE", path+"/invites/"+revoked, testOwner, "", 200)
	request("DELETE", path+"/invites/"+revoked, testOwner, "", 200)
	request("POST", path+"/invites/"+revoked+"/link", testOwner, "", 409)
	next := createInvite("outsider@example.test")
	request("POST", "/invites/"+next+"/accept", testOutsider, "", 200)
	request("POST", path+"/leave", testOutsider, "", 200)
	request("GET", path, testOutsider, "", 404)
}

func TestOccupiedFolderReview(t *testing.T) {
	memory, request := workspaceFixture(t)
	path := "/workspaces/" + testWorkspace
	request("POST", "/workspaces", testOwner, `{"id":"`+testWorkspace+`","name":"Team"}`, 201)
	source := path + "/folders/" + testFolder
	request("POST", path+"/folders", testOwner, `{"id":"`+testFolder+`","name":"Drafts","visibility":"private"}`, 201)
	var destination string
	for _, folder := range memory.folders {
		if folder.Name == "General" {
			destination = folder.ID
		}
	}
	memory.occupied = true
	memory.impact = domain.FolderImpact{CanvasCount: 2, TrashCount: 1, Review: "reviewed"}
	if preview := request("GET", source+"/impact", testOwner, "", 200); !bytes.Contains(preview, []byte(`"canvasCount":2`)) {
		t.Fatalf("incorrect preview %s", preview)
	}
	request("GET", source+"/impact", testOutsider, "", 404)
	request("PATCH", source, testOwner, `{"visibility":"public"}`, 409)
	request("PATCH", source, testOwner, `{"visibility":"public","review":"stale"}`, 409)
	memory.impact.BlockedCount = 1
	request("PATCH", source, testOwner, `{"visibility":"public","review":"reviewed"}`, 409)
	memory.impact.BlockedCount = 0
	request("PATCH", source, testOwner, `{"visibility":"public","review":"reviewed"}`, 200)
	request("DELETE", source, testOwner, "", 409)
	request("DELETE", source, testOwner, `{"destinationFolderId":"`+testFolder+`","expectedVisibility":"public","review":"reviewed"}`, 400)
	request("DELETE", source, testOwner, `{"destinationFolderId":"`+destination+`","expectedVisibility":"private","review":"reviewed"}`, 409)
	request("DELETE", source, testOwner, `{"destinationFolderId":"`+destination+`","expectedVisibility":"public","review":"reviewed"}`, 200)
	request("GET", source+"/impact", testOwner, "", 404)
}
