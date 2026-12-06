package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/auth"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/modules/workspace"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWorkspaceFoundationWithPostgres(t *testing.T) {
	dsn := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if testing.Short() || dsn == "" {
		t.Skip("requires a migrated PostgreSQL test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	config, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authModule := auth.NewModule(pool, config, logger)
	router := NewRouter(RouterDeps{Config: config, Logger: logger, DBPool: pool, AuthModule: authModule,
		BillingHandler: billing.NewModule(pool, config), WorkspaceModule: workspace.NewModule(pool)})
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	account := func(anonymous bool) (string, string) {
		t.Helper()
		id := uuid.NewString()
		exec("INSERT INTO users (id,is_anonymous,display_name) VALUES ($1,$2,'Workspace tester')", id, anonymous)
		t.Cleanup(func() {
			for _, query := range []string{"DELETE FROM drawings WHERE user_id=$1", "DELETE FROM workspaces WHERE owner_id=$1", "DELETE FROM users WHERE id=$1"} {
				if _, err := pool.Exec(context.Background(), query, id); err != nil {
					t.Error(err)
				}
			}
		})
		token, _, err := authModule.TokenService.GenerateAccessToken(&authDomain.User{ID: id, IsAnonymous: anonymous})
		if err != nil {
			t.Fatal(err)
		}
		return id, token
	}
	_, guest := account(true)
	member, memberToken := account(false)
	outsider, outsiderToken := account(false)
	recipient, recipientToken := account(false)
	passwordUser, passwordToken := account(false)
	owner, ownerToken := account(false)
	call := func(method, path, token, body string, status int, code string) json.RawMessage {
		t.Helper()
		resource := "/api/v1/workspaces" + path
		if strings.HasPrefix(path, "/me/") || strings.HasPrefix(path, "/invites/") {
			resource = "/api/v1" + path
		}
		req := httptest.NewRequest(method, resource, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var result struct {
			Data  json.RawMessage
			Error struct{ Code string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s %s: status %d: %s", method, path, rec.Code, rec.Body.String())
		}
		if rec.Code != status || result.Error.Code != code || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s expected %d %s, got %d: %s", method, path, status, code, rec.Code, rec.Body.String())
		}
		return result.Data
	}
	w := uuid.NewString()
	payload := func(id string) string { return "{\"id\":\"" + id + "\",\"name\":\"Systems\"}" }
	call("GET", "", "", "", 401, "UNAUTHORIZED")
	call("GET", "", guest, "", 403, "FORBIDDEN")
	call("POST", "", ownerToken, payload(w), 402, "PLUS_REQUIRED")
	exec("UPDATE users SET subscription_tier='Plus',subscription_status='active' WHERE id=$1", owner)
	first := call("POST", "", ownerToken, payload(w), 201, "")
	replay := call("POST", "", ownerToken, payload(w), 201, "")
	if string(first) != string(replay) {
		t.Fatal("replay changed workspace")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM workspace_activities WHERE workspace_id=$1 AND type='workspace_created'", w).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one create event: %d %v", count, err)
	}
	path := "/" + w
	call("GET", path+"?token="+ownerToken, "", "", 401, "UNAUTHORIZED")
	detailedID := uuid.NewString()
	detailBody := `{"id":"` + detailedID + `","name":"Detailed","description":"  Planning notes  ","color":"#2563EB"}`
	details := call("POST", "", ownerToken, detailBody, 201, "")
	if !strings.Contains(string(details), `"description":"Planning notes"`) || !strings.Contains(string(details), `"color":"#2563eb"`) {
		t.Fatalf("create settings were not persisted: %s", details)
	}
	if replay := call("POST", "", ownerToken, detailBody, 201, ""); string(replay) != string(details) {
		t.Fatal("workspace create retry changed settings")
	}
	folders := func(token string) []domain.Folder {
		t.Helper()
		var result struct{ Items []domain.Folder }
		if err := json.Unmarshal(call("GET", path+"/folders", token, "", 200, ""), &result); err != nil {
			t.Fatal(err)
		}
		return result.Items
	}
	if got := folders(ownerToken); len(got) != 2 {
		t.Fatalf("owner did not see both defaults: %v", got)
	}
	call("GET", path+"/folders", outsiderToken, "", 404, "NOT_FOUND")
	exec("INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'member')", w, member)
	if got := folders(memberToken); len(got) != 1 || got[0].Name != "General" {
		t.Fatalf("member saw incorrect folders: %v", got)
	}
	call("PATCH", path, memberToken, "{\"name\":\"Forbidden\"}", 403, "FORBIDDEN")
	call("PATCH", path, ownerToken, "{\"name\":\"Updated\",\"description\":\"Test\"}", 200, "")
	activityPath := path + "/activity"
	call("GET", activityPath, "", "", 401, "UNAUTHORIZED")
	call("GET", activityPath, guest, "", 403, "FORBIDDEN")
	call("GET", activityPath, outsiderToken, "", 404, "NOT_FOUND")
	call("GET", activityPath+"?cursor=bogus", ownerToken, "", 400, "BAD_REQUEST")
	shared := uuid.NewString()
	call("POST", path+"/folders", ownerToken, `{"id":"`+shared+`","name":"Shared milestone","visibility":"public"}`, 201, "")
	if got := call("GET", activityPath, memberToken, "", 200, ""); !strings.Contains(string(got), "Shared milestone") {
		t.Fatal("an active Free member could not see shared folder activity")
	}
	call("PATCH", path+"/folders/"+shared, ownerToken, `{"visibility":"private","name":"Confidential milestone"}`, 200, "")
	if got := call("GET", activityPath, memberToken, "", 200, ""); strings.Contains(string(got), "milestone") {
		t.Fatal("activity leaked a folder after it became private")
	}
	call("DELETE", path+"/folders/"+shared, ownerToken, "", 200, "")
	folder := uuid.NewString()
	body := "{\"id\":\"" + folder + "\",\"name\":\"Restricted\",\"visibility\":\"private\"}"
	call("POST", path+"/folders", ownerToken, body, 201, "")
	call("POST", path+"/folders", ownerToken, body, 201, "")
	if got := folders(memberToken); len(got) != 1 {
		t.Fatalf("private folder leaked: %v", got)
	}
	other := uuid.NewString()
	call("POST", "", ownerToken, payload(other), 201, "")
	call("PATCH", "/"+other+"/folders/"+folder, ownerToken, "{\"name\":\"Forbidden\"}", 404, "NOT_FOUND")
	folderPath := path + "/folders/" + folder
	call("PATCH", folderPath, ownerToken, "{\"name\":\"Restricted updated\"}", 200, "")
	drawing := uuid.NewString()
	exec("INSERT INTO drawings (id,user_id,created_by,updated_by,workspace_id,folder_id) VALUES ($1,$2,$2,$2,$3,$4)", drawing, owner, w, folder)
	call("PATCH", folderPath, ownerToken, "{\"visibility\":\"public\"}", 409, "CONFLICT")
	call("DELETE", folderPath, ownerToken, "", 409, "FOLDER_NOT_EMPTY")
	exec("DELETE FROM drawings WHERE id=$1", drawing)
	call("DELETE", folderPath, ownerToken, "", 200, "")
	exec("UPDATE workspace_members SET status='suspended' WHERE workspace_id=$1 AND user_id=$2", w, member)
	call("GET", path+"/folders", memberToken, "", 404, "NOT_FOUND")
	call("GET", activityPath, memberToken, "", 404, "NOT_FOUND")

	email := recipient + "@example.test"
	exec("UPDATE users SET email=$2,password_hash='password-only-fixture' WHERE id=$1", recipient, email)
	invite := func(workspace, address string) domain.Invite {
		t.Helper()
		var result domain.Invite
		body := `{"email":"` + address + `","role":"member"}`
		if err := json.Unmarshal(call("POST", workspace+"/invites", ownerToken, body, 201, ""), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	created := invite(path, strings.ToUpper(email))
	if duplicate := invite(path, email); duplicate.ID != created.ID || created.Email != email {
		t.Fatal("the duplicate invite did not reuse the normalized pending invitation")
	}
	accept := "/invites/" + created.ID + "/accept"
	if got := call("GET", "/me/invites", recipientToken, "", 200, ""); strings.Contains(string(got), created.ID) {
		t.Fatal("password-only account was shown an invitation")
	}
	call("POST", accept, recipientToken, "", 403, "VERIFIED_EMAIL_REQUIRED")
	passwordEmail := passwordUser + "@example.test"
	exec("UPDATE users SET email=$2,password_hash='password-only-fixture' WHERE id=$1", passwordUser, passwordEmail)
	passwordInvite := invite(path, passwordEmail)
	linkPath := path + "/invites/" + passwordInvite.ID + "/link"
	redeemPath := "/invites/" + passwordInvite.ID + "/accept-link"
	call("POST", linkPath, outsiderToken, "", 404, "NOT_FOUND")
	mint := func(path string) string {
		t.Helper()
		var link struct{ Token string }
		if err := json.Unmarshal(call("POST", path, ownerToken, "", 200, ""), &link); err != nil || len(link.Token) != 43 {
			t.Fatal("missing invite link token")
		}
		return link.Token
	}
	tokenBody := func(token string) string { return `{"token":"` + token + `"}` }
	previousLink, activeLink := mint(linkPath), mint(linkPath)
	call("POST", redeemPath, passwordToken, tokenBody(previousLink), 404, "NOT_FOUND")
	call("POST", redeemPath, outsiderToken, tokenBody(activeLink), 404, "NOT_FOUND")
	call("POST", redeemPath, "", tokenBody(activeLink), 401, "UNAUTHORIZED")
	if inbox := call("GET", "/me/invites", passwordToken, "", 200, ""); strings.Contains(string(inbox), passwordInvite.ID) {
		t.Fatal("minting a link exposed the password account inbox")
	}
	if outgoing := call("GET", path+"/invites", ownerToken, "", 200, ""); strings.Contains(string(outgoing), activeLink) {
		t.Fatal("outgoing list exposed the link token")
	}
	call("POST", redeemPath, passwordToken, tokenBody(activeLink), 200, "")
	call("POST", redeemPath, passwordToken, tokenBody(activeLink), 200, "")
	call("DELETE", path+"/members/"+passwordUser, ownerToken, "", 200, "")
	call("POST", redeemPath, passwordToken, tokenBody(activeLink), 404, "NOT_FOUND")
	expiringLink := invite(path, passwordEmail)
	expiringToken := mint(path + "/invites/" + expiringLink.ID + "/link")
	exec("UPDATE workspace_invites SET expires_at=clock_timestamp()-interval '1 second' WHERE id=$1", expiringLink.ID)
	call("POST", "/invites/"+expiringLink.ID+"/accept-link", passwordToken, tokenBody(expiringToken), 409, "CONFLICT")
	revokedLink := invite(path, passwordEmail)
	revokedToken := mint(path + "/invites/" + revokedLink.ID + "/link")
	call("DELETE", path+"/invites/"+revokedLink.ID, ownerToken, "", 200, "")
	call("POST", "/invites/"+revokedLink.ID+"/accept-link", passwordToken, tokenBody(revokedToken), 409, "CONFLICT")
	exec("UPDATE users SET password_hash=NULL,google_subject=$1 WHERE id=$1", recipient)
	exec("UPDATE users SET email=$2,google_subject=$1 WHERE id=$1", outsider, outsider+"@example.test")
	call("POST", accept, outsiderToken, "", 404, "NOT_FOUND")
	if got := call("GET", "/me/invites", recipientToken, "", 200, ""); !strings.Contains(string(got), created.ID) {
		t.Fatal("verified recipient did not receive their invitation")
	}
	call("POST", accept, recipientToken, "", 200, "")
	call("POST", accept, recipientToken, "", 200, "")
	call("GET", path+"/invites", recipientToken, "", 403, "FORBIDDEN")
	call("PATCH", path+"/members/"+recipient, ownerToken, `{"role":"admin"}`, 200, "")
	if got := string(call("GET", activityPath, recipientToken, "", 200, "")); strings.Contains(got, email) || strings.Contains(got, "Restricted") || !strings.Contains(got, "member_joined") || !strings.Contains(got, "member_role_updated") {
		t.Fatalf("admin received incorrect activity: %s", got)
	}
	call("PATCH", path+"/members/"+owner, ownerToken, `{"role":"member"}`, 409, "CONFLICT")
	call("POST", path+"/leave", ownerToken, "", 409, "CONFLICT")
	exec("INSERT INTO drawings (id,user_id,created_by,updated_by,workspace_id,private_member_ids,collaborator_ids) VALUES ($1,$2,$2,$2,$3,jsonb_build_array($4::text),jsonb_build_array($4::text))", drawing, owner, w, recipient)
	call("DELETE", path+"/members/"+recipient, ownerToken, "", 200, "")
	call("GET", path+"/folders", recipientToken, "", 404, "NOT_FOUND")
	call("GET", activityPath, recipientToken, "", 404, "NOT_FOUND")
	call("POST", accept, recipientToken, "", 404, "NOT_FOUND")
	var aclRemaining bool
	if err := pool.QueryRow(ctx, "SELECT private_member_ids ? $2 OR collaborator_ids ? $2 FROM drawings WHERE id=$1", drawing, recipient).Scan(&aclRemaining); err != nil || aclRemaining {
		t.Fatalf("drawing access was not cleared: %t %v", aclRemaining, err)
	}

	newInvite := invite(path, email)
	call("DELETE", path+"/invites/"+newInvite.ID, ownerToken, "", 200, "")
	call("POST", "/invites/"+newInvite.ID+"/accept", recipientToken, "", 409, "CONFLICT")
	expired := invite(path, email)
	exec("UPDATE workspace_invites SET expires_at=clock_timestamp() - interval '1 second' WHERE id=$1", expired.ID)
	call("POST", "/invites/"+expired.ID+"/accept", recipientToken, "", 409, "CONFLICT")
	afterExpiry := invite(path, email)
	if afterExpiry.ID == expired.ID {
		t.Fatal("an expired invitation blocked a new invitation")
	}
	call("POST", "/invites/"+afterExpiry.ID+"/decline", recipientToken, "", 200, "")
	leaveInvite := invite(path, email)
	call("POST", "/invites/"+leaveInvite.ID+"/accept", recipientToken, "", 200, "")
	call("POST", path+"/leave", recipientToken, "", 200, "")
	call("GET", path, recipientToken, "", 404, "NOT_FOUND")

	racingInvite := invite(path, email)
	start := make(chan struct{})
	results := make(chan int, 2)
	mutateInvite := func(method, resource, token string) {
		<-start
		request := httptest.NewRequest(method, "/api/v1"+resource, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		results <- recorder.Code
	}
	go mutateInvite("POST", "/invites/"+racingInvite.ID+"/accept", recipientToken)
	go mutateInvite("DELETE", "/workspaces"+path+"/invites/"+racingInvite.ID, ownerToken)
	close(start)
	a, b := <-results, <-results
	if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
		t.Fatalf("accept/revoke race must have one winner, got %d and %d", a, b)
	}
	var consistent bool
	if err := pool.QueryRow(ctx, `SELECT (i.status='accepted' AND EXISTS (
		SELECT 1 FROM workspace_members m WHERE m.workspace_id=i.workspace_id AND m.user_id=$2
	)) OR (i.status='revoked' AND NOT EXISTS (
		SELECT 1 FROM workspace_members m WHERE m.workspace_id=i.workspace_id AND m.user_id=$2
	)) FROM workspace_invites i WHERE i.id=$1`, racingInvite.ID, recipient).Scan(&consistent); err != nil || !consistent {
		t.Fatalf("accept/revoke race left inconsistent membership: %t %v", consistent, err)
	}

	pending := invite("/"+other, email)
	exec("UPDATE users SET subscription_status='inactive' WHERE id=$1", owner)
	call("PATCH", path, ownerToken, "{\"name\":\"Outdated\"}", 402, "PLUS_REQUIRED")
	call("POST", "/invites/"+pending.ID+"/accept", recipientToken, "", 402, "PLUS_REQUIRED")
	call("GET", path, ownerToken, "", 200, "")
	if got := string(call("GET", activityPath, ownerToken, "", 200, "")); !strings.Contains(got, email) || !strings.Contains(got, "Restricted") || !strings.Contains(got, "invite_declined") {
		t.Fatalf("owner activity omitted private events: %s", got)
	}

	t.Run("activity keyset pagination", func(t *testing.T) {
		exec("UPDATE workspace_members SET status='active' WHERE workspace_id=$1 AND user_id=$2", w, member)
		call("GET", "/"+other+"/activity", memberToken, "", 404, "NOT_FOUND")
		// Give every seeded event the same timestamp, with hidden events ahead of the first visible page.
		exec(`INSERT INTO workspace_activities (id,workspace_id,type,actor_id,actor_name,target_id,target_name,target_type,team_visible,created_at)
		 SELECT $1 || CASE WHEN n<=55 THEN '-visible-' ELSE '-z-hidden-' END || lpad(n::text,3,'0'), $1,
		 CASE WHEN n<=55 THEN 'workspace_updated' ELSE 'invite_created' END,$2,'Tester',$1,
		 CASE WHEN n<=55 THEN 'Visible' ELSE 'Private address' END,
		 CASE WHEN n<=55 THEN 'workspace' ELSE 'invite' END,n<=55,now()+interval '1 minute'
		 FROM generate_series(1,110) n`, w, owner)
		type page struct {
			Items      []domain.Activity
			NextCursor string
		}
		load := func(path string) page {
			t.Helper()
			var entries page
			if err := json.Unmarshal(call("GET", path, memberToken, "", 200, ""), &entries); err != nil {
				t.Fatal(err)
			}
			return entries
		}
		first := load(activityPath)
		if len(first.Items) != 50 || first.NextCursor == "" || first.Items[0].ID != w+"-visible-055" || first.Items[49].ID != w+"-visible-006" {
			t.Fatalf("incorrect first page: %+v", first)
		}
		second := load(activityPath + "?cursor=" + first.NextCursor)
		if len(second.Items) < 5 || second.Items[0].ID != w+"-visible-005" || second.Items[4].ID != w+"-visible-001" || second.NextCursor != "" {
			t.Fatalf("incorrect second page: %+v", second)
		}
	})

	t.Run("refresh token can be exchanged once", func(t *testing.T) {
		raw, hash, expiry, err := authModule.TokenService.GenerateRefreshToken()
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO auth_refresh_tokens (id,user_id,token_hash,expires_at) VALUES ($1,$2,$3,$4)", uuid.NewString(), owner, hash, expiry)
		start := make(chan struct{})
		codes := make(chan int, 2)
		for range 2 {
			go func() {
				<-start
				req := httptest.NewRequest("POST", "/api/v1/auth/refresh", strings.NewReader(`{"refreshToken":"`+raw+`"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				codes <- rec.Code
			}()
		}
		close(start)
		first, second := <-codes, <-codes
		if !((first == 200 && second == 401) || (first == 401 && second == 200)) {
			t.Fatalf("expected one successful refresh, got %d and %d", first, second)
		}
	})
}
