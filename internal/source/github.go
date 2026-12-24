// SPDX-License-Identifier: Apache-2.0

package source

import (
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

type githubPayload struct {
	AppID          int64  `json:"app_id"`
	InstallationID int64  `json:"installation_id"`
	PrivateKey     string `json:"private_key"`
	Token          string `json:"token"`
}

type githubProvider struct {
	apiBase string
	repo    string
	payload githubPayload
	client  *http.Client
	guard   *netguard.Validator

	mu          sync.Mutex
	token       string
	tokenExpiry time.Time
}

func newGitHub(cfg Config) (Provider, error) {
	var p githubPayload
	if len(cfg.Credential) > 0 {
		if err := json.Unmarshal(cfg.Credential, &p); err != nil {
			return nil, NewError(CodeInvalidConfig, "GitHub 凭证不是合法 JSON")
		}
	}
	if strings.TrimSpace(p.Token) == "" && (p.AppID == 0 || p.InstallationID == 0 || strings.TrimSpace(p.PrivateKey) == "") {
		return nil, NewError(CodeInvalidConfig, "GitHub 凭证需要 token，或 app_id + installation_id + private_key")
	}
	repo := strings.TrimSpace(cfg.RepoRef)
	repo = strings.TrimPrefix(repo, "https://github.com/")
	repo = strings.TrimSuffix(repo, ".git")
	if strings.Count(repo, "/") != 1 {
		return nil, NewError(CodeInvalidConfig, "GitHub repo_ref 必须是 owner/repo")
	}
	apiBase := trimEndpoint(cfg.Endpoint, "https://api.github.com")
	// 只允许 GitHub 官方 API（本机测试除外），避免把控制面变成任意 URL 的 SSRF 代理。
	if apiBase != "https://api.github.com" {
		u, err := url.Parse(apiBase)
		if err != nil || u.Host == "" || !isLoopbackHost(u.Hostname()) {
			return nil, NewError(CodeInvalidConfig, "GitHub endpoint 只能是 https://api.github.com")
		}
	}
	guard := cfg.guard()
	checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := guard.CheckURL(checkCtx, apiBase); err != nil {
		return nil, guardError(err)
	}
	return &githubProvider{
		apiBase: apiBase,
		repo:    repo,
		payload: p,
		client:  guard.NewHTTPClient(90 * time.Second),
		guard:   guard,
	}, nil
}

func (g *githubProvider) Close() error { return nil }

func (g *githubProvider) authToken(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.payload.Token != "" {
		return g.payload.Token, nil
	}
	if g.token != "" && time.Now().Before(g.tokenExpiry.Add(-2*time.Minute)) {
		return g.token, nil
	}
	jwt, err := githubAppJWT(g.payload.AppID, g.payload.PrivateKey, time.Now())
	if err != nil {
		return "", NewError(CodeAuthFailed, "GitHub App 私钥无效: "+err.Error())
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/app/installations/%d/access_tokens", g.apiBase, g.payload.InstallationID), nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.client.Do(req)
	if err != nil {
		return "", NewError(CodeUnreachable, "GitHub API 不可达: "+err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", githubStatusError(resp.StatusCode, "获取 installation token")
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Token == "" {
		return "", NewError(CodeAuthFailed, "GitHub installation token 响应非法")
	}
	g.token = out.Token
	g.tokenExpiry = out.ExpiresAt
	return g.token, nil
}

func githubAppJWT(appID int64, privateKeyPEM string, now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return "", fmt.Errorf("private_key 不是 PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k2, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		var ok bool
		key, ok = k2.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("private_key 不是 RSA 私钥")
		}
	} else {
		return "", fmt.Errorf("无法解析 RSA 私钥")
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":%d}`, now.Add(-60*time.Second).Unix(), now.Add(9*time.Minute).Unix(), appID)
	payload := base64.RawURLEncoding.EncodeToString([]byte(claims))
	signing := header + "." + payload
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (g *githubProvider) do(ctx context.Context, path string, accept string) (*http.Response, error) {
	return g.doRequest(ctx, http.MethodGet, path, nil, accept)
}

func (g *githubProvider) doRequest(ctx context.Context, method, path string, body any, accept string) (*http.Response, error) {
	token, err := g.authToken(ctx)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, NewError(CodeInvalidConfig, err.Error())
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, g.apiBase+path, reader)
	if err != nil {
		return nil, NewError(CodeInvalidConfig, err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, transportError(err, CodeUnreachable, "GitHub API 不可达: "+err.Error())
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	resp.Body.Close()
	return nil, githubStatusError(resp.StatusCode, "GitHub API")
}

// PullRequestApprovalCount 统计 PR 当前有效审批人数（每个用户取最新一条 review 状态）。
func (g *githubProvider) PullRequestApprovalCount(ctx context.Context, number int) (int, error) {
	resp, err := g.do(ctx, fmt.Sprintf("/repos/%s/pulls/%d/reviews?per_page=100", g.repo, number), "application/vnd.github+json")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var reviews []struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		State string `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&reviews); err != nil {
		return 0, NewError(CodeUnreachable, "解析 GitHub PR 审批记录失败")
	}
	latest := map[string]string{}
	for _, review := range reviews {
		login := strings.TrimSpace(review.User.Login)
		if login == "" {
			continue
		}
		latest[login] = strings.ToUpper(strings.TrimSpace(review.State))
	}
	count := 0
	for _, state := range latest {
		if state == "APPROVED" {
			count++
		}
	}
	return count, nil
}

// SetCommitStatus 写入 GitHub commit status，供分支保护规则作为合并门禁。
func (g *githubProvider) SetCommitStatus(ctx context.Context, sha, state, contextName, description, targetURL string) error {
	state = strings.ToLower(strings.TrimSpace(state))
	switch state {
	case "pending", "success", "failure", "error":
	default:
		return NewError(CodeInvalidConfig, "不支持的提交状态："+state)
	}
	if len(description) > 140 {
		description = description[:140]
	}
	resp, err := g.doRequest(ctx, http.MethodPost, "/repos/"+g.repo+"/statuses/"+url.PathEscape(sha), map[string]string{
		"state": state, "context": contextName, "description": description, "target_url": targetURL,
	}, "application/vnd.github+json")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func githubStatusError(status int, action string) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewError(CodeAuthFailed, action+"失败：凭证无效或无权限")
	case http.StatusNotFound:
		return NewError(CodePathNotFound, action+"失败：仓库或路径不存在")
	default:
		return NewError(CodeUnreachable, fmt.Sprintf("%s失败：HTTP %d", action, status))
	}
}

func (g *githubProvider) DefaultBranch(ctx context.Context) (string, error) {
	resp, err := g.do(ctx, "/repos/"+g.repo, "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", NewError(CodeUnreachable, "解析 GitHub 仓库信息失败")
	}
	return info.DefaultBranch, nil
}

func (g *githubProvider) ListRefs(ctx context.Context) ([]string, error) {
	resp, err := g.do(ctx, "/repos/"+g.repo+"/branches?per_page=100", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var branches []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&branches); err != nil {
		return nil, NewError(CodeUnreachable, "解析 GitHub 分支失败")
	}
	refs := make([]string, 0, len(branches))
	for _, b := range branches {
		refs = append(refs, b.Name)
	}
	return refs, nil
}

func (g *githubProvider) ListTags(ctx context.Context) ([]string, error) {
	resp, err := g.do(ctx, "/repos/"+g.repo+"/tags?per_page=100", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var tags []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, NewError(CodeUnreachable, "解析 GitHub 标签失败")
	}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag.Name != "" {
			out = append(out, tag.Name)
		}
	}
	return out, nil
}

func (g *githubProvider) ResolveRef(ctx context.Context, ref string) (string, error) {
	resp, err := g.do(ctx, "/repos/"+g.repo+"/commits/"+url.PathEscape(ref), "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil || commit.SHA == "" {
		return "", NewError(CodeUnreachable, "解析 GitHub commit 失败")
	}
	return commit.SHA, nil
}

func (g *githubProvider) ListDockerfiles(ctx context.Context, ref string) ([]string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "HEAD"
	}
	resp, err := g.do(ctx, "/repos/"+g.repo+"/git/trees/"+url.PathEscape(ref)+"?recursive=1", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tree); err != nil {
		return nil, NewError(CodeUnreachable, "解析 GitHub 仓库树失败")
	}
	paths := make([]string, 0, len(tree.Tree))
	for _, item := range tree.Tree {
		if item.Type == "blob" {
			paths = append(paths, item.Path)
		}
	}
	return filterDockerfiles(paths), nil
}

func (g *githubProvider) DetectDockerfile(ctx context.Context, ref, dockerfilePath string) (bool, error) {
	path := "/repos/" + g.repo + "/contents/" + escapeRepoPath(dockerfilePath) + "?ref=" + url.QueryEscape(ref)
	resp, err := g.do(ctx, path, "application/vnd.github+json")
	if err != nil {
		if e := AsError(err); e.Code == CodePathNotFound {
			return false, nil
		}
		return false, err
	}
	resp.Body.Close()
	return true, nil
}

func (g *githubProvider) ReadFile(ctx context.Context, ref, filePath string) ([]byte, error) {
	path := "/repos/" + g.repo + "/contents/" + escapeRepoPath(filePath) + "?ref=" + url.QueryEscape(ref)
	resp, err := g.do(ctx, path, "application/vnd.github.raw+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 256<<10))
}

func (g *githubProvider) OpenSnapshot(ctx context.Context, commit string) (io.ReadCloser, error) {
	resp, err := g.getSnapshot(ctx, g.apiBase+"/repos/"+g.repo+"/tarball/"+url.PathEscape(commit))
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		resp.Body.Close()
		return nil, NewError(CodeUnreachable, "GitHub 快照不是 gzip")
	}
	return &gzipReadCloser{Reader: zr, closers: []io.Closer{zr, resp.Body}}, nil
}

// snapshotRedirectLimit 限制重定向跳数：官方 tarball 接口固定 302 到 codeload。
const snapshotRedirectLimit = 3

// getSnapshot 请求快照并显式跟随重定向。
// netguard 的客户端不跟随重定向（防 SSRF），而 GitHub 的 tarball 接口必然 302 到
// codeload，因此这里逐跳校验目标地址后才继续，且不把令牌转发给重定向目标。
func (g *githubProvider) getSnapshot(ctx context.Context, rawURL string) (*http.Response, error) {
	token, err := g.authToken(ctx)
	if err != nil {
		return nil, err
	}
	current := rawURL
	for hop := 0; hop < snapshotRedirectLimit; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			return nil, NewError(CodeInvalidConfig, err.Error())
		}
		if hop == 0 {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", "application/vnd.github+json")
		}
		resp, err := g.client.Do(req)
		if err != nil {
			return nil, transportError(err, CodeUnreachable, "下载 GitHub 快照失败: "+err.Error())
		}
		if !isSnapshotRedirect(resp.StatusCode) {
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				resp.Body.Close()
				return nil, githubStatusError(resp.StatusCode, "下载 GitHub 快照")
			}
			return resp, nil
		}
		location := strings.TrimSpace(resp.Header.Get("Location"))
		resp.Body.Close()
		next, err := resolveSnapshotRedirect(current, location)
		if err != nil {
			return nil, err
		}
		if _, err := g.guard.CheckURL(ctx, next.Scheme+"://"+next.Host); err != nil {
			return nil, guardError(err)
		}
		current = next.String()
	}
	return nil, NewError(CodeUnreachable, "下载 GitHub 快照失败：重定向次数过多")
}

func isSnapshotRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// resolveSnapshotRedirect 解析 Location（支持相对地址），并限制为 http(s)。
func resolveSnapshotRedirect(current, location string) (*url.URL, error) {
	if location == "" {
		return nil, NewError(CodeUnreachable, "下载 GitHub 快照失败：重定向缺少 Location")
	}
	ref, err := url.Parse(location)
	if err != nil {
		return nil, NewError(CodeUnreachable, "下载 GitHub 快照失败：重定向地址非法")
	}
	base, err := url.Parse(current)
	if err != nil {
		return nil, NewError(CodeUnreachable, "下载 GitHub 快照失败：重定向地址非法")
	}
	next := base.ResolveReference(ref)
	if next.Scheme != "https" && next.Scheme != "http" {
		return nil, NewError(CodeUnreachable, "下载 GitHub 快照失败：重定向只支持 http(s) 地址")
	}
	return next, nil
}

type gzipReadCloser struct {
	io.Reader
	closers []io.Closer
}

func (g *gzipReadCloser) Close() error {
	var first error
	for _, c := range g.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
