// SPDX-License-Identifier: Apache-2.0
package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/settings"
)

func TestCLIDocsAndInstallScriptRenderCurrentVersionAndPublicURL(t *testing.T) {
	fs := newFakeStore()
	srv, _, _, _ := newTestServer(t, fs)
	srv.build.Version = "0.1.56"
	publicURL := "https://cicd.example.com/"
	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyPublicURL: &publicURL,
	}, nil, nil); err != nil {
		t.Fatalf("set public url: %v", err)
	}
	h := srv.Handler()

	cases := []struct {
		path        string
		contentType string
		mustContain []string
	}{
		{
			path:        "/cli.md",
			contentType: "text/markdown",
			mustContain: []string{
				"curl -fsSL https://cicd.example.com/install.sh | bash",
				"fast-cicd auth login --server https://cicd.example.com",
				"当前版本：0.1.56",
			},
		},
		{
			path:        "/install.sh",
			contentType: "text/x-shellscript",
			mustContain: []string{
				`VERSION="0.1.56"`,
				"releases/download/v${VERSION}",
			},
		},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d body=%s", tc.path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, tc.contentType) {
			t.Fatalf("GET %s Content-Type = %q, want prefix %q", tc.path, got, tc.contentType)
		}
		body := rec.Body.String()
		if strings.Contains(body, "{{VERSION}}") || strings.Contains(body, "{{PUBLIC_URL}}") {
			t.Fatalf("GET %s 未替换占位符", tc.path)
		}
		for _, needle := range tc.mustContain {
			if !strings.Contains(body, needle) {
				t.Fatalf("GET %s 缺少 %q", tc.path, needle)
			}
		}
	}
}
