// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestManifestDigestFromHeader(t *testing.T) {
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := &RegistryClient{Host: strings.TrimPrefix(srv.URL, "http://"), Username: "robot", Password: "pw", Insecure: true}
	got, err := c.ManifestDigest(context.Background(), "team/app", "main-abc1234")
	if err != nil {
		t.Fatalf("ManifestDigest: %v", err)
	}
	if got != digest {
		t.Fatalf("digest = %q", got)
	}
	if gotPath != "/v2/team/app/manifests/main-abc1234" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth == "" {
		t.Fatal("expected basic auth")
	}
}

func TestManifestDigestFromBodyAndDigestRef(t *testing.T) {
	body := []byte(`{"schemaVersion":2}`)
	sum := sha256.Sum256(body)
	want := "sha256:" + hex.EncodeToString(sum[:])
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	c := &RegistryClient{Host: strings.TrimPrefix(srv.URL, "http://"), Insecure: true}
	got, err := c.ManifestDigest(context.Background(), "team/app", want)
	if err != nil {
		t.Fatalf("ManifestDigest: %v", err)
	}
	if got != want {
		t.Fatalf("digest = %q want %q", got, want)
	}
	if strings.Contains(gotPath, "%3A") {
		t.Fatalf("digest reference must keep colon: %q", gotPath)
	}
	if !strings.HasSuffix(gotPath, "/manifests/"+want) {
		t.Fatalf("path = %q", gotPath)
	}
}

// CCR/Harbor 的 /v2/ 以 Bearer 挑战返回 401，必须换令牌后重试才能回读 digest。
func TestManifestDigestBearerChallenge(t *testing.T) {
	const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	var srvURL string
	var tokenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"token":"tk-1"}`))
		default:
			if r.Header.Get("Authorization") != "Bearer tk-1" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+srvURL+`/token",service="token-service"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Docker-Content-Digest", digest)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	c := &RegistryClient{Host: strings.TrimPrefix(srv.URL, "http://"), Username: "robot", Password: "pw", Insecure: true}
	got, err := c.ManifestDigest(context.Background(), "team/app", "main-abc1234")
	if err != nil {
		t.Fatalf("ManifestDigest: %v", err)
	}
	if got != digest {
		t.Fatalf("digest = %q want %q", got, digest)
	}
	if tokenAuth == "" {
		t.Fatal("token 请求必须带 registry 凭证")
	}
}

func TestManifestDigestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, model.ErrRegistryAuth},
		{http.StatusTooManyRequests, model.ErrRegistryQuota},
		{http.StatusNotFound, model.ErrRegistryUnreachable},
		{http.StatusInternalServerError, model.ErrRegistryUnreachable},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		c := &RegistryClient{Host: strings.TrimPrefix(srv.URL, "http://"), Insecure: true}
		_, err := c.ManifestDigest(context.Background(), "team/app", "tag")
		srv.Close()
		if err == nil {
			t.Fatalf("status %d should fail", tc.status)
		}
		var codeErr *Error
		if !errors.As(err, &codeErr) || codeErr.Code != tc.want {
			t.Fatalf("status %d code = %v, want %s", tc.status, err, tc.want)
		}
	}
}

func TestManifestDigestInvalidHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Content-Digest", "not-a-digest")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := &RegistryClient{Host: strings.TrimPrefix(srv.URL, "http://"), Insecure: true}
	if _, err := c.ManifestDigest(context.Background(), "team/app", "tag"); err == nil {
		t.Fatal("invalid digest should be rejected")
	}
}

func TestManifestDigestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	c := &RegistryClient{Host: host, Insecure: true, HTTP: &http.Client{}}
	_, err := c.ManifestDigest(context.Background(), "team/app", "tag")
	if err == nil {
		t.Fatal("closed server should fail")
	}
	var codeErr *Error
	if !errors.As(err, &codeErr) || codeErr.Code != model.ErrRegistryUnreachable {
		t.Fatalf("err = %v", err)
	}
}
