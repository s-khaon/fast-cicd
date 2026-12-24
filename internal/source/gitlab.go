// SPDX-License-Identifier: Apache-2.0

package source

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type gitlabPayload struct {
	Token string `json:"token"`
}

type gitlabProvider struct {
	apiBase string
	repo    string
	token   string
	client  *http.Client
}

func newGitLab(cfg Config) (Provider, error) {
	endpoint := trimEndpoint(cfg.Endpoint, "")
	if endpoint == "" {
		return nil, NewError(CodeInvalidConfig, "自建 GitLab 必须提供 endpoint")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, NewError(CodeInvalidConfig, "GitLab endpoint 不是合法 URL")
	}
	guard := cfg.guard()
	checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 自建 GitLab 的私网/HTTP 必须在 security.allowed_outbound_hosts 显式加白名单；
	// 环回、链路本地与云元数据地址即使加白名单也会被拒绝。
	if _, err := guard.CheckURL(checkCtx, endpoint); err != nil {
		return nil, guardError(err)
	}
	var p gitlabPayload
	if len(cfg.Credential) > 0 {
		if err := json.Unmarshal(cfg.Credential, &p); err != nil {
			return nil, NewError(CodeInvalidConfig, "GitLab 凭证不是合法 JSON")
		}
	}
	if strings.TrimSpace(p.Token) == "" {
		return nil, NewError(CodeInvalidConfig, "GitLab 凭证缺少 token")
	}
	repo := strings.TrimSpace(cfg.RepoRef)
	if u, err := url.Parse(repo); err == nil && u.Host != "" {
		repo = strings.TrimPrefix(u.Path, "/")
	}
	repo = strings.TrimSuffix(strings.Trim(repo, "/"), ".git")
	if repo == "" {
		return nil, NewError(CodeInvalidConfig, "GitLab repo_ref 不能为空")
	}
	return &gitlabProvider{
		apiBase: endpoint + "/api/v4",
		repo:    url.PathEscape(repo),
		token:   p.Token,
		client:  guard.NewHTTPClient(90 * time.Second),
	}, nil
}

func (g *gitlabProvider) Close() error { return nil }

func (g *gitlabProvider) do(ctx context.Context, path string) (*http.Response, error) {
	return g.doRequest(ctx, http.MethodGet, path, nil)
}

