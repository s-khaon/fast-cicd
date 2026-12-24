// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/store"
)

func TestPasswordResetTokenStoreIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
		Email: "reset-" + uuid.NewString() + "@example.com", PasswordHash: "old-hash", DisplayName: "Reset Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	hash1, hash2, hash3 := "sha256:"+uuid.NewString(), "sha256:"+uuid.NewString(), "sha256:"+uuid.NewString()

	// 同一用户再次创建令牌会使旧令牌失效。
	if err := st.CreatePasswordResetToken(ctx, user.ID, hash1, now.Add(30*time.Minute)); err != nil {
		t.Fatalf("create token1: %v", err)
	}
	if err := st.CreatePasswordResetToken(ctx, user.ID, hash2, now.Add(30*time.Minute)); err != nil {
		t.Fatalf("create token2: %v", err)
	}
	if _, err := st.ConsumePasswordResetToken(ctx, hash1, "new-hash-1", now); !errors.Is(err, store.ErrPasswordResetInvalid) {
		t.Fatalf("old token consume err = %v", err)
	}
	updated, err := st.ConsumePasswordResetToken(ctx, hash2, "new-hash-2", now)
	if err != nil || updated.ID != user.ID || updated.PasswordHash != "new-hash-2" || updated.PasswordChangedAt == nil {
		t.Fatalf("consume token2 = %+v err=%v", updated, err)
	}
	// 已使用令牌不可重放。
	if _, err := st.ConsumePasswordResetToken(ctx, hash2, "new-hash-3", now); !errors.Is(err, store.ErrPasswordResetInvalid) {
		t.Fatalf("replay token err = %v", err)
	}
	// 过期令牌不可用。
	if err := st.CreatePasswordResetToken(ctx, user.ID, hash3, now.Add(-time.Minute)); err != nil {
		t.Fatalf("create expired token: %v", err)
	}
	if _, err := st.ConsumePasswordResetToken(ctx, hash3, "new-hash-3", now); !errors.Is(err, store.ErrPasswordResetInvalid) {
		t.Fatalf("expired token err = %v", err)
	}
	// 禁用用户不能消费有效令牌。
	hash4 := "sha256:" + uuid.NewString()
	if err := st.CreatePasswordResetToken(ctx, user.ID, hash4, now.Add(30*time.Minute)); err != nil {
		t.Fatalf("create token4: %v", err)
	}
	if _, err := st.UpdateUserStatus(ctx, user.ID, "DISABLED", now); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	if _, err := st.ConsumePasswordResetToken(ctx, hash4, "new-hash-4", now); !errors.Is(err, store.ErrPasswordResetInvalid) {
		t.Fatalf("disabled user token err = %v", err)
	}
}
