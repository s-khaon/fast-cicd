// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

// testSSHPrivateKey 在运行时生成一次性私钥，避免把私钥夹具提交到仓库（密钥扫描会命中）。
func testSSHPrivateKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func errorPayload(t *testing.T, body []byte) errorBody {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, string(body))
	}
	return envelope.Error
}

func seedCredential(t *testing.T, srv *Server, fs *fakeStore, spaceID, ownerID uuid.UUID, visibility, credType string) model.Credential {
	t.Helper()
	id := uuid.New()
	plain, _ := json.Marshal(map[string]string{"token": "test-token", "username": "git", "private_key": "key"})
	enc, err := srv.enc.Encrypt(plain, credentialAAD(spaceID, id))
	if err != nil {
		t.Fatal(err)
	}
	cred := model.Credential{
		ID: id, SpaceID: spaceID, OwnerUserID: ownerID, Visibility: visibility,
		Type: credType, PayloadEnc: enc, Fingerprint: "fp-test",
		AllowedUses: []string{"git_read", "registry_push", "ssh_read"},
		CreatedAt:   time.Now(), UpdatedAt: time.Now(),
	}
	fs.credentials = append(fs.credentials, cred)
	return cred
}

func TestMemberCanCreatePrivateCredentials(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleMember}

	cases := []struct {
		typ     string
		payload map[string]string
	}{
		{"git", map[string]string{"token": "ghp_test"}},
		{"gitlab", map[string]string{"token": "glpat_test"}},
		{"registry", map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "secret"}},
		{"ssh", map[string]string{"username": "git", "private_key": testSSHPrivateKey(t)}},
	}
	for _, tc := range cases {
		rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
			"type": tc.typ, "visibility": "private", "payload": tc.payload,
		}, token)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s create status=%d body=%s", tc.typ, rec.Code, rec.Body.String())
		}
	}
}

func TestMemberCannotCreateSharedCredential(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleMember}
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "git", "visibility": "shared", "payload": map[string]string{"token": "x"},
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := errorPayload(t, rec.Body.Bytes())
	if body.Code != "FORBIDDEN_PERMISSION" || body.Action != "credential.create" {
		t.Fatalf("unexpected body: %+v", body)
	}
	if len(body.RequiredPermissions) != 1 || body.RequiredPermissions[0] != authz.CredentialCreateShared {
		t.Fatalf("required_permissions=%v", body.RequiredPermissions)
	}
}

