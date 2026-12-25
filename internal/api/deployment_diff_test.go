// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestBuildRollbackDiff(t *testing.T) {
	current := model.Deployment{
		Revision: 3, ImageDigest: "sha256:newdigest",
		AppSpecJSON: json.RawMessage(`{"app":{"name":"demo","replicas":2},"image":{"repository":"team/demo"},"env":{"MODE":"new"}}`),
	}
	target := model.Deployment{
		Revision: 1, ImageDigest: "sha256:olddigest",
		AppSpecJSON: json.RawMessage(`{"app":{"name":"demo","replicas":1},"image":{"repository":"team/demo"},"env":{"MODE":"old"}}`),
	}
	diff := buildRollbackDiff(current, target)
	if !diff.DigestChanged || diff.CurrentImageDigest != "sha256:newdigest" || diff.TargetImageDigest != "sha256:olddigest" {
		t.Fatalf("digest diff = %+v", diff)
	}
	if !diff.AppSpecChanged {
		t.Fatalf("expected app spec change, got %+v", diff)
	}
	for _, want := range []string{
		"--- current (revision 3)", "+++ target (revision 1)", "@@",
		`-    "replicas": 2`, `+    "replicas": 1`, `-    "MODE": "new"`, `+    "MODE": "old"`,
		`-    "digest": "sha256:newdigest"`, `+    "digest": "sha256:olddigest"`,
	} {
		if !strings.Contains(diff.AppSpecDiff, want) {
			t.Fatalf("diff missing %q:\n%s", want, diff.AppSpecDiff)
		}
	}

	// 配置和 digest 完全一致时不应报告差异。
	same := buildRollbackDiff(current, model.Deployment{
		Revision: 2, ImageDigest: current.ImageDigest, AppSpecJSON: current.AppSpecJSON,
	})
	if same.DigestChanged || same.AppSpecChanged || same.AppSpecDiff != "" {
		t.Fatalf("expected no diff, got %+v", same)
	}
}
