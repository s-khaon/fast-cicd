// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseAndApplyEnvOverrides(t *testing.T) {
	overrides, err := parseEnvOverrides(
		[]string{
			"POWER_API_DEFAULT_DEVICE=dev-123",
			"SECRET_ENV=@secret/esp-control-secrets/KEY",
			"CONFIG_ENV=@configmap/app-config/mode",
		},
		[]string{"OLD"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !overrides.enabled() || !strings.Contains(overrides.note(), "POWER_API_DEFAULT_DEVICE") {
		t.Fatalf("overrides = %+v", overrides)
	}
	spec := map[string]any{
		"env": []any{
			map[string]any{"name": "KEEP", "value": "1"},
			map[string]any{"name": "OLD", "value": "legacy"},
			map[string]any{"name": "SECRET_ENV", "secret_ref": map[string]any{"name": "old", "key": "k"}},
		},
	}
	overrides.apply(spec)
	entries, _ := spec["env"].([]any)
	if len(entries) != 4 {
		t.Fatalf("env entries = %#v", entries)
	}
	byName := map[string]map[string]any{}
	for _, raw := range entries {
		entry := mapOf(raw)
		byName[stringField(entry, "name")] = entry
	}
	if _, ok := byName["OLD"]; ok {
		t.Fatal("OLD should be unset")
	}
	if stringField(byName["POWER_API_DEFAULT_DEVICE"], "value") != "dev-123" {
		t.Fatalf("default device = %#v", byName["POWER_API_DEFAULT_DEVICE"])
	}
	if stringField(byName["KEEP"], "value") != "1" {
		t.Fatalf("KEEP should remain: %#v", byName["KEEP"])
	}
	secretRef := mapOf(byName["SECRET_ENV"]["secret_ref"])
	if stringField(secretRef, "name") != "esp-control-secrets" || stringField(secretRef, "key") != "KEY" {
		t.Fatalf("secret_ref = %#v", secretRef)
	}
	configRef := mapOf(byName["CONFIG_ENV"]["config_map_ref"])
	if stringField(configRef, "name") != "app-config" || stringField(configRef, "key") != "mode" {
		t.Fatalf("config_map_ref = %#v", configRef)
	}

	if _, err := parseEnvOverrides([]string{"NO_EQUALS"}, nil); err == nil {
		t.Fatal("NO_EQUALS should fail")
	}
	if _, err := parseEnvOverrides([]string{"A=@secret/only-name"}, nil); err == nil {
		t.Fatal("malformed secret ref should fail")
	}
	if _, err := parseEnvOverrides([]string{"A=x"}, []string{"A"}); err == nil {
		t.Fatal("set/unset same key should fail")
	}
}

func TestDeployPlanSetEnvAndLatestBuild(t *testing.T) {
	cleanEnv(t)
	var patchedEnv []any
	var genBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces":
			fmt.Fprint(w, `{"items":[{"id":"s1","name":"demo"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects":
			fmt.Fprint(w, `{"items":[{"id":"p1","name":"esp-control-web"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects/p1/builds":
			if r.URL.Query().Get("status") != "SUCCEEDED" || r.URL.Query().Get("limit") != "1" {
				t.Errorf("builds query = %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"items":[{"id":"b1","status":"SUCCEEDED"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/spaces/s1/projects/p1/specs/generate":
			_ = json.NewDecoder(r.Body).Decode(&genBody)
			fmt.Fprint(w, `{"spec":{"id":"spec1","app_spec":{"env":[{"name":"KEEP","value":"1"},{"name":"OLD","value":"legacy"}],"secrets":[{"name":"esp-control-web-power","string_data":{"POWER_API_TOKEN":"******"}}]}}}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/specs/spec1":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			appSpec := mapOf(body["app_spec"])
			patchedEnv, _ = appSpec["env"].([]any)
			if secrets := anyItems(appSpec["secrets"]); len(secrets) != 1 {
				t.Errorf("secrets should be preserved: %#v", appSpec["secrets"])
			}
			fmt.Fprint(w, `{"spec":{"id":"spec1"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/specs/spec1/confirm":
			fmt.Fprint(w, `{"plan":{"plan_hash":"ph1"},"manifest":"kind: Deployment","state":{},"plan_warnings":[{"code":"HOST_CONFLICT","message":"host occupied"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t,
		"--server", srv.URL, "--token", "fcag_test",
		"deploy", "plan", "--project", "p1", "--environment", "default",
		"--set-env", "POWER_API_DEFAULT_DEVICE=dev-123",
		"--set-env", "SECRET_ENV=@secret/esp-control-secrets/KEY",
		"--unset-env", "OLD", "--json",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d stderr=%q stdout=%s", code, errOut, out)
	}
	if stringField(genBody, "build_id") != "b1" {
		t.Fatalf("build_id = %v", genBody["build_id"])
	}
	if len(patchedEnv) != 3 {
		t.Fatalf("patched env = %#v", patchedEnv)
	}
	names := map[string]bool{}
	for _, raw := range patchedEnv {
		names[stringField(mapOf(raw), "name")] = true
	}
	if !names["KEEP"] || !names["POWER_API_DEFAULT_DEVICE"] || !names["SECRET_ENV"] || names["OLD"] {
		t.Fatalf("patched env names = %#v", names)
	}
	m := singleJSON(t, out)
	data := mapOf(m["data"])
	warnings := anyItems(data["plan_warnings"])
	if len(warnings) != 1 || stringField(mapOf(warnings[0]), "code") != "HOST_CONFLICT" {
		t.Fatalf("plan_warnings = %#v", data["plan_warnings"])
	}
}

func TestDeployPlanResolveBuildFromArtifact(t *testing.T) {
	cleanEnv(t)
	var genBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces":
			fmt.Fprint(w, `{"items":[{"id":"s1"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects":
			fmt.Fprint(w, `{"items":[{"id":"p1"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects/p1/images":
			fmt.Fprint(w, `{"items":[{"id":"a1","build_id":"b2"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/spaces/s1/projects/p1/specs/generate":
			_ = json.NewDecoder(r.Body).Decode(&genBody)
			fmt.Fprint(w, `{"spec":{"id":"spec1","app_spec":{"env":[]}}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/specs/spec1/confirm":
			fmt.Fprint(w, `{"plan":{"plan_hash":"ph2"},"manifest":"kind: Deployment","state":{},"plan_warnings":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t,
		"--server", srv.URL, "--token", "fcag_test",
		"deploy", "plan", "--project", "p1", "--environment", "default", "--artifact", "a1", "--json",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d stderr=%q stdout=%s", code, errOut, out)
	}
	if stringField(genBody, "build_id") != "b2" || stringField(genBody, "artifact_id") != "a1" {
		t.Fatalf("generate body = %#v", genBody)
	}
}
