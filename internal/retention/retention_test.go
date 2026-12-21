// SPDX-License-Identifier: Apache-2.0

package retention

import (
	"testing"
	"time"
)

func TestValidateDays(t *testing.T) {
	for _, days := range []int{0, 1, 30, MaxDays} {
		if err := ValidateDays(days); err != nil {
			t.Fatalf("ValidateDays(%d): %v", days, err)
		}
	}
	for _, days := range []int{-1, MaxDays + 1} {
		if err := ValidateDays(days); err == nil {
			t.Fatalf("ValidateDays(%d) should fail", days)
		}
	}
}

func TestCutoff(t *testing.T) {
	now := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)
	if cutoff, enabled := Cutoff(now, 0); enabled || !cutoff.IsZero() {
		t.Fatalf("days=0 should disable, cutoff=%v enabled=%v", cutoff, enabled)
	}
	if cutoff, enabled := Cutoff(now, -1); enabled || !cutoff.IsZero() {
		t.Fatalf("negative days should disable, cutoff=%v enabled=%v", cutoff, enabled)
	}
	cutoff, enabled := Cutoff(now, 30)
	if !enabled {
		t.Fatal("days=30 should be enabled")
	}
	want := time.Date(2025, 1, 30, 12, 0, 0, 0, time.UTC)
	if !cutoff.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", cutoff, want)
	}
}
