// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	// CCR/Harbor 的 /v2/ 不认 Basic，需要按 Bearer challenge 换取令牌后重试。
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		token, terr := c.bearerToken(ctx, challenge, repository)
		if terr != nil {
			return "", terr
		}
		retry := req.Clone(ctx)
		retry.Header.Set("Authorization", "Bearer "+token)
		resp, err = c.HTTP.Do(retry)
		if err != nil {
			return "", &Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 不可达: " + err.Error()}
		}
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

// bearerToken 按 WWW-Authenticate: Bearer realm=...,service=... 换取访问令牌。
func (c *RegistryClient) bearerToken(ctx context.Context, challenge, repository string) (string, error) {
	scheme, params := parseAuthChallenge(challenge)
	if !strings.EqualFold(scheme, "Bearer") {
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：robot 账号或权限错误"}
	}
	realm := params["realm"]
	if realm == "" {
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：缺少 token realm"}
	}
	query := url.Values{}
	if service := params["service"]; service != "" {
		query.Set("service", service)
	}
	scope := params["scope"]
	if scope == "" {
		scope = "repository:" + strings.Trim(repository, "/") + ":pull"
	}
	query.Set("scope", scope)
	sep := "?"
	if strings.Contains(realm, "?") {
		sep = "&"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm+sep+query.Encode(), nil)
	if err != nil {
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：token 请求构造失败"}
	}
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", &Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 不可达: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &Error{Code: model.ErrRegistryAuth, Message: fmt.Sprintf("Harbor 401：token 接口返回 HTTP %d", resp.StatusCode)}
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：token 响应非法"}
	}
	if body.Token == "" {
		body.Token = body.AccessToken
	}
	if body.Token == "" {
		return "", &Error{Code: model.ErrRegistryAuth, Message: "Harbor 401：token 响应为空"}
	}
	return body.Token, nil
}

// parseAuthChallenge 解析 `Bearer realm="...",service="..."` 形式的认证挑战。
func parseAuthChallenge(header string) (string, map[string]string) {
	params := map[string]string{}
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) < 2 {
		return "", params
	}
	for _, kv := range strings.Split(parts[1], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		params[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return parts[0], params
}
