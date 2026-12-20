// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	selfTestRepo   = "ccr.ccs.tencentyun.com/skhaon/fast-cicd"
	selfTestFrom   = selfTestRepo + ":v0.1.2"
	selfTestDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	selfTestTo     = selfTestRepo + "@" + selfTestDigest
)

// selfStore 在 m2Store 之上实现 P1-lite 的持久化，模拟唯一活动升级索引。
type selfStore struct {
	*m2Store
	mu       sync.Mutex
	upgrades map[uuid.UUID]model.SystemUpgrade
	active   map[string]uuid.UUID
}

func newSelfStore() *selfStore {
	return &selfStore{
		m2Store:  newM2Store(),
		upgrades: map[uuid.UUID]model.SystemUpgrade{},
		active:   map[string]uuid.UUID{},
	}
}

func selfActiveKey(namespace, deployment string) string { return namespace + "/" + deployment }

func (s *selfStore) SetUserPlatformAdmin(_ context.Context, userID uuid.UUID, admin bool) (model.User, error) {
	if userID != s.user.ID {
		return model.User{}, store.ErrNotFound
	}
	s.user.IsPlatformAdmin = admin
	return s.user, nil
}

func (s *selfStore) CreateSystemUpgrade(_ context.Context, u model.SystemUpgrade) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.upgrades {
		if existing.PlanHash == u.PlanHash {
			return model.SystemUpgrade{}, store.ErrConflict
		}
	}
	s.upgrades[u.ID] = u
	return u, nil
}

func (s *selfStore) GetSystemUpgrade(_ context.Context, id uuid.UUID) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.upgrades[id]
	if !ok {
		return model.SystemUpgrade{}, store.ErrNotFound
	}
	return u, nil
}

func (s *selfStore) GetSystemUpgradeByHash(_ context.Context, hash string) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.upgrades {
		if u.PlanHash == hash {
			return u, nil
		}
	}
	return model.SystemUpgrade{}, store.ErrNotFound
}

func (s *selfStore) GetActiveSystemUpgrade(_ context.Context, namespace, deployment string) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.active[selfActiveKey(namespace, deployment)]
	if !ok {
		return model.SystemUpgrade{}, store.ErrNotFound
	}
	return s.upgrades[id], nil
}

func (s *selfStore) ListSystemUpgrades(_ context.Context, limit int) ([]model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.SystemUpgrade, 0, len(s.upgrades))
	for _, u := range s.upgrades {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *selfStore) ListOpenSystemUpgrades(_ context.Context) ([]model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []model.SystemUpgrade{}
	for _, u := range s.upgrades {
		if u.Status == model.UpgradeApproved || u.Status == model.UpgradeRunning {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *selfStore) SupersedePendingSystemUpgrades(_ context.Context, namespace, deployment string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for id, u := range s.upgrades {
		if u.Namespace == namespace && u.DeploymentName == deployment && u.Status == model.UpgradePendingConfirm {
			u.Status = model.UpgradeSuperseded
			s.upgrades[id] = u
			count++
		}
	}
	return count, nil
}

func (s *selfStore) ConfirmSystemUpgrade(_ context.Context, id uuid.UUID, planHash, jobName, backupRef string, acknowledged bool, approvedBy uuid.UUID) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.upgrades[id]
	if !ok || u.Status != model.UpgradePendingConfirm || u.PlanHash != planHash {
		return model.SystemUpgrade{}, store.ErrNotFound
	}
	key := selfActiveKey(u.Namespace, u.DeploymentName)
	if activeID, exists := s.active[key]; exists && activeID != id {
		return model.SystemUpgrade{}, store.ErrConflict
	}
	now := time.Unix(1000, 0)
	u.Status = model.UpgradeApproved
	u.JobName = jobName
	u.BackupRef = backupRef
	u.MigrationAck = acknowledged
	u.ApprovedBy = &approvedBy
	u.UsedAt = &now
	s.upgrades[id] = u
	s.active[key] = id
	return u, nil
}

func (s *selfStore) TransitionSystemUpgrade(_ context.Context, id uuid.UUID, from, to, phase, errorCode, errorDetail string, started, finished bool) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.upgrades[id]
	if !ok || u.Status != from {
		return model.SystemUpgrade{}, store.ErrNotFound
	}
	now := time.Unix(1000, 0)
	u.Status = to
	u.Phase = phase
	u.ErrorCode = errorCode
	u.ErrorDetail = errorDetail
	if started {
		u.StartedAt = &now
	}
	if finished {
		u.FinishedAt = &now
	}
	s.upgrades[id] = u
	if to != model.UpgradeApproved && to != model.UpgradeRunning {
		delete(s.active, selfActiveKey(u.Namespace, u.DeploymentName))
	}
	return u, nil
}

