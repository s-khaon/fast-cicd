// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSharedRateLimitStoreIntegration(t *testing.T) {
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

	now := time.Now().UTC().Truncate(time.Second)
	key := "integration-rate-" + now.Format("150405.000000000")
	for want := 1; want <= 3; want++ {
		count, err := st.IncrementRateLimitBucket(ctx, key, time.Minute, now)
		if err != nil || count != want {
			t.Fatalf("IncrementRateLimitBucket #%d = %d, %v", want, count, err)
		}
	}
	if count, err := st.IncrementRateLimitBucket(ctx, key, time.Minute, now.Add(time.Minute)); err != nil || count != 1 {
		t.Fatalf("new window count = %d, %v", count, err)
	}

	loginKey := "login-integration-" + now.Format("150405.000000000")
	keys := []string{loginKey + "|email", loginKey + "|ip"}
	if wait, err := st.LoginLockRemaining(ctx, keys, now); err != nil || wait != 0 {
		t.Fatalf("initial lock remaining = %v, %v", wait, err)
	}
	locked1, lockFor1, err := st.RecordLoginFailures(ctx, keys, 2, time.Minute, 5*time.Minute, now)
	if err != nil || locked1 || lockFor1 != 0 {
		t.Fatalf("first failure = %v %v %v", locked1, lockFor1, err)
	}
	locked2, lockFor2, err := st.RecordLoginFailures(ctx, keys, 2, time.Minute, 5*time.Minute, now.Add(time.Second))
	if err != nil || !locked2 || lockFor2 != 5*time.Minute {
		t.Fatalf("second failure = %v %v %v", locked2, lockFor2, err)
	}
	if wait, err := st.LoginLockRemaining(ctx, keys, now.Add(time.Second)); err != nil || wait < 4*time.Minute+50*time.Second || wait > 5*time.Minute {
		t.Fatalf("lock remaining = %v, %v", wait, err)
	}
	if err := st.ResetLoginAttempts(ctx, keys); err != nil {
		t.Fatalf("ResetLoginAttempts: %v", err)
	}
	if wait, err := st.LoginLockRemaining(ctx, keys, now.Add(2*time.Second)); err != nil || wait != 0 {
		t.Fatalf("lock remaining after reset = %v, %v", wait, err)
	}

	// 清理 48h 前的状态：使用较旧时间写入后按 cutoff 清理。
	old := now.Add(-49 * time.Hour)
	oldKey := "old-" + key
	if _, err := st.IncrementRateLimitBucket(ctx, oldKey, time.Minute, old); err != nil {
		t.Fatalf("old rate bucket: %v", err)
	}
	oldLoginKey := "old-" + loginKey
	if _, _, err := st.RecordLoginFailures(ctx, []string{oldLoginKey}, 1, time.Minute, 0, old); err != nil {
		t.Fatalf("old login attempt: %v", err)
	}
	if err := st.PruneRateLimitState(ctx, now.Add(-48*time.Hour)); err != nil {
		t.Fatalf("PruneRateLimitState: %v", err)
	}
	var buckets, attempts int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM rate_limit_bucket WHERE key=$1`, oldKey).Scan(&buckets); err != nil {
		t.Fatal(err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM login_attempt WHERE key=$1`, oldLoginKey).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if buckets != 0 || attempts != 0 {
		t.Fatalf("prune old buckets=%d attempts=%d", buckets, attempts)
	}
}
