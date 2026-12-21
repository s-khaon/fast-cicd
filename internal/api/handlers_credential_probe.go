// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

type credentialTestRequest struct {
	Provider     string `json:"provider"`
	Type         string `json:"type"`
	Token        string `json:"token"`
	BaseURL      string `json:"base_url"`
	Repo         string `json:"repo"`
	Ref          string `json:"ref"`
	Host         string `json:"host"`
	Username     string `json:"username"`
	PrivateKey   string `json:"private_key"`
	KnownHosts   string `json:"known_hosts"`
	CredentialID string `json:"credential_id"`
}

type credentialTestResult struct {
	OK              bool     `json:"ok"`
	Code            string   `json:"code,omitempty"`
	Message         string   `json:"message,omitempty"`
	Provider        string   `json:"provider"`
	RepoCount       int      `json:"repo_count"`
	DefaultBranch   string   `json:"default_branch,omitempty"`
	DockerfileFound bool     `json:"dockerfile_found"`
	Scopes          []string `json:"scopes,omitempty"`
	LatencyMS       int64    `json:"latency_ms"`
}

func testResult(provider string, started time.Time) credentialTestResult {
	return credentialTestResult{Provider: provider, LatencyMS: time.Since(started).Milliseconds()}
}

func (s *Server) handleTestCredential(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req credentialTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = strings.TrimSpace(req.Type)
	}
	resourceID := ""
	if strings.TrimSpace(req.CredentialID) != "" {
		cid, err := uuid.Parse(strings.TrimSpace(req.CredentialID))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "credential_id 不是合法 UUID")
			return
		}
		cred, err := s.store.GetCredential(r.Context(), sid, cid)
		if err != nil {
			// 不存在、已撤销或跨空间统一 404，不泄露凭证元数据。
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		if cred.Visibility == "private" {
			user := userFrom(r.Context())
			if user == nil || cred.OwnerUserID != user.ID {
				writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
				return
			}
			role := roleFrom(r.Context())
			if role == nil || !authz.Has(*role, authz.CredentialTestOwn) {
				writePermissionForbidden(w, r, "credential.test", []string{authz.CredentialTestOwn}, "测试自己的 private 凭证需要 credential.test_own")
				return
			}
		} else {
			role := roleFrom(r.Context())
			if role == nil || !authz.Has(*role, authz.CredentialTestShared) {
				writePermissionForbidden(w, r, "credential.test", []string{authz.CredentialTestShared},
					"测试共享凭证需要 credential.test_shared；member 可以在项目与构建中引用")
				return
			}
		}
		// 已保存凭证以存储类型为准，避免用 A 类型凭证调用 B 类型探测。
		provider = credentialProvider(cred.Type)
		if provider == "" {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "该凭证类型暂不支持连接测试；可在项目校验或构建时验证")
			return
		}
		plaintext, decErr := s.enc.Decrypt(cred.PayloadEnc, credentialAAD(cred.SpaceID, cred.ID))
		if decErr != nil {
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证解密失败")
			return
		}
		var payload struct {
			Token      string `json:"token"`
			PrivateKey string `json:"private_key"`
			Username   string `json:"username"`
		}
		_ = json.Unmarshal(plaintext, &payload)
		if req.Token == "" {
			req.Token = payload.Token
		}
		if req.PrivateKey == "" {
			req.PrivateKey = payload.PrivateKey
		}
		if req.Username == "" {
			req.Username = payload.Username
		}
		// 已保存凭证只能使用凭证内的 base_url/host；请求体不得覆盖，避免把共享 token 发到攻击者地址。
		req.BaseURL = cred.BaseURL
		req.Host = cred.BaseURL
		resourceID = cred.ID.String()
	} else {
		// 未保存凭证属于连接向导，按 private 自助测试授权。
		role := roleFrom(r.Context())
		if role == nil || !authz.Has(*role, authz.CredentialTestOwn) {
			writePermissionForbidden(w, r, "credential.test", []string{authz.CredentialTestOwn}, "测试未保存凭证需要 credential.test_own")
			return
		}
	}
	if provider == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "provider 不能为空")
		return
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var result credentialTestResult
	if s.credentialTester != nil {
		result = s.credentialTester(ctx, req)
	} else {
		validator := s.outboundValidator(ctx)
		switch provider {
		case "github":
			result = testGitHub(ctx, req, started, validator)
		case "gitlab":
			result = testGitLab(ctx, req, started, validator)
		case "ssh":
			result = testSSH(ctx, req, started, validator)
		default:
			writeError(w, r, http.StatusBadRequest, CodeValidation, "provider 必须是 github、gitlab 或 ssh")
			return
		}
	}
	s.audit(r, &sid, "credential.test", "credential", resourceID, map[bool]string{true: "SUCCESS", false: "FAILURE"}[result.OK])
	writeJSON(w, http.StatusOK, result)
}

