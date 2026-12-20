// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"errors"
	"testing"
)

func TestRetentionDefaults(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, nil)
	view, err := svc.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		KeyRetentionAuditDays:    "365",
		KeyRetentionBuildLogDays: "30",
	} {
		item := itemByKey(t, view, key)
		if item.Source != SourceDefault || item.Value != want {
			t.Fatalf("%s = %+v, want default %s", key, item, want)
		}
	}
}

func TestRetentionUpdateAndZeroMeansDisabled(t *testing.T) {
	ctx := context.Background()
	svc, store, _ := newService(t, map[string]string{
		"FAST_CICD_RETENTION_AUDIT_DAYS": "7",
	})
	auditDays, err := svc.Int(ctx, KeyRetentionAuditDays)
	if err != nil || auditDays != 7 {
		t.Fatalf("env audit days = %d, %v", auditDays, err)
	}

	if _, err := svc.Update(ctx, map[string]*string{
		KeyRetentionAuditDays:    strPtr("0"),
		KeyRetentionBuildLogDays: strPtr("90"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if auditDays, err = svc.Int(ctx, KeyRetentionAuditDays); err != nil || auditDays != 0 {
		t.Fatalf("db audit days = %d, %v", auditDays, err)
	}
	if buildDays, err := svc.Int(ctx, KeyRetentionBuildLogDays); err != nil || buildDays != 90 {
		t.Fatalf("db build log days = %d, %v", buildDays, err)
	}
	if store.rows[KeyRetentionAuditDays].IsSecret {
		t.Fatal("retention settings must not be stored as secret")
	}
}

func TestRetentionValidation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, nil)
	for _, raw := range []string{"-1", "3651", "abc"} {
		_, err := svc.Update(ctx, map[string]*string{KeyRetentionAuditDays: strPtr(raw)}, nil, nil)
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("Update(%q) err = %v, want ValidationError", raw, err)
		}
	}
}
