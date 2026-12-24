// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func addFakeMember(t *testing.T, srv *Server, fs *fakeStore, spaceID uuid.UUID, email, role string) (model.User, string) {
	t.Helper()
	user := model.User{
		ID: uuid.New(), Email: email, DisplayName: strings.Split(email, "@")[0], Status: "ACTIVE",
	}
	fs.users[email] = user
	fs.extraMembers = append(fs.extraMembers, model.Membership{
		SpaceID: spaceID, UserID: user.ID, Role: role, RoleID: fakeSystemRoleID(role),
	})
	return user, srv.sessions.Issue(user.ID.String(), 1000)
}

type approvalTestSetup struct {
	st             *m2Store
	srv            *Server
	h              http.Handler
	project        model.Project
	spaceID        uuid.UUID
	token          string
	dev            model.Target
	prod           model.Target
	approver1      model.User
	approver1Token string
	approver2      model.User
	approver2Token string
	memberToken    string
}

func newApprovalSetup(t *testing.T, approvalRequired bool, approvalCount int) approvalTestSetup {
	t.Helper()
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	proj := seeded.project
	devTarget := st.targets[seeded.target.ID]
	devTarget.BaseDomain = "dev.example.com"
	st.targets[devTarget.ID] = devTarget
	seeded.target = devTarget
	prodTarget := model.Target{
		ID: uuid.New(), SpaceID: spaceID, Name: "prod", Namespace: "app-prod", IngressClass: "traefik",
		BaseDomain: "prod.example.com", CredentialID: devTarget.CredentialID, Status: model.TargetVerified,
	}
	st.targets[prodTarget.ID] = prodTarget
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + proj.ID.String()
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": devTarget.ID.String(), "auto_promote": false},
			{"name": "prod", "target_id": prodTarget.ID.String(), "auto_promote": false,
				"approval_required": approvalRequired, "approval_count": approvalCount},
		},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put envs = %d body=%s", rec.Code, rec.Body.String())
	}
	approver1, approver1Token := addFakeMember(t, srv, st.fakeStore, spaceID, "approver1@example.com", model.RoleAdmin)
	approver2, approver2Token := addFakeMember(t, srv, st.fakeStore, spaceID, "approver2@example.com", model.RoleAdmin)
	_, memberToken := addFakeMember(t, srv, st.fakeStore, spaceID, "member@example.com", model.RoleMember)
	return approvalTestSetup{
		st: st, srv: srv, h: h, project: proj, spaceID: spaceID, token: token,
		dev: devTarget, prod: prodTarget,
		approver1: approver1, approver1Token: approver1Token,
		approver2: approver2, approver2Token: approver2Token,
		memberToken: memberToken,
	}
}