func credentialProvider(credType string) string {
	switch credType {
	case model.CredentialGit:
		return "github"
	case model.CredentialGitLab:
		return "gitlab"
	case model.CredentialSSH:
		return "ssh"
	}
	return ""
}

func classifyHTTPFailure(provider string, status int) (string, string) {
	switch {
	case status == http.StatusUnauthorized:
		return "TOKEN_INVALID", "token 无效或已过期，请重新生成"
	case status == http.StatusForbidden:
		return "TOKEN_SCOPE_INSUFFICIENT", provider + " 返回 403：token 有效但权限或 scope 不足"
	case status == http.StatusNotFound:
		return "REPO_NOT_FOUND", "仓库不存在，或该 token 没有勾选这个仓库"
	case status == http.StatusTooManyRequests:
		return "SOURCE_RATE_LIMITED", "代码源限流，请稍后重试"
	case status >= 300 && status < 400:
		return netguard.CodeRedirectDenied, "目标返回重定向，已拒绝跟随；请直接填写最终地址（例如 GitLab 实例根地址）"
	default:
		return "SOURCE_UNREACHABLE", fmt.Sprintf("代码源返回 HTTP %d", status)
	}
}

func classifyTransportError(err error) (string, string) {
	if ng, ok := netguard.AsError(err); ok {
		// 出站校验错误已经是不含内部地址的可操作文案。
		return ng.Code, ng.Message
	}
	var certErr *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	if errors.As(err, &certErr) || errors.As(err, &unknown) || errors.As(err, &hostname) || errors.As(err, &invalid) {
		return "TLS_CERT_INVALID", "TLS 证书不受信任；请使用受信任证书，或由管理员导入内部 CA"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "SOURCE_UNREACHABLE", "连接超时（12s）；请检查地址、网络与出口白名单"
	}
	return "SOURCE_UNREACHABLE", "无法连接到代码源：请检查地址、端口、网络与出站白名单"
}

// outboundError 把出站校验错误写入探测结果，不返回内部网络细节。
func outboundError(res credentialTestResult, err error) credentialTestResult {
	res.Code, res.Message = classifyTransportError(err)
	return res
}

func testGitHub(ctx context.Context, req credentialTestRequest, started time.Time, validator *netguard.Validator) credentialTestResult {
	res := testResult("github", started)
	token := strings.TrimSpace(req.Token)
	if token == "" {
		res.Code, res.Message = "TOKEN_INVALID", "请粘贴 GitHub fine-grained token"
		return res
	}
	if strings.HasPrefix(token, "ghp_") {
		res.Scopes = append(res.Scopes, "classic token（建议改用 fine-grained）")
	}
	repo := strings.Trim(strings.TrimSpace(req.Repo), "/")
	repo = strings.TrimSuffix(strings.TrimPrefix(repo, "https://github.com/"), ".git")
	// GitHub 只访问官方 api.github.com；仍走统一拨号校验，便于统一错误分类。
	client := validator.NewHTTPClient(10 * time.Second)
	read := func(path string, accept string) (*http.Response, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com"+path, nil)
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Accept", accept)
		httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		return client.Do(httpReq)
	}
	if repo != "" {
		if strings.Count(repo, "/") != 1 {
			res.Code, res.Message = "VALIDATION_ERROR", "仓库格式应为 owner/repo"
			return res
		}
		resp, err := read("/repos/"+repo, "application/vnd.github+json")
		if err != nil {
			res.Code, res.Message = classifyTransportError(err)
			return res
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			res.Code, res.Message = classifyHTTPFailure("GitHub", resp.StatusCode)
			return res
		}
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&info)
		res.RepoCount = 1
		res.DefaultBranch = info.DefaultBranch
		ref := strings.TrimSpace(req.Ref)
		if ref == "" {
			ref = info.DefaultBranch
		}
		if ref == "" {
			ref = "main"
		}
		dfResp, dfErr := read("/repos/"+repo+"/contents/Dockerfile?ref="+url.QueryEscape(ref), "application/vnd.github+json")
		if dfErr == nil {
			res.DockerfileFound = dfResp.StatusCode == http.StatusOK
			dfResp.Body.Close()
		}
		res.OK = true
		return res
	}
	resp, err := read("/repos?per_page=100&sort=updated", "application/vnd.github+json")
	if err != nil {
		res.Code, res.Message = classifyTransportError(err)
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Code, res.Message = classifyHTTPFailure("GitHub", resp.StatusCode)
		return res
	}
	var items []struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		res.Code, res.Message = "SOURCE_UNREACHABLE", "GitHub 响应不是合法 JSON"
		return res
	}
	res.RepoCount = len(items)
	if len(items) > 0 {
		res.DefaultBranch = items[0].DefaultBranch
	}
	res.OK = true
	res.Message = "可以读取仓库；如需校验 Dockerfile，请填写仓库 owner/repo"
	return res
}