func (g *gitlabProvider) doRequest(ctx context.Context, method, path string, body any) (*http.Response, error) {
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
	req.Header.Set("PRIVATE-TOKEN", g.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, transportError(err, CodeUnreachable, "GitLab API 不可达: "+err.Error())
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	resp.Body.Close()
	return nil, gitlabStatusError(resp.StatusCode, "GitLab API")
}

// PullRequestApprovalCount 读取 MR 当前审批人数。
func (g *gitlabProvider) PullRequestApprovalCount(ctx context.Context, number int) (int, error) {
	resp, err := g.do(ctx, fmt.Sprintf("/projects/%s/merge_requests/%d/approvals", g.repo, number))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var info struct {
		ApprovedBy []struct {
			User struct {
				ID int `json:"id"`
			} `json:"user"`
		} `json:"approved_by"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return 0, NewError(CodeUnreachable, "解析 GitLab MR 审批记录失败")
	}
	seen := map[int]bool{}
	for _, item := range info.ApprovedBy {
		seen[item.User.ID] = true
	}
	return len(seen), nil
}

// SetCommitStatus 写入 GitLab MR 提交状态，供合并门禁使用。
func (g *gitlabProvider) SetCommitStatus(ctx context.Context, sha, state, contextName, description, targetURL string) error {
	state = strings.ToLower(strings.TrimSpace(state))
	switch state {
	case "pending":
	case "success":
	case "failure", "error":
		state = "failed"
	default:
		return NewError(CodeInvalidConfig, "不支持的提交状态："+state)
	}
	if len(description) > 255 {
		description = description[:255]
	}
	resp, err := g.doRequest(ctx, http.MethodPost, "/projects/"+g.repo+"/statuses/"+url.PathEscape(sha), map[string]string{
		"state": state, "name": contextName, "description": description, "target_url": targetURL,
	})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func gitlabStatusError(status int, action string) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewError(CodeAuthFailed, action+"失败：PAT 无效或无权限")
	case http.StatusNotFound:
		return NewError(CodePathNotFound, action+"失败：项目或路径不存在")
	default:
		return NewError(CodeUnreachable, fmt.Sprintf("%s失败：HTTP %d", action, status))
	}
}

func (g *gitlabProvider) DefaultBranch(ctx context.Context) (string, error) {
	resp, err := g.do(ctx, "/projects/"+g.repo)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", NewError(CodeUnreachable, "解析 GitLab 项目信息失败")
	}
	return info.DefaultBranch, nil
}

func (g *gitlabProvider) ListRefs(ctx context.Context) ([]string, error) {
	resp, err := g.do(ctx, "/projects/"+g.repo+"/repository/branches?per_page=100")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var branches []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&branches); err != nil {
		return nil, NewError(CodeUnreachable, "解析 GitLab 分支失败")
	}
	refs := make([]string, 0, len(branches))
	for _, b := range branches {
		refs = append(refs, b.Name)
	}
	return refs, nil
}

func (g *gitlabProvider) ListTags(ctx context.Context) ([]string, error) {
	resp, err := g.do(ctx, "/projects/"+g.repo+"/repository/tags?per_page=100")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var tags []struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, NewError(CodeUnreachable, "解析 GitLab 标签失败")
	}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag.Name != "" {
			out = append(out, tag.Name)
		}
	}
	return out, nil
}

func (g *gitlabProvider) ResolveRef(ctx context.Context, ref string) (string, error) {
	resp, err := g.do(ctx, "/projects/"+g.repo+"/repository/commits/"+url.PathEscape(ref))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var commit struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil || commit.ID == "" {
		return "", NewError(CodeUnreachable, "解析 GitLab commit 失败")
	}
	return commit.ID, nil
}

func (g *gitlabProvider) ListDockerfiles(ctx context.Context, ref string) ([]string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "HEAD"
	}
	paths := []string{}
	for page := 1; page <= 20; page++ {
		resp, err := g.do(ctx, fmt.Sprintf("/projects/%s/repository/tree?ref=%s&recursive=true&per_page=100&page=%d",
			g.repo, url.QueryEscape(ref), page))
		if err != nil {
			return nil, err
		}
		var items []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&items)
		next := resp.Header.Get("X-Next-Page")
		resp.Body.Close()
		if decodeErr != nil {
			return nil, NewError(CodeUnreachable, "解析 GitLab 仓库树失败")
		}
		for _, item := range items {
			if item.Type == "blob" {
				paths = append(paths, item.Path)
			}
		}
		if next == "" {
			break
		}
	}
	return filterDockerfiles(paths), nil
}

func (g *gitlabProvider) DetectDockerfile(ctx context.Context, ref, dockerfilePath string) (bool, error) {
	path := "/projects/" + g.repo + "/repository/files/" + url.PathEscape(strings.TrimPrefix(dockerfilePath, "/")) +
		"?ref=" + url.QueryEscape(ref)
	resp, err := g.do(ctx, path)
	if err != nil {
		if e := AsError(err); e.Code == CodePathNotFound {
			return false, nil
		}
		return false, err
	}
	resp.Body.Close()
	return true, nil
}

func (g *gitlabProvider) ReadFile(ctx context.Context, ref, filePath string) ([]byte, error) {
	path := "/projects/" + g.repo + "/repository/files/" + url.PathEscape(strings.TrimPrefix(filePath, "/")) +
		"/raw?ref=" + url.QueryEscape(ref)
	resp, err := g.do(ctx, path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 256<<10))
}

func (g *gitlabProvider) OpenSnapshot(ctx context.Context, commit string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.apiBase+"/projects/"+g.repo+"/repository/archive.tar.gz?sha="+url.QueryEscape(commit), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("PRIVATE-TOKEN", g.token)
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, transportError(err, CodeUnreachable, "下载 GitLab 快照失败: "+err.Error())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, gitlabStatusError(resp.StatusCode, "下载 GitLab 快照")
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		resp.Body.Close()
		return nil, NewError(CodeUnreachable, "GitLab 快照不是 gzip")
	}
	return &gzipReadCloser{Reader: zr, closers: []io.Closer{zr, resp.Body}}, nil
}