func TestEnvironmentApprovalFlow(t *testing.T) {
	s := newApprovalSetup(t, true, 2)
	h := s.h
	proj := s.project
	base := "/api/v1/spaces/" + s.spaceID.String() + "/projects/" + proj.ID.String()

	// 配置校验：approval_count 超范围被拒绝；合法配置回读包含审批字段。
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": s.dev.ID.String()},
			{"name": "prod", "target_id": s.prod.ID.String(), "approval_required": true, "approval_count": 6},
		},
	}, s.token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid approval_count = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, base+"/environments", nil, s.token)
	var envList struct {
		Items []model.ProjectEnvironment `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envList); err != nil {
		t.Fatal(err)
	}
	if len(envList.Items) != 2 || !envList.Items[1].ApprovalRequired || envList.Items[1].ApprovalCount != 2 {
		t.Fatalf("env approval config = %+v", envList.Items)
	}

	// dev 无审批，直接部署成功。
	generated := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	devDep := deployPlan(t, h, s.token, confirmed.Plan.PlanHash)
	if devDep.Status != model.DeploySucceeded || devDep.Environment != "dev" {
		t.Fatalf("dev deployment = %+v", devDep)
	}

	// 预览提示需要审批，但不创建审批请求。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": false}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("preview promote = %d body=%s", rec.Code, rec.Body.String())
	}
	var preview struct {
		ApprovalRequired  bool `json:"approval_required"`
		RequiredApprovals int  `json:"required_approvals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.ApprovalRequired || preview.RequiredApprovals != 2 {
		t.Fatalf("preview approval fields = %+v", preview)
	}
	rec = doRequest(t, h, http.MethodGet, base+"/approvals", nil, s.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("approvals before request = %d body=%s", rec.Code, rec.Body.String())
	}

	// apply=true 只创建待审批请求，不创建部署。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("promote pending = %d body=%s", rec.Code, rec.Body.String())
	}
	var pending struct {
		Status   string                  `json:"status"`
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Status != "pending_approval" || pending.Approval.Status != model.ApprovalPending ||
		pending.Approval.RequiredApprovals != 2 || pending.Approval.SourceDeploymentID == nil ||
		*pending.Approval.SourceDeploymentID != devDep.ID || pending.Approval.TargetEnvironment != "prod" {
		t.Fatalf("pending approval = %+v", pending)
	}
	if count := deploymentCount(s.st, proj.ID); count != 1 {
		t.Fatalf("deployment count before approval = %d, want 1", count)
	}

	// 发起人不能审批自己的请求；无 deployment.approve 的 member 不能审批。
	approveURL := base + "/approvals/" + pending.Approval.ID.String() + "/approve"
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{"comment": "self"}, s.token)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "APPROVAL_SELF_VOTE_FORBIDDEN") {
		t.Fatalf("self approve = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{}, s.memberToken)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "FORBIDDEN_PERMISSION") {
		t.Fatalf("member approve = %d body=%s", rec.Code, rec.Body.String())
	}

	// 第一位审批人同意：仍为 PENDING，不部署。
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{"comment": "LGTM"}, s.approver1Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("approver1 = %d body=%s", rec.Code, rec.Body.String())
	}
	var afterOne struct {
		Status   string                  `json:"status"`
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &afterOne); err != nil {
		t.Fatal(err)
	}
	if afterOne.Status != model.ApprovalPending || len(afterOne.Approval.Votes) != 1 ||
		afterOne.Approval.Votes[0].ApproverEmail != "approver1@example.com" {
		t.Fatalf("after first approval = %+v", afterOne)
	}
	if count := deploymentCount(s.st, proj.ID); count != 1 {
		t.Fatalf("deployment count after first approval = %d, want 1", count)
	}
	// 同一审批人重复审批被拒绝。
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{}, s.approver1Token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APPROVAL_ALREADY_VOTED") {
		t.Fatalf("duplicate vote = %d body=%s", rec.Code, rec.Body.String())
	}

	// 第二位审批人同意：达到 2 人，立即执行部署（复用来源 digest，不重新构建）。
	buildCount := len(s.st.builds)
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{"comment": "ship it"}, s.approver2Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("approver2 = %d body=%s", rec.Code, rec.Body.String())
	}
	var approved struct {
		Status     string                  `json:"status"`
		Approval   model.PromotionApproval `json:"approval"`
		Deployment model.Deployment        `json:"deployment"`
		Plan       model.DeployPlan        `json:"plan"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Status != "approved" || approved.Approval.Status != model.ApprovalApproved ||
		approved.Approval.DeploymentID == nil || *approved.Approval.DeploymentID != approved.Deployment.ID {
		t.Fatalf("approved response = %+v", approved)
	}
	prodDep := approved.Deployment
	if prodDep.Status != model.DeploySucceeded || prodDep.Environment != "prod" || prodDep.TargetID != s.prod.ID ||
		prodDep.Namespace != "app-prod" || prodDep.ImageDigest != devDep.ImageDigest ||
		prodDep.PromotedFrom == nil || *prodDep.PromotedFrom != devDep.ID {
		t.Fatalf("approved deployment = %+v", prodDep)
	}
	if len(s.st.builds) != buildCount {
		t.Fatal("approval execution must not create a new build")
	}
	if approved.Plan.Environment != "prod" || approved.Plan.TargetID != s.prod.ID {
		t.Fatalf("approved plan = %+v", approved.Plan)
	}
	// 已处理请求不能再次同意/拒绝。
	rec = doRequest(t, h, http.MethodPost, approveURL, map[string]any{}, s.approver1Token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APPROVAL_NOT_PENDING") {
		t.Fatalf("approve closed = %d body=%s", rec.Code, rec.Body.String())
	}

	// 再次发起晋级，测试拒绝；拒绝立即结束。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	var rejectPending struct {
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rejectPending); err != nil || rec.Code != http.StatusAccepted {
		t.Fatalf("second pending = %d %s", rec.Code, rec.Body.String())
	}
	rejectURL := base + "/approvals/" + rejectPending.Approval.ID.String() + "/reject"
	rec = doRequest(t, h, http.MethodPost, rejectURL, map[string]any{"comment": "not ready"}, s.approver1Token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"REJECTED"`) {
		t.Fatalf("reject = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+rejectPending.Approval.ID.String()+"/approve", map[string]any{}, s.approver2Token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APPROVAL_NOT_PENDING") {
		t.Fatalf("approve rejected = %d body=%s", rec.Code, rec.Body.String())
	}

	// 第三次发起后取消。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	var cancelPending struct {
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cancelPending); err != nil || rec.Code != http.StatusAccepted {
		t.Fatalf("third pending = %d %s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+cancelPending.Approval.ID.String()+"/cancel", map[string]any{"comment": "withdraw"}, s.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"CANCELED"`) {
		t.Fatalf("cancel = %d body=%s", rec.Code, rec.Body.String())
	}

	// 直接部署受保护环境同样受审批闸门约束（不产生部署）。
	prodGen := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "prod", "ingress_host": projectAppName(proj) + ".prod.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+prodGen.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm prod direct = %d body=%s", rec.Code, rec.Body.String())
	}
	var prodConfirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prodConfirmed); err != nil {
		t.Fatal(err)
	}
	before := deploymentCount(s.st, proj.ID)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/plans/"+prodConfirmed.Plan.PlanHash+"/deploy", map[string]any{}, s.token)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "pending_approval") {
		t.Fatalf("direct deploy protected env = %d body=%s", rec.Code, rec.Body.String())
	}
	if after := deploymentCount(s.st, proj.ID); after != before {
		t.Fatalf("direct protected deploy created deployment: before=%d after=%d", before, after)
	}

	// 列表接口可按状态过滤，包含审批记录与投票。
	rec = doRequest(t, h, http.MethodGet, base+"/approvals?status=APPROVED", nil, s.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), approved.Approval.ID.String()) {
		t.Fatalf("list approved = %d body=%s", rec.Code, rec.Body.String())
	}
	// 审计覆盖请求/同意/拒绝/取消/执行。
	wantAudit := []string{
		"deployment.approval.request", "deployment.approval.approve", "deployment.approval.reject",
		"deployment.approval.cancel", "deployment.approval.execute",
	}
	for _, action := range wantAudit {
		found := false
		for _, event := range s.st.auditEvents {
			if event.Action == action && event.Result == "SUCCESS" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing audit %s: %+v", action, s.st.auditEvents)
		}
	}
}