func testGitLab(ctx context.Context, req credentialTestRequest, started time.Time, validator *netguard.Validator) credentialTestResult {
	res := testResult("gitlab", started)
	token := strings.TrimSpace(req.Token)
	if token == "" {
		res.Code, res.Message = "TOKEN_INVALID", "请粘贴 GitLab Project / Group / Personal Access Token"
		return res
	}
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if base == "" {
		res.Code, res.Message = "VALIDATION_ERROR", "请填写自建 GitLab 根地址（含 https://）；已保存凭证需先更新 base_url"
		return res
	}
	// 统一出站校验：默认 HTTPS；HTTP、私网或非默认端口必须命中白名单。
	target, err := validator.CheckURL(ctx, base)
	if err != nil {
		return outboundError(res, err)
	}
	base = strings.TrimRight(target.URL.String(), "/")
	client := validator.NewHTTPClient(10 * time.Second)
	read := func(path string) (*http.Response, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v4"+path, nil)
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("PRIVATE-TOKEN", token)
		httpReq.Header.Set("Accept", "application/json")
		return client.Do(httpReq)
	}
	repo := strings.Trim(strings.TrimSpace(req.Repo), "/")
	if repo != "" {
		resp, err := read("/projects/" + url.PathEscape(repo))
		if err != nil {
			res.Code, res.Message = classifyTransportError(err)
			return res
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			res.Code, res.Message = classifyHTTPFailure("GitLab", resp.StatusCode)
			return res
		}
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&info)
		res.RepoCount = 1
		res.DefaultBranch = info.DefaultBranch
		ref := strings.TrimSpace(req.Ref)
		if ref == "" {
			ref = info.DefaultBranch
		}
		if ref == "" {
			ref = "main"
		}
		dfResp, dfErr := read("/projects/" + url.PathEscape(repo) + "/repository/files/Dockerfile?ref=" + url.QueryEscape(ref))
		if dfErr == nil {
			res.DockerfileFound = dfResp.StatusCode == http.StatusOK
			dfResp.Body.Close()
		}
		res.OK = true
		return res
	}
	resp, err := read("/projects?membership=true&per_page=20&simple=true")
	if err != nil {
		res.Code, res.Message = classifyTransportError(err)
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Code, res.Message = classifyHTTPFailure("GitLab", resp.StatusCode)
		return res
	}
	var items []struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		res.Code, res.Message = "SOURCE_UNREACHABLE", "GitLab 响应不是合法 JSON"
		return res
	}
	res.RepoCount = len(items)
	if len(items) > 0 {
		res.DefaultBranch = items[0].DefaultBranch
	}
	res.OK = true
	res.Message = "可以读取项目；如需校验 Dockerfile，请填写项目路径"
	return res
}

