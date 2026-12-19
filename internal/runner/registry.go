// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

var digestRE = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// RegistryClient 通过 OCI Distribution API 回读 manifest digest。
type RegistryClient struct {
	Host     string
	Username string
	Password string
	Insecure bool
	HTTP     *http.Client
}

// ManifestDigest 返回 registry 权威 digest；tag 只作为查询引用。
func (c *RegistryClient) ManifestDigest(ctx context.Context, repository, reference string) (string, error) {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	scheme := "https"
	if c.Insecure {
		scheme = "http"
	}
	// tag/digest 作为 reference：tag 允许的字符无需转义，digest 中的冒号必须保留。
	ref := strings.ReplaceAll(url.PathEscape(reference), "%3A", ":")
	u := fmt.Sprintf("%s://%s/v2/%s/manifests/%s", scheme, c.Host, strings.Trim(repository, "/"), ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", &Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 不可达: " + err.Error()}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：robot 账号或权限错误"}
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusRequestEntityTooLarge:
		return "", &Error{Code: model.ErrRegistryQuota, Message: fmt.Sprintf("Harbor 配额或限流：HTTP %d", resp.StatusCode)}
	case resp.StatusCode == http.StatusNotFound:
		return "", &Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 中找不到刚推送的 manifest"}
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return "", &Error{Code: model.ErrRegistryUnreachable, Message: fmt.Sprintf("Harbor 返回 HTTP %d", resp.StatusCode)}
	}
	digest := resp.Header.Get("Docker-Content-Digest")
	if digest == "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(body)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	}
	digest = strings.TrimSpace(digest)
	if !digestRE.MatchString(digest) {
		return "", &Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 未返回合法 digest"}
	}
	return digest, nil
}