func TestCredentialTestAndRevokeRules(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleMember}
	srv.credentialTester = func(context.Context, credentialTestRequest) credentialTestResult {
		return credentialTestResult{OK: true, Provider: "git"}
	}

	// member 创建并测试自己的 private 凭证。
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "git", "visibility": "private", "payload": map[string]string{"token": "ghp_test"},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created model.Credential
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", map[string]any{
		"credential_id": created.ID.String(),
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("member test own private status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 他人的 private：404，不泄露存在性。
	other := seedCredential(t, srv, fs, spaceA, uuid.New(), "private", "git")
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", map[string]any{"credential_id": other.ID.String()}, token); rec.Code != http.StatusNotFound {
		t.Fatalf("member test other's private status=%d", rec.Code)
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/credentials/"+other.ID.String(), map[string]any{}, token); rec.Code != http.StatusNotFound {
		t.Fatalf("member revoke other's private status=%d", rec.Code)
	}

	// shared：member 不能测试/撤销。
	shared := seedCredential(t, srv, fs, spaceA, fs.user.ID, "space", "git")
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", map[string]any{"credential_id": shared.ID.String()}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("member test shared status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/credentials/"+shared.ID.String(), map[string]any{}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("member revoke shared status=%d", rec.Code)
	}

	// member 撤销自己的 private 成功。
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/credentials/"+created.ID.String(), map[string]any{}, token); rec.Code != http.StatusOK {
		t.Fatalf("member revoke own private status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestOwnerCanTestAndRevokeSharedCredential(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	srv.credentialTester = func(context.Context, credentialTestRequest) credentialTestResult {
		return credentialTestResult{OK: true, Provider: "git"}
	}
	shared := seedCredential(t, srv, fs, spaceA, fs.user.ID, "space", "git")
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", map[string]any{"credential_id": shared.ID.String()}, token); rec.Code != http.StatusOK {
		t.Fatalf("owner test shared status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/credentials/"+shared.ID.String(), map[string]any{}, token); rec.Code != http.StatusOK {
		t.Fatalf("owner revoke shared status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestViewerIsReadOnly(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleViewer}
	if rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/members", nil, token); rec.Code != http.StatusOK {
		t.Fatalf("viewer members read status=%d", rec.Code)
	}
	writes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/credentials", map[string]any{}},
		{http.MethodDelete, "/credentials/" + uuid.NewString(), map[string]any{}},
		{http.MethodPatch, "/credentials/" + uuid.NewString(), map[string]any{}},
		{http.MethodPost, "/credentials/test", map[string]any{}},
		{http.MethodPost, "/credentials/ssh-key", map[string]any{}},
		{http.MethodPost, "/targets", map[string]any{}},
		{http.MethodDelete, "/targets/" + uuid.NewString(), map[string]any{}},
		{http.MethodPost, "/members", map[string]any{}},
		{http.MethodPost, "/projects", map[string]any{}},
		{http.MethodPost, "/projects/detect", map[string]any{}},
		{http.MethodPost, "/projects/" + uuid.NewString() + "/builds", map[string]any{}},
		{http.MethodPost, "/demo-projects", map[string]any{}},
	}
	for _, tc := range writes {
		rec := doRequest(t, srv.Handler(), tc.method, "/api/v1/spaces/"+spaceA.String()+tc.path, tc.body, token)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s status=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		body := errorPayload(t, rec.Body.Bytes())
		if body.Code != "FORBIDDEN_PERMISSION" || len(body.RequiredPermissions) == 0 {
			t.Fatalf("viewer %s %s missing required_permissions: %+v", tc.method, tc.path, body)
		}
	}
}

