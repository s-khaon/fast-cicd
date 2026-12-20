// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const (
	testRepo   = "ccr.ccs.tencentyun.com/skhaon/fast-cicd"
	testFrom   = testRepo + ":v0.1.2"
	testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testTo     = testRepo + "@" + testDigest
)

func TestNewPlanValid(t *testing.T) {
	id := uuid.New()
	now := time.Date(2026, 12, 20, 10, 0, 0, 123456000, time.UTC)
	plan, err := NewPlan(id, "fast-cicd", "fast-cicd", testFrom, testTo, testRepo, "", now, 20*time.Minute)
	if err != nil {
		t.Fatalf("NewPlan: %v", err)
	}
	if plan.ToDigest != testDigest || plan.FromDigest != "" {
		t.Fatalf("digest = %q/%q", plan.FromDigest, plan.ToDigest)
	}
	if len(plan.PlanHash) != 64 {
		t.Fatalf("plan hash length = %d", len(plan.PlanHash))
	}
	raw, err := plan.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParsePlan(string(raw))
	if err != nil {
		t.Fatalf("ParsePlan: %v", err)
	}
	if err := parsed.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if parsed.ComputeHash() != plan.PlanHash {
		t.Fatal("hash mismatch after roundtrip")
	}
}

func TestNewPlanRejectsBareTag(t *testing.T) {
	_, err := NewPlan(uuid.New(), "ns", "dep", testFrom, testRepo+":v0.1.3", testRepo, "", time.Now(), 20*time.Minute)
	if err == nil || !strings.Contains(err.Error(), ErrInvalidImage) {
		t.Fatalf("err = %v, want INVALID_IMAGE", err)
	}
}

func TestNewPlanRejectsCrossRepository(t *testing.T) {
	other := "docker.io/evil/fast-cicd@" + testDigest
	_, err := NewPlan(uuid.New(), "ns", "dep", testFrom, other, testRepo, "", time.Now(), 20*time.Minute)
	if err == nil || !strings.Contains(err.Error(), ErrCrossRepository) {
		t.Fatalf("err = %v, want CROSS_REPOSITORY", err)
	}
}

func TestNewPlanRejectsMalformedDigest(t *testing.T) {
	for _, digest := range []string{"sha256:abc", "sha256:" + strings.Repeat("Z", 64), "md5:" + strings.Repeat("a", 64)} {
		if _, err := NewPlan(uuid.New(), "ns", "dep", testFrom, testRepo+"@"+digest, testRepo, "", time.Now(), 20*time.Minute); err == nil {
			t.Fatalf("digest %q should be rejected", digest)
		}
	}
}

func TestPlanHashChangesWithUpgradeID(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	a, err := NewPlan(uuid.New(), "ns", "dep", testFrom, testTo, testRepo, "", now, 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPlan(uuid.New(), "ns", "dep", testFrom, testTo, testRepo, "", now, 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if a.PlanHash == b.PlanHash {
		t.Fatal("不同 upgrade id 应产生不同 plan hash")
	}
}

func TestParsePlanRejectsUnknownField(t *testing.T) {
	plan, err := NewPlan(uuid.New(), "ns", "dep", testFrom, testTo, testRepo, "", time.Now(), 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := plan.Marshal()
	raw = []byte(strings.Replace(string(raw), `"plan_hash"`, `"unknown":1,"plan_hash"`, 1))
	if _, err := ParsePlan(string(raw)); err == nil {
		t.Fatal("应拒绝未知字段")
	}
}

func TestJobName(t *testing.T) {
	name := JobName(strings.Repeat("ab", 32))
	if name != JobNamePrefix+"abababababab" {
		t.Fatalf("job name = %s", name)
	}
}