func TestApprovalNotificationsAndExpiry(t *testing.T) {
	s := newApprovalSetup(t, true, 1)
	sender := &fakeNotifySender{}
	s.srv.notifySender = sender
	h := s.h
	proj := s.project
	base := "/api/v1/spaces/" + s.spaceID.String() + "/projects/" + proj.ID.String()

	// TTL 配置校验：小于 5 分钟拒绝；默认 1440 分钟。
	badTTL := map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": s.dev.ID.String()},
			{"name": "prod", "target_id": s.prod.ID.String(), "approval_required": true, "approval_ttl_minutes": 4},
		},
	}
	if rec := doRequest(t, h, http.MethodPut, base+"/environments", badTTL, s.token); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid approval ttl = %d body=%s", rec.Code, rec.Body.String())
	}
	rec := doRequest(t, h, http.MethodGet, base+"/environments", nil, s.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"approval_ttl_minutes":1440`) {
		t.Fatalf("default approval ttl = %d body=%s", rec.Code, rec.Body.String())
	}

	// 创建订阅审批事件的通知渠道。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+s.spaceID.String()+"/notifications", map[string]any{
		"kind":   model.NotifyKindFeishu,
		"name":   "审批群",
		"target": "https://open.feishu.cn/open-apis/bot/v2/hook/approval",
		"events": []string{
			model.NotifyEventApprovalRequest, model.NotifyEventApprovalApprove,
			model.NotifyEventApprovalReject, model.NotifyEventApprovalExpired,
		},
	}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create notification = %d body=%s", rec.Code, rec.Body.String())
	}

	// dev 部署成功。
	generated := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &confirmed)
	if dep := deployPlan(t, h, s.token, confirmed.Plan.PlanHash); dep.Status != model.DeploySucceeded {
		t.Fatalf("dev deployment = %+v", dep)
	}

	// 发起晋级 -> 提交审批 -> 通知 approval.requested。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("promote pending = %d body=%s", rec.Code, rec.Body.String())
	}
	var pending struct {
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Approval.ExpiresAt.IsZero() || !pending.Approval.ExpiresAt.After(time.Unix(1000, 0)) {
		t.Fatalf("approval expires_at = %v", pending.Approval.ExpiresAt)
	}
	msgs := sender.waitFor(t, 1)
	if len(msgs) < 1 || !strings.Contains(msgs[0].Title, "待处理") {
		t.Fatalf("approval.requested msg = %+v", msgs)
	}
	if body := msgs[0].Text(); !strings.Contains(body, "prod") || !strings.Contains(body, "需要审批：1 人") {
		t.Fatalf("approval.requested body = %s", body)
	}

	// 有效期过后 scheduler 扫描 -> EXPIRED + 通知 approval.expired + 审计 + 不能再审批。
	later := time.Unix(1000, 0).Add(defaultApprovalTTLMinutes*time.Minute + time.Minute)
	s.srv.now = func() time.Time { return later }
	// 审批有效期超过测试会话 TTL（1h），重新签发当前时刻的会话令牌。
	s.token = s.srv.sessions.Issue(s.st.user.ID.String(), later.Unix())
	s.approver1Token = s.srv.sessions.Issue(s.approver1.ID.String(), later.Unix())
	s.approver2Token = s.srv.sessions.Issue(s.approver2.ID.String(), later.Unix())
	expired := s.srv.expireApprovals(context.Background())
	if len(expired) != 1 || expired[0].ID != pending.Approval.ID || expired[0].Status != model.ApprovalExpired {
		t.Fatalf("expired approvals = %+v", expired)
	}
	msgs = sender.waitFor(t, 2)
	if len(msgs) < 2 || !strings.Contains(msgs[1].Title, "已过期") {
		t.Fatalf("approval.expired msg = %+v", msgs)
	}
	foundExpireAudit := false
	for _, event := range s.st.auditEvents {
		if event.Action == "deployment.approval.expire" && event.ResourceID == pending.Approval.ID.String() && event.Result == "SUCCESS" {
			foundExpireAudit = true
		}
	}
	if !foundExpireAudit {
		t.Fatalf("missing approval expire audit: %+v", s.st.auditEvents)
	}
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+pending.Approval.ID.String()+"/approve", map[string]any{}, s.approver1Token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APPROVAL_NOT_PENDING") {
		t.Fatalf("approve expired = %d body=%s", rec.Code, rec.Body.String())
	}

	// 再次发起并拒绝 -> 通知 approval.rejected。
	before := len(sender.calls())
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("second pending = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	sender.waitFor(t, before+1)
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+pending.Approval.ID.String()+"/reject", map[string]any{"comment": "no"}, s.approver1Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject = %d body=%s", rec.Code, rec.Body.String())
	}
	msgs = sender.waitFor(t, before+2)
	if len(msgs) < before+2 || !strings.Contains(msgs[before+1].Title, "被拒绝") {
		t.Fatalf("approval.rejected msg = %+v", msgs)
	}

	// 再次发起并通过 -> 通知 approval.approved。
	before = len(sender.calls())
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("third pending = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	sender.waitFor(t, before+1)
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+pending.Approval.ID.String()+"/approve", map[string]any{}, s.approver1Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d body=%s", rec.Code, rec.Body.String())
	}
	msgs = sender.waitFor(t, before+2)
	if len(msgs) < before+2 || !strings.Contains(msgs[before+1].Title, "已通过") {
		t.Fatalf("approval.approved msg = %+v", msgs)
	}
}

func TestEnvironmentApprovalDisabledByDefault(t *testing.T) {
	s := newApprovalSetup(t, false, 1)
	h := s.h
	proj := s.project
	base := "/api/v1/spaces/" + s.spaceID.String() + "/projects/" + proj.ID.String()

	// 默认不开启审批：晋级直接部署成功（旧行为）。
	generated := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d", rec.Code)
	}
	var confirmed confirmResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &confirmed)
	devDep := deployPlan(t, h, s.token, confirmed.Plan.PlanHash)
	if devDep.Status != model.DeploySucceeded {
		t.Fatalf("dev deployment = %+v", devDep)
	}
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote without approval = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, base+"/approvals", nil, s.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("approvals should stay empty when disabled: %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAutoPromotionSubmitsApprovalWhenProtected(t *testing.T) {
	s := newApprovalSetup(t, true, 1)
	h := s.h
	proj := s.project
	base := "/api/v1/spaces/" + s.spaceID.String() + "/projects/" + proj.ID.String()

	// 开启 dev 自动晋级；prod 需要 1 人审批。dev 成功部署后应自动提交审批而不是直接部署 prod。
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": s.dev.ID.String(), "auto_promote": true},
			{"name": "prod", "target_id": s.prod.ID.String(), "approval_required": true, "approval_count": 1},
		},
	}, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable auto promote + approval = %d body=%s", rec.Code, rec.Body.String())
	}
	generated := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &confirmed)
	devDep := deployPlan(t, h, s.token, confirmed.Plan.PlanHash)
	if devDep.Status != model.DeploySucceeded {
		t.Fatalf("dev deployment = %+v", devDep)
	}
	// 同步模式下自动晋级应提交审批；prod 尚未部署。
	if count := deploymentCount(s.st, proj.ID); count != 1 {
		t.Fatalf("deployment count = %d, want 1 (prod blocked by approval)", count)
	}
	items, err := s.st.ListPromotionApprovals(context.Background(), s.spaceID, proj.ID, model.ApprovalPending, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("pending auto approval = %+v err=%v", items, err)
	}
	approval := items[0]
	if approval.RequestedBy != nil || approval.RequiredApprovals != 1 || approval.TargetEnvironment != "prod" ||
		approval.SourceDeploymentID == nil || *approval.SourceDeploymentID != devDep.ID {
		t.Fatalf("auto approval = %+v", approval)
	}
	// 系统请求没有发起人限制，admin 审批 1 人即可执行。
	rec = doRequest(t, h, http.MethodPost, base+"/approvals/"+approval.ID.String()+"/approve", map[string]any{"comment": "go"}, s.approver1Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve auto request = %d body=%s", rec.Code, rec.Body.String())
	}
	var approved struct {
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Deployment.Environment != "prod" || approved.Deployment.Status != model.DeploySucceeded ||
		approved.Deployment.PromotedFrom == nil || *approved.Deployment.PromotedFrom != devDep.ID {
		t.Fatalf("approved auto deployment = %+v", approved.Deployment)
	}
}

func deploymentCount(st *m2Store, projectID uuid.UUID) int {
	count := 0
	for _, d := range st.deployments {
		if d.ProjectID == projectID {
			count++
		}
	}
	return count
}

func TestApprovalReminders(t *testing.T) {
	s := newApprovalSetup(t, true, 1)
	sender := &fakeNotifySender{}
	s.srv.notifySender = sender
	h := s.h
	proj := s.project
	base := "/api/v1/spaces/" + s.spaceID.String() + "/projects/" + proj.ID.String()

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+s.spaceID.String()+"/notifications", map[string]any{
		"kind":   model.NotifyKindFeishu,
		"name":   "审批催办群",
		"target": "https://open.feishu.cn/open-apis/bot/v2/hook/remind",
		"events": []string{model.NotifyEventApprovalRequest, model.NotifyEventApprovalReminded},
	}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create notification = %d body=%s", rec.Code, rec.Body.String())
	}

	generated := generateSpec(t, h, s.token, s.spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, s.token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &confirmed)
	if dep := deployPlan(t, h, s.token, confirmed.Plan.PlanHash); dep.Status != model.DeploySucceeded {
		t.Fatalf("dev deployment = %+v", dep)
	}

	// 提交等待审批。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, s.token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("promote pending = %d body=%s", rec.Code, rec.Body.String())
	}
	var pending struct {
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	sender.waitFor(t, 1)
	remindURL := base + "/approvals/" + pending.Approval.ID.String() + "/remind"

	// 有 deployment.create 权限的成员可人工催办；记录次数与审计并推送审批催办通知。
	rec = doRequest(t, h, http.MethodPost, remindURL, map[string]any{}, s.memberToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("member remind = %d body=%s", rec.Code, rec.Body.String())
	}
	var reminded struct {
		Status   string                  `json:"status"`
		Approval model.PromotionApproval `json:"approval"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reminded); err != nil {
		t.Fatal(err)
	}
	if reminded.Status != "reminded" || reminded.Approval.ReminderCount != 1 || reminded.Approval.LastRemindedAt == nil {
		t.Fatalf("reminded approval = %+v", reminded)
	}
	msgs := sender.waitFor(t, 2)
	if len(msgs) < 2 || !strings.Contains(msgs[1].Title, "催办") {
		t.Fatalf("approval.reminded msg = %+v", msgs)
	}
	if body := msgs[1].Text(); !strings.Contains(body, "prod") || !strings.Contains(body, "第 1 次催办") {
		t.Fatalf("approval.reminded body = %s", body)
	}

	// 5 分钟冷却期内再次催办返回 429。
	rec = doRequest(t, h, http.MethodPost, remindURL, map[string]any{}, s.token)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "APPROVAL_REMIND_COOLDOWN") {
		t.Fatalf("remind cooldown = %d body=%s", rec.Code, rec.Body.String())
	}

	// 冷却结束后可再次催办，次数累加。
	firstTime := s.srv.now()
	afterCooldown := firstTime.Add(approvalRemindCooldown + time.Second)
	s.srv.now = func() time.Time { return afterCooldown }
	rec = doRequest(t, h, http.MethodPost, remindURL, map[string]any{}, s.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("second remind = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reminded); err != nil {
		t.Fatal(err)
	}
	if reminded.Approval.ReminderCount != 2 {
		t.Fatalf("second reminder count = %+v", reminded.Approval)
	}
	sender.waitFor(t, 3)

	foundManualAudit := 0
	for _, event := range s.st.auditEvents {
		if event.Action == "deployment.approval.remind" && event.ResourceID == pending.Approval.ID.String() && event.Result == "SUCCESS" {
			foundManualAudit++
		}
	}
	if foundManualAudit < 2 {
		t.Fatalf("manual remind audits = %d, want >=2", foundManualAudit)
	}

	// 临近过期自动提醒：默认 TTL 24h，在剩余 20 分钟时领取一次且只领取一次。
	nearExpiry := pending.Approval.ExpiresAt.Add(-20 * time.Minute)
	s.srv.now = func() time.Time { return nearExpiry }
	s.token = s.srv.sessions.Issue(s.st.user.ID.String(), nearExpiry.Unix())
	s.approver1Token = s.srv.sessions.Issue(s.approver1.ID.String(), nearExpiry.Unix())
	due := s.srv.remindApproachingApprovals(context.Background())
	if len(due) != 1 || due[0].ID != pending.Approval.ID || due[0].ExpiryRemindedAt == nil {
		t.Fatalf("auto reminders = %+v", due)
	}
	if again := s.srv.remindApproachingApprovals(context.Background()); len(again) != 0 {
		t.Fatalf("auto reminders repeated = %+v", again)
	}
	msgs = sender.waitFor(t, 4)
	if len(msgs) < 4 || !strings.Contains(msgs[3].Title, "即将过期") {
		t.Fatalf("expiry reminder msg = %+v", msgs)
	}
	foundAutoAudit := false
	for _, event := range s.st.auditEvents {
		if event.Action == "deployment.approval.remind_auto" && event.ResourceID == pending.Approval.ID.String() && event.Result == "SUCCESS" {
			foundAutoAudit = true
		}
	}
	if !foundAutoAudit {
		t.Fatalf("missing auto reminder audit: %+v", s.st.auditEvents)
	}

	// 已过期请求不能再催办。
	afterExpiry := pending.Approval.ExpiresAt.Add(time.Second)
	s.srv.now = func() time.Time { return afterExpiry }
	s.token = s.srv.sessions.Issue(s.st.user.ID.String(), afterExpiry.Unix())
	rec = doRequest(t, h, http.MethodPost, remindURL, map[string]any{}, s.token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APPROVAL_NOT_PENDING") {
		t.Fatalf("remind expired = %d body=%s", rec.Code, rec.Body.String())
	}
}
