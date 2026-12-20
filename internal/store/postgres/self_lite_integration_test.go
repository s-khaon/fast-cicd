// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestSelfLiteStoreIntegration 需要 TEST_DATABASE_URL；覆盖 0005 迁移与并发唯一索引。
func TestSelfLiteStoreIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer st.Close()

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email:        "self-" + uuid.NewString() + "@example.com",
		PasswordHash: "x",
		DisplayName:  "Self Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.IsPlatformAdmin {
		t.Fatal("新用户默认不是平台管理员")
	}
	admin, err := st.SetUserPlatformAdmin(ctx, user.ID, true)
	if err != nil || !admin.IsPlatformAdmin {
		t.Fatalf("SetUserPlatformAdmin: %v %+v", err, admin)
	}

	namespace := "self-" + uuid.NewString()[:8]
	deployment := "fast-cicd"
	now := time.Now().UTC().Truncate(time.Microsecond)
	digest := "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	fromImage := "ccr.ccs.tencentyun.com/skhaon/fast-cicd:v0.1.2"
	toImage := "ccr.ccs.tencentyun.com/skhaon/fast-cicd@" + digest

	first := model.SystemUpgrade{
		ID:             uuid.New(),
		Scope:          model.UpgradeScopeImageOnly,
		Namespace:      namespace,
		DeploymentName: deployment,
		FromImage:      fromImage,
		ToImage:        toImage,
		ToDigest:       digest,
		PlanHash:       "hash-" + uuid.NewString(),
		Status:         model.UpgradePendingConfirm,
		RequestedBy:    &user.ID,
		ExpiresAt:      now.Add(30 * time.Minute),
		CreatedAt:      now,
	}
	created, err := st.CreateSystemUpgrade(ctx, first)
	if err != nil {
		t.Fatalf("CreateSystemUpgrade: %v", err)
	}
	if _, err := st.GetActiveSystemUpgrade(ctx, namespace, deployment); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PENDING 不应算活动升级: %v", err)
	}
	confirmed, err := st.ConfirmSystemUpgrade(ctx, created.ID, created.PlanHash, "job-1", "pgdump-1", true, user.ID)
	if err != nil || confirmed.Status != model.UpgradeApproved || confirmed.JobName != "job-1" || !confirmed.MigrationAck {
		t.Fatalf("Confirm: %v %+v", err, confirmed)
	}
	active, err := st.GetActiveSystemUpgrade(ctx, namespace, deployment)
	if err != nil || active.ID != created.ID {
		t.Fatalf("GetActive: %v %+v", err, active)
	}
	running, err := st.TransitionSystemUpgrade(ctx, created.ID, model.UpgradeApproved, model.UpgradeRunning, "JOB_RUNNING", "", "", true, false)
	if err != nil || running.Status != model.UpgradeRunning || running.StartedAt == nil {
		t.Fatalf("Transition running: %v %+v", err, running)
	}

	// 同一 Deployment 的第二个计划不能同时处于 APPROVED/RUNNING。
	second := first
	second.ID = uuid.New()
	second.PlanHash = "hash-" + uuid.NewString()
	if _, err := st.CreateSystemUpgrade(ctx, second); err != nil {
		t.Fatalf("Create second: %v", err)
	}
	if _, err := st.ConfirmSystemUpgrade(ctx, second.ID, second.PlanHash, "job-2", "", true, user.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("并发 confirm 应冲突，实际 %v", err)
	}

	done, err := st.TransitionSystemUpgrade(ctx, created.ID, model.UpgradeRunning, model.UpgradeSucceeded, "DONE", "", "", false, true)
	if err != nil || done.Status != model.UpgradeSucceeded || done.FinishedAt == nil {
		t.Fatalf("Transition done: %v %+v", err, done)
	}
	if _, err := st.GetActiveSystemUpgrade(ctx, namespace, deployment); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("完成后不应有活动升级: %v", err)
	}
	items, err := st.ListSystemUpgrades(ctx, 50)
	if err != nil || len(items) == 0 {
		t.Fatalf("ListSystemUpgrades: %v %d", err, len(items))
	}
}