func (s *selfStore) AbortSystemUpgrade(_ context.Context, id uuid.UUID) (model.SystemUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.upgrades[id]
	if !ok || (u.Status != model.UpgradePendingConfirm && u.Status != model.UpgradeApproved) {
		return model.SystemUpgrade{}, store.ErrNotFound
	}
	now := time.Unix(1000, 0)
	u.Status = model.UpgradeAborted
	u.FinishedAt = &now
	s.upgrades[id] = u
	delete(s.active, selfActiveKey(u.Namespace, u.DeploymentName))
	return u, nil
}

func newSelfDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "fast-cicd", Namespace: "fast-cicd"},
		Spec: appsv1.DeploymentSpec{
			Replicas: selfInt32Ptr(1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "fast-cicd"}},
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "migrate", Image: selfTestFrom}},
					Containers:     []corev1.Container{{Name: "control-plane", Image: selfTestFrom}},
				},
			},
		},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1, ReadyReplicas: 1},
	}
}

func selfInt32Ptr(v int32) *int32 { return &v }

func newSelfServer(t *testing.T, admin bool) (*Server, *selfStore, string, *fake.Clientset) {
	t.Helper()
	return newSelfServerWithRepo(t, admin, selfTestRepo)
}

func newSelfServerWithRepo(t *testing.T, admin bool, repository string) (*Server, *selfStore, string, *fake.Clientset) {
	t.Helper()
	st := newSelfStore()
	st.user.IsPlatformAdmin = admin
	srv, err := New(config.Config{
		MasterKey:          bytes.Repeat([]byte{0x22}, 32),
		SessionSecret:      []byte("0123456789abcdef0123456789abcdef"),
		SessionTTL:         time.Hour,
		CookieSecure:       false,
		PlanTTL:            30 * time.Minute,
		SelfLiteEnabled:    true,
		SelfLiteNamespace:  "fast-cicd",
		SelfLiteDeployment: "fast-cicd",
		SelfLiteTimeout:    20 * time.Minute,
		SelfLiteRepository: repository,
	}, st, slog.New(slog.NewTextHandler(io.Discard, nil)), BuildInfo{Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.now = func() time.Time { return time.Unix(1000, 0) }
	cs := fake.NewSimpleClientset(newSelfDeployment())
	srv.selfKube = cs
	token := srv.sessions.Issue(st.user.ID.String(), 1000)
	return srv, st, token, cs
}

func planBody(image string) map[string]any {
	return map[string]any{"image": image, "reason": "test"}
}

func createPlan(t *testing.T, h http.Handler, token string) model.SystemUpgrade {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/plan", planBody(selfTestTo), token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Upgrade model.SystemUpgrade `json:"upgrade"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Upgrade
}

func TestSelfRequiresPlatformAdmin(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, false)
	h := srv.Handler()
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/self", nil, token); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d", rec.Code)
	}
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/self", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", rec.Code)
	}
}

func TestSelfStatusReturnsImages(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/self", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !bytes.Contains([]byte(body), []byte(`"enabled":true`)) ||
		!bytes.Contains([]byte(body), []byte(selfTestFrom)) {
		t.Fatalf("body = %s", body)
	}
}