func testSSH(ctx context.Context, req credentialTestRequest, started time.Time, validator *netguard.Validator) credentialTestResult {
	res := testResult("ssh", started)
	privateKey := strings.TrimSpace(req.PrivateKey)
	if privateKey == "" {
		res.Code, res.Message = "SSH_KEY_INVALID", "没有可用的私钥；请生成或粘贴只读私钥"
		return res
	}
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err != nil {
		res.Code, res.Message = "SSH_KEY_INVALID", "私钥无法解析；请使用未加密的 OpenSSH 或 PEM 私钥"
		return res
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		res.Code, res.Message = "HOST_REQUIRED", "请填写 SSH 主机（host 或 host:port）；已保存凭证需在保存时填写 host"
		return res
	}
	if strings.TrimSpace(req.KnownHosts) == "" {
		res.Code, res.Message = "HOST_KEY_REQUIRED", "请粘贴 known_hosts 条目以校验主机指纹（拒绝跳过校验）"
		return res
	}
	// 统一出站校验：禁止环回/链路本地/元数据；私网与非默认端口必须命中白名单。
	hostName, hostPort, addrs, checkErr := validator.CheckHostPort(ctx, host)
	if checkErr != nil {
		return outboundError(res, checkErr)
	}
	addr := net.JoinHostPort(hostName, strconv.Itoa(hostPort))
	tmp, err := os.CreateTemp("", "fast-cicd-known-hosts-*")
	if err != nil {
		res.Code, res.Message = "INTERNAL_ERROR", "无法创建临时 known_hosts"
		return res
	}
	defer os.Remove(tmp.Name())
	_ = tmp.Chmod(0o600)
	if _, err := tmp.WriteString(strings.TrimSpace(req.KnownHosts) + "\n"); err != nil {
		tmp.Close()
		res.Code, res.Message = "INTERNAL_ERROR", "写入 known_hosts 失败"
		return res
	}
	_ = tmp.Close()
	callback, err := knownhosts.New(tmp.Name())
	if err != nil {
		res.Code, res.Message = "HOST_KEY_INVALID", "known_hosts 格式不合法"
		return res
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	var dialErr error
	for _, resolved := range addrs {
		conn, dialErr = dialer.DialContext(ctx, "tcp", net.JoinHostPort(resolved.String(), strconv.Itoa(hostPort)))
		if dialErr == nil {
			break
		}
	}
	if dialErr != nil {
		res.Code, res.Message = classifyTransportError(dialErr)
		return res
	}
	defer conn.Close()
	user := strings.TrimSpace(req.Username)
	if user == "" {
		user = "git"
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: callback,
		Timeout:         8 * time.Second,
	})
	if err != nil {
		if strings.Contains(err.Error(), "knownhosts") || strings.Contains(err.Error(), "host key") {
			res.Code, res.Message = "HOST_KEY_MISMATCH", "主机指纹与 known_hosts 不一致，已拒绝连接"
			return res
		}
		res.Code, res.Message = "SOURCE_AUTH_FAILED", "SSH 握手失败：请确认用户名、私钥已在代码源登记为只读 Deploy Key"
		return res
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()
	res.OK = true
	res.Message = "SSH 握手成功，主机指纹已校验；请把公钥以只读 Deploy Key 添加到仓库"
	return res
}

func (s *Server) handleGenerateSSHKey(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req struct {
		Visibility string `json:"visibility"`
		Username   string `json:"username"`
		Host       string `json:"host"`
		KnownHosts string `json:"known_hosts"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	visibility := req.Visibility
	if visibility == "shared" {
		visibility = "space"
	}
	role := roleFrom(r.Context())
	if visibility == "" {
		if role != nil && authz.Has(*role, authz.CredentialCreateShared) {
			visibility = "space"
		} else {
			visibility = "private"
		}
	}
	if visibility != "space" && visibility != "private" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "visibility 必须是 private 或 shared")
		return
	}
	if visibility == "space" {
		if role == nil || !authz.Has(*role, authz.CredentialCreateShared) {
			writePermissionForbidden(w, r, "credential.ssh_key.generate", []string{authz.CredentialCreateShared},
				"共享 SSH 凭证需要 credential.create_shared；member 可以生成 private 只读密钥")
			return
		}
	} else if role == nil || !authz.Has(*role, authz.CredentialCreatePrivate) {
		writePermissionForbidden(w, r, "credential.ssh_key.generate", []string{authz.CredentialCreatePrivate},
			"生成 private SSH 凭证需要 credential.create_private")
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = "git"
	}
	// 保存 host 后，「测试已保存凭证」只使用凭证内的 host，不再接受请求体覆盖。
	storedHost := ""
	if host := strings.TrimSpace(req.Host); host != "" {
		hostName, port, _, checkErr := s.outboundValidator(r.Context()).CheckHostPort(r.Context(), host)
		if checkErr != nil {
			writeOutboundValidationError(w, r, checkErr)
			return
		}
		storedHost = net.JoinHostPort(hostName, strconv.Itoa(port))
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "生成 SSH 密钥失败")
		return
	}
	block, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "编码 SSH 私钥失败")
		return
	}
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: block})
	sshPublic, err := ssh.NewPublicKey(publicKey)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "编码 SSH 公钥失败")
		return
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic))) + " fast-cicd-readonly"
	payload, _ := json.Marshal(map[string]string{
		"username":    username,
		"private_key": string(privatePEM),
		"known_hosts": strings.TrimSpace(req.KnownHosts),
	})
	credID := uuid.New()
	enc, err := s.enc.Encrypt(payload, credentialAAD(sid, credID))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证加密失败")
		return
	}
	user := userFrom(r.Context())
	cred, err := s.store.CreateCredential(r.Context(), model.Credential{
		ID:          credID,
		SpaceID:     sid,
		OwnerUserID: user.ID,
		Visibility:  visibility,
		Type:        model.CredentialSSH,
		BaseURL:     storedHost,
		AllowedUses: []string{"ssh_read"},
		PayloadEnc:  enc,
		Fingerprint: crypto.Fingerprint(payload),
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "credential.ssh_key.generate", "credential", cred.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{
		"credential":  cred,
		"public_key":  authorized,
		"fingerprint": ssh.FingerprintSHA256(sshPublic),
		"username":    username,
	})
}
