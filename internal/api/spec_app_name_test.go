// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// TestM2SpecAppNameIsImmutable 验证应用名由项目决定，spec 不能改写（避免覆盖其他项目的工作负载）。
func TestM2SpecAppNameIsImmutable(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded := newM2Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})

	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	if want := projectAppName(seeded.project); spec.App.Name != want {
		t.Fatalf("generated app name = %s, want %s", spec.App.Name, want)
	}

	spec.App.Name = "someone-else-app"
	rec := doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": spec}, token)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "APP_NAME_IMMUTABLE") {
		t.Fatalf("app name patch = %d body=%s", rec.Code, rec.Body.String())
	}
}