func TestAdminDefaultMatrix(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleAdmin}

	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "git", "visibility": "shared", "payload": map[string]string{"token": "x"},
	}, token); rec.Code != http.StatusCreated {
		t.Fatalf("admin create shared status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members", map[string]any{
		"email": "new@example.com", "role": "member",
	}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("admin invite status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCustomRoleCRUDAndProtection(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/roles", map[string]any{
		"name": "developer", "description": "dev", "permissions": []string{authz.ProjectRead, authz.BuildTrigger},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create role status=%d body=%s", rec.Code, rec.Body.String())
	}
	var role model.Role
	if err := json.Unmarshal(rec.Body.Bytes(), &role); err != nil {
		t.Fatal(err)
	}

	// 防提权：自定义角色不能包含 role.manage。
	rec = doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/roles", map[string]any{
		"name": "evil", "permissions": []string{authz.RoleManage},
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("escalation status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 系统角色不可编辑。
	var systemRoleID uuid.UUID
	for _, r := range stateRolesForTest(fs) {
		if r.Name == model.RoleMember {
			systemRoleID = r.ID
		}
	}
	if rec := doRequest(t, srv.Handler(), http.MethodPatch, "/api/v1/spaces/"+spaceA.String()+"/roles/"+systemRoleID.String(), map[string]any{
		"name": "member", "permissions": []string{authz.ProjectRead},
	}, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("system role update status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 分配后不能删除。
	dev := model.User{ID: uuid.New(), Email: "dev@example.com", DisplayName: "Dev", Status: "ACTIVE"}
	fs.users[dev.Email] = dev
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members", map[string]any{
		"email": dev.Email, "role_id": role.ID.String(),
	}, token); rec.Code != http.StatusCreated {
		t.Fatalf("assign role status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/roles/"+role.ID.String(), map[string]any{}, token); rec.Code != http.StatusConflict {
		t.Fatalf("delete assigned role status=%d body=%s", rec.Code, rec.Body.String())
	}
	memberRole, _ := fs.GetSystemRole(context.Background(), model.RoleMember)
	if rec := doRequest(t, srv.Handler(), http.MethodPatch, "/api/v1/spaces/"+spaceA.String()+"/members/"+dev.ID.String(), map[string]any{
		"role_id": memberRole.ID.String(),
	}, token); rec.Code != http.StatusOK {
		t.Fatalf("change member role status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/roles/"+role.ID.String(), map[string]any{}, token); rec.Code != http.StatusOK {
		t.Fatalf("delete unassigned role status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func stateRolesForTest(fs *fakeStore) []model.Role {
	out := []model.Role{}
	for _, name := range model.SystemRoleNames {
		out = append(out, fakeSystemRole(name))
	}
	for _, r := range fs.roles {
		out = append(out, r)
	}
	return out
}

func TestInvitationCarriesRoleID(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	adminRole, _ := fs.GetSystemRole(context.Background(), model.RoleAdmin)
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members", map[string]any{
		"email": "invite-admin@example.com", "role_id": adminRole.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite status=%d body=%s", rec.Code, rec.Body.String())
	}
	found := false
	for _, inv := range fs.invitations {
		if inv.Email == "invite-admin@example.com" {
			found = inv.RoleID == adminRole.ID
		}
	}
	if !found {
		t.Fatal("invitation role_id not persisted")
	}
}

func TestMeAndPermissionsExposeEffectivePermissions(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleMember}

	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/me?space_id="+spaceA.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("me status=%d body=%s", rec.Code, rec.Body.String())
	}
	var me struct {
		Permissions []string   `json:"permissions"`
		Role        model.Role `json:"role"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if me.Role.Name != model.RoleMember || len(me.Permissions) == 0 {
		t.Fatalf("me payload: %+v", me)
	}
	rec = doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/permissions", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("permissions status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !json.Valid(rec.Body.Bytes()) {
		t.Fatal("permissions response is not JSON")
	}
}

func TestTransferSpaceOwner(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	dev := model.User{ID: uuid.New(), Email: "transfer@example.com", DisplayName: "Transfer", Status: "ACTIVE"}
	fs.users[dev.Email] = dev
	memberRole, _ := fs.GetSystemRole(context.Background(), model.RoleMember)
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members", map[string]any{
		"email": dev.Email, "role_id": memberRole.ID.String(),
	}, token); rec.Code != http.StatusCreated {
		t.Fatalf("add member status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/transfer", map[string]any{
		"user_id": uuid.NewString(),
	}, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("transfer non-member status=%d", rec.Code)
	}
	if rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/transfer", map[string]any{
		"user_id": dev.ID.String(),
	}, token); rec.Code != http.StatusOK {
		t.Fatalf("transfer status=%d body=%s", rec.Code, rec.Body.String())
	}
	newOwner, err := fs.GetMembership(context.Background(), spaceA, dev.ID)
	if err != nil || newOwner.Role != model.RoleOwner {
		t.Fatalf("new owner membership: %+v err=%v", newOwner, err)
	}
	oldOwner, err := fs.GetMembership(context.Background(), spaceA, fs.user.ID)
	if err != nil || oldOwner.Role != model.RoleAdmin {
		t.Fatalf("old owner membership: %+v err=%v", oldOwner, err)
	}
}

func TestCustomRolePermissionEnforced(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	custom := model.Role{
		ID: uuid.New(), SpaceID: &spaceA, Name: "auditor",
		Permissions: []string{authz.AuditRead}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	fs.roles[custom.ID] = custom
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: custom.Name, RoleID: custom.ID, Permissions: custom.Permissions}

	if rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/audit-events", nil, token); rec.Code != http.StatusOK {
		t.Fatalf("auditor read audit status=%d", rec.Code)
	}
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/projects", map[string]any{}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("auditor create project status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := errorPayload(t, rec.Body.Bytes())
	if body.RequiredPermissions[0] != authz.ProjectCreate || body.Action != "project.create" {
		t.Fatalf("unexpected 403: %+v", body)
	}
}
