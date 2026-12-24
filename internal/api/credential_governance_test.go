// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestCredentialReferencesAndRevokeGuard(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()

	credID := uuid.New()
	now := time.Unix(1000, 0)
	st.credentials = append(st.credentials, model.Credential{
		ID: credID, SpaceID: spaceID, OwnerUserID: st.user.ID, Visibility: "space",
		Type: model.CredentialSAToken, AllowedUses: []string{"kube_deploy"}, Fingerprint: "sha256:kube",
		PayloadEnc: "v1:cipher", CreatedAt: now, UpdatedAt: now,
	})
	targetID := uuid.New()
	st.targets = append(st.targets, model.Target{
		ID: targetID, SpaceID: spaceID, Name: "prod", Namespace: "app-prod",
		CredentialID: credID, Status: model.TargetVerified,
	})
	projectID := uuid.New()
	st.projects[projectID] = model.Project{
		ID: projectID, SpaceID: spaceID, Name: "cred-app", SourceKind: model.SourceGitHub,
		SourceCredentialID: &credID, RegistryCredentialID: &credID,
		Status: model.ProjectReady, CreatedAt: now, UpdatedAt: now,
	}
	privateID := uuid.New()
	st.credentials = append(st.credentials, model.Credential{
		ID: privateID, SpaceID: spaceID, OwnerUserID: uuid.New(), Visibility: "private",
		Type: model.CredentialGit, Fingerprint: "sha256:private", CreatedAt: now, UpdatedAt: now,
	})

	base := "/api/v1/spaces/" + spaceID.String() + "/credentials"

	// 列表返回引用计数（target 1 + 项目源码 1 + 项目镜像仓库 1）。
	rec := doRequest(t, h, http.MethodGet, base, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list credentials = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.Credential `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list.Items {
		if item.ID == credID {
			found = true
			if item.UsageCount != 3 || item.RevokedAt != nil {
				t.Fatalf("credential usage = %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("credential missing from list")
	}

	// 引用关系接口。
	rec = doRequest(t, h, http.MethodGet, base+"/"+credID.String()+"/references", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("references = %d body=%s", rec.Code, rec.Body.String())
	}
	var refs struct {
		CredentialID string                     `json:"credential_id"`
		Revoked      bool                       `json:"revoked"`
		Total        int                        `json:"total"`
		References   model.CredentialReferences `json:"references"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refs); err != nil {
		t.Fatal(err)
	}
	if refs.CredentialID != credID.String() || refs.Total != 3 || len(refs.References.Targets) != 1 ||
		refs.References.Targets[0].Name != "prod" || len(refs.References.SourceProjects) != 1 ||
		len(refs.References.RegistryProjects) != 1 || refs.Revoked {
		t.Fatalf("references = %+v", refs)
	}
	// 他人 private 凭证不暴露引用关系；不存在返回 404。
	if rec := doRequest(t, h, http.MethodGet, base+"/"+privateID.String()+"/references", nil, token); rec.Code != http.StatusNotFound {
		t.Fatalf("private references = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodGet, base+"/"+uuid.NewString()+"/references", nil, token); rec.Code != http.StatusNotFound {
		t.Fatalf("missing references = %d body=%s", rec.Code, rec.Body.String())
	}

	// 未解除引用时撤销返回 409，且凭证保持有效。
	rec = doRequest(t, h, http.MethodDelete, base+"/"+credID.String(), map[string]any{}, token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CREDENTIAL_IN_USE") ||
		!strings.Contains(rec.Body.String(), "prod") || !strings.Contains(rec.Body.String(), "cred-app") {
		t.Fatalf("in-use revoke = %d body=%s", rec.Code, rec.Body.String())
	}
	for _, item := range st.credentials {
		if item.ID == credID && item.RevokedAt != nil {
			t.Fatal("credential revoked despite in-use guard")
		}
	}

	// force=true 强制撤销成功，并可在撤销后继续查看引用关系。
	rec = doRequest(t, h, http.MethodDelete, base+"/"+credID.String()+"?force=true", map[string]any{}, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"forced":true`) {
		t.Fatalf("force revoke = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, base+"/"+credID.String()+"/references", nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revoked":true`) {
		t.Fatalf("references after revoke = %d body=%s", rec.Code, rec.Body.String())
	}
	foundAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "credential.revoke" && event.ResourceID == credID.String() && event.Result == "SUCCESS" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing credential.revoke audit: %+v", st.auditEvents)
	}
}