func TestSelfPlanDerivesRepositoryWhenUnset(t *testing.T) {
	srv, _, token, _ := newSelfServerWithRepo(t, true, "")
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodGet, "/api/v1/self", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	var status struct {
		Repository string `json:"repository"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Repository != selfTestRepo {
		t.Fatalf("repository = %q, want %q", status.Repository, selfTestRepo)
	}

	// 同仓库 digest 应接受。
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/plan", planBody(selfTestTo), token); rec.Code != http.StatusCreated {
		t.Fatalf("same repo plan = %d %s", rec.Code, rec.Body.String())
	}
	// 其他仓库即使 digest 合法也必须拒绝。
	other := "registry.example.com/other/fast-cicd@" + selfTestDigest
	rec = doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/plan", planBody(other), token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "CROSS_REPOSITORY") {
		t.Fatalf("cross repo = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSelfPlanValidation(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	h := srv.Handler()
	cases := []struct {
		image string
		want  int
		code  string
	}{
		{selfTestRepo + ":v0.1.3", http.StatusBadRequest, "INVALID_IMAGE"},
		{"docker.io/evil/fast-cicd@" + selfTestDigest, http.StatusBadRequest, "CROSS_REPOSITORY"},
		{selfTestRepo + "@sha256:abcd", http.StatusBadRequest, "INVALID_IMAGE"},
	}
	for _, tc := range cases {
		rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/plan", planBody(tc.image), token)
		if rec.Code != tc.want || !bytes.Contains(rec.Body.Bytes(), []byte(tc.code)) {
			t.Fatalf("image %s => %d %s", tc.image, rec.Code, rec.Body.String())
		}
	}
}

func TestSelfPlanRejectsActiveUpgrade(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	h := srv.Handler()
	first := createPlan(t, h, token)
	// 重新规划会 Supersede 旧计划；旧计划不能确认。
	second := createPlan(t, h, token)
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/"+first.ID.String()+"/confirm", map[string]any{
		"plan_hash": first.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true,
	}, token); rec.Code != http.StatusConflict {
		t.Fatalf("superseded confirm status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/"+second.ID.String()+"/confirm", map[string]any{
		"plan_hash": second.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true,
	}, token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("confirm status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/plan", planBody(selfTestTo), token); rec.Code != http.StatusConflict {
		t.Fatalf("plan during running status = %d", rec.Code)
	}
}

func TestSelfConfirmValidations(t *testing.T) {
	srv, _, token, cs := newSelfServer(t, true)
	h := srv.Handler()
	upgrade := createPlan(t, h, token)
	path := "/api/v1/self/upgrades/" + upgrade.ID.String() + "/confirm"

	cases := []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"plan_hash": "bad", "confirm_text": "UPGRADE", "migration_ack": true}, "PLAN_HASH_MISMATCH"},
		{map[string]any{"plan_hash": upgrade.PlanHash, "confirm_text": "upgrade", "migration_ack": true}, "CONFIRM_TEXT_INVALID"},
		{map[string]any{"plan_hash": upgrade.PlanHash, "confirm_text": "UPGRADE", "migration_ack": false}, "MIGRATION_ACK_REQUIRED"},
	}
	for _, tc := range cases {
		rec := doRequest(t, h, http.MethodPost, path, tc.body, token)
		if !bytes.Contains(rec.Body.Bytes(), []byte(tc.code)) {
			t.Fatalf("expected %s, got %d %s", tc.code, rec.Code, rec.Body.String())
		}
	}

	rec := doRequest(t, h, http.MethodPost, path, map[string]any{
		"plan_hash": upgrade.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true, "backup_ref": "pgdump-1",
	}, token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("confirm status = %d body=%s", rec.Code, rec.Body.String())
	}
	jobs, err := cs.BatchV1().Jobs("fast-cicd").List(context.Background(), metav1.ListOptions{})
	if err != nil || len(jobs.Items) != 1 {
		t.Fatalf("jobs = %d err=%v", len(jobs.Items), err)
	}
	if jobs.Items[0].Spec.Template.Spec.ServiceAccountName != "fast-cicd-self-upgrader" {
		t.Fatalf("job SA = %s", jobs.Items[0].Spec.Template.Spec.ServiceAccountName)
	}
	// 重复确认应失败。
	again := doRequest(t, h, http.MethodPost, path, map[string]any{
		"plan_hash": upgrade.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true,
	}, token)
	if again.Code != http.StatusConflict {
		t.Fatalf("second confirm status = %d", again.Code)
	}
}

func TestSelfConcurrentConfirmOnlyOneWins(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	h := srv.Handler()
	first := createPlan(t, h, token)
	// 第二个计划会被 Supersede（第一个仍是 PENDING）；这里直接并发确认同一计划。
	path := "/api/v1/self/upgrades/" + first.ID.String() + "/confirm"
	body := map[string]any{"plan_hash": first.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true}
	results := make(chan int, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := doRequest(t, h, http.MethodPost, path, body, token)
			results <- rec.Code
		}()
	}
	wg.Wait()
	close(results)
	accepted, conflict := 0, 0
	for code := range results {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if accepted != 1 || conflict != 1 {
		t.Fatalf("accepted=%d conflict=%d", accepted, conflict)
	}
}

func TestSelfAbortAndList(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	h := srv.Handler()
	upgrade := createPlan(t, h, token)
	rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/"+upgrade.ID.String()+"/abort", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("abort status = %d body=%s", rec.Code, rec.Body.String())
	}
	list := doRequest(t, h, http.MethodGet, "/api/v1/self/upgrades", nil, token)
	if list.Code != http.StatusOK || !bytes.Contains(list.Body.Bytes(), []byte("ABORTED")) {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
}

func TestSelfReconcilerWritesTerminalState(t *testing.T) {
	srv, st, token, cs := newSelfServer(t, true)
	h := srv.Handler()
	upgrade := createPlan(t, h, token)
	rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/"+upgrade.ID.String()+"/confirm", map[string]any{
		"plan_hash": upgrade.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true,
	}, token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("confirm = %d %s", rec.Code, rec.Body.String())
	}
	job, err := cs.BatchV1().Jobs("fast-cicd").Get(context.Background(), "fast-cicd-image-upgrade-"+upgrade.PlanHash[:12], metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Status.Succeeded = 1
	if _, err := cs.BatchV1().Jobs("fast-cicd").UpdateStatus(context.Background(), job, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update job: %v", err)
	}
	srv.reconcileSelfUpgrades(context.Background())
	got, err := st.GetSystemUpgrade(context.Background(), upgrade.ID)
	if err != nil || got.Status != model.UpgradeSucceeded {
		t.Fatalf("reconcile status = %+v err=%v", got, err)
	}
}

func TestSelfReconcilerMissingJob(t *testing.T) {
	srv, st, token, cs := newSelfServer(t, true)
	h := srv.Handler()
	upgrade := createPlan(t, h, token)
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/self/upgrades/"+upgrade.ID.String()+"/confirm", map[string]any{
		"plan_hash": upgrade.PlanHash, "confirm_text": "UPGRADE", "migration_ack": true,
	}, token); rec.Code != http.StatusAccepted {
		t.Fatalf("confirm = %d", rec.Code)
	}
	if err := cs.BatchV1().Jobs("fast-cicd").Delete(context.Background(), "fast-cicd-image-upgrade-"+upgrade.PlanHash[:12], metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	srv.reconcileSelfUpgrades(context.Background())
	got, _ := st.GetSystemUpgrade(context.Background(), upgrade.ID)
	if got.Status != model.UpgradeFailedRollbackReq || got.ErrorCode != "JOB_NOT_FOUND" {
		t.Fatalf("missing job state = %+v", got)
	}
}

func TestMeIncludesPlatformAdmin(t *testing.T) {
	srv, _, token, _ := newSelfServer(t, true)
	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/me", nil, token)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"is_platform_admin":true`)) {
		t.Fatalf("me = %d %s", rec.Code, rec.Body.String())
	}
}
