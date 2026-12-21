// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestMetricsEndpointExposesOpsSignalsWithoutSecrets(t *testing.T) {
	fs := newFakeStore()
	fs.metricCounts = map[string]int64{
		"build.status.QUEUED":               2,
		"build.status.BUILDING":             1,
		"build.status.SUCCEEDED":            7,
		"build.status.FAILED":               3,
		"deployment.status.DEPLOYING":       1,
		"deployment.status.SUCCEEDED":       4,
		"deployment.status.FAILED":          2,
		"build.error.BUILD_FAILED":          3,
		"deployment.error.PREFLIGHT_FAILED": 2,
		"build.error.not-a-code":            9,
	}
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()

	const inviteToken = "invite-secret-token-should-not-leak"
	rec := doRequest(t, h, http.MethodGet, "/api/v1/invitations/"+inviteToken, nil, "")
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusGone {
		t.Fatalf("invitation status = %d", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/credentials", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("credentials status = %d; body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodGet, "/metrics", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"fast_cicd_build_queue_depth 2",
		`fast_cicd_builds{status="BUILDING"} 1`,
		`fast_cicd_build_results_total{status="SUCCEEDED"} 7`,
		`fast_cicd_build_failures_total{error_code="BUILD_FAILED"} 3`,
		`fast_cicd_build_failures_total{error_code="OTHER"} 9`,
		`fast_cicd_deployments{status="DEPLOYING"} 1`,
		`fast_cicd_deployment_failures_total{error_code="PREFLIGHT_FAILED"} 2`,
		"fast_cicd_db_up 1",
		`route="/api/v1/spaces/{sid}/credentials",method="GET",status="200"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q\n%s", want, body)
		}
	}
	for _, secret := range []string{inviteToken, "owner@example.com", spaceA.String()} {
		if strings.Contains(body, secret) {
			t.Fatalf("metrics leaked %q:\n%s", secret, body)
		}
	}
	if strings.Contains(body, `route="/api/v1/invitations/invite-secret`) {
		t.Fatal("invitation token must not be used as metric label")
	}
}
