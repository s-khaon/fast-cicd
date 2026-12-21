// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestM3DeployConcurrencyConflictsAre409 验证并发部署冲突映射为 409，而不是 500。
func TestM3DeployConcurrencyConflictsAre409(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	cases := []struct {
		err  error
		code string
	}{
		{store.ErrDeployInProgress, "DEPLOY_IN_PROGRESS"},
		{store.ErrDeployLocked, "DEPLOY_BUSY"},
	}
	for _, tc := range cases {
		_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
		st.createDeployErr = tc.err
		rec := doRequest(t, h, http.MethodPost, "/api/v1/plans/"+plan.PlanHash+"/deploy", map[string]any{}, token)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("deploy conflict = %d body=%s, want 409 %s", rec.Code, rec.Body.String(), tc.code)
		}
	}
	st.createDeployErr = nil
}
