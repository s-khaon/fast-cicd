// SPDX-License-Identifier: Apache-2.0

package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

type sshPayload struct {
	Username   string `json:"username"`
	PrivateKey string `json:"private_key"`
	KnownHosts string `json:"known_hosts"`
	HostKey    string `json:"host_key"`
}

type sshProvider struct {
	path      string
	client    *ssh.Client
	conn      net.Conn
	knownFile string
}

func newSSH(cfg Config) (Provider, error) {
	var p sshPayload
	if len(cfg.Credential) > 0 {
		if err := json.Unmarshal(cfg.Credential, &p); err != nil {
			return nil, NewError(CodeInvalidConfig, "SSH 凭证不是合法 JSON")
		}
	}
	if strings.TrimSpace(p.Username) == "" || strings.TrimSpace(p.PrivateKey) == "" {
		return nil, NewError(CodeInvalidConfig, "SSH 凭证需要 username 与 private_key")
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, NewError(CodeInvalidConfig, "SSH 路径接入必须提供 host[:port]")
	}
	if strings.TrimSpace(cfg.Path) == "" {
		return nil, NewError(CodeInvalidConfig, "SSH 路径接入必须提供目录 path")
	}

	signer, err := ssh.ParsePrivateKey([]byte(p.PrivateKey))
	if err != nil {
		return nil, NewError(CodeAuthFailed, "SSH 私钥无效或带密码")
	}

	var callback ssh.HostKeyCallback
	var knownFile string
	switch {
	case strings.TrimSpace(p.HostKey) != "":
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(p.HostKey))
		if err != nil {
			return nil, NewError(CodeHostKeyMismatch, "host_key 不是合法的 SSH 公钥")
		}
		callback = ssh.FixedHostKey(pub)
	case strings.TrimSpace(p.KnownHosts) != "":
		f, err := os.CreateTemp("", "fast-cicd-known-hosts-*")
		if err != nil {
			return nil, NewError(CodeInvalidConfig, "无法创建临时 known_hosts")
		}
		if err := os.Chmod(f.Name(), 0o600); err != nil {
			f.Close()
			os.Remove(f.Name())
			return nil, NewError(CodeInvalidConfig, "无法设置 known_hosts 权限")
		}
		if _, err := f.WriteString(p.KnownHosts); err != nil {
			f.Close()
			os.Remove(f.Name())
			return nil, NewError(CodeInvalidConfig, "写入 known_hosts 失败")
		}
		f.Close()
		knownFile = f.Name()
		callback, err = knownhosts.New(knownFile)
		if err != nil {
			os.Remove(knownFile)
			return nil, NewError(CodeHostKeyMismatch, "known_hosts 解析失败")
		}
	default:
		return nil, NewError(CodeHostKeyMismatch, "必须提供 known_hosts 或 host_key，拒绝不校验主机指纹")
	}

	guard := cfg.guard()
	checkCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// SSH 与 GitLab 使用同一出站白名单：私网/自定义端口必须显式加白名单，
	// 环回、元数据地址始终拒绝。
	if _, _, _, err := guard.CheckHostPort(checkCtx, cfg.Endpoint); err != nil {
		if knownFile != "" {
			os.Remove(knownFile)
		}
		return nil, guardError(err)
	}

	addr := cfg.Endpoint
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "22")
	}
	conn, err := guard.DialContext(checkCtx, "tcp", addr)
	if err != nil {
		if knownFile != "" {
			os.Remove(knownFile)
		}
		if e, ok := netguard.AsError(err); ok {
			return nil, guardError(e)
		}
		return nil, NewError(CodeUnreachable, "SSH 主机不可达: "+err.Error())
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            p.Username,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: callback,
		Timeout:         15 * time.Second,
	})
	if err != nil {
		conn.Close()
		if knownFile != "" {
			os.Remove(knownFile)
		}
		if strings.Contains(err.Error(), "knownhosts") || strings.Contains(err.Error(), "host key") {
			return nil, NewError(CodeHostKeyMismatch, "SSH 主机指纹不匹配: "+err.Error())
		}
		return nil, NewError(CodeAuthFailed, "SSH 握手失败: "+err.Error())
	}
	return &sshProvider{
		path:      cfg.Path,
		client:    ssh.NewClient(sshConn, chans, reqs),
		conn:      conn,
		knownFile: knownFile,
	}, nil
}

func (s *sshProvider) Close() error {
	if s.client != nil {
		_ = s.client.Close()
	}
	if s.knownFile != "" {
		_ = os.Remove(s.knownFile)
	}
	return nil
}

func (s *sshProvider) run(ctx context.Context, command string) ([]byte, error) {
	session, err := s.client.NewSession()
	if err != nil {
		return nil, NewError(CodeUnreachable, "创建 SSH 会话失败")
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGKILL)
		return nil, NewError(CodeUnreachable, "SSH 命令超时")
	case err := <-done:
		if err != nil {
			return stdout.Bytes(), err
		}
		return stdout.Bytes(), nil
	}
}

func (s *sshProvider) ListRefs(ctx context.Context) ([]string, error) {
	out, err := s.run(ctx, fmt.Sprintf("git -C %s for-each-ref --format='%%(refname:short)' refs/heads", shellQuote(s.path)))
	if err != nil {
		return nil, sshCommandError(err, "读取 git 分支")
	}
	refs := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			refs = append(refs, line)
		}
	}
	return refs, nil
}

func (s *sshProvider) ListTags(ctx context.Context) ([]string, error) {
	out, err := s.run(ctx, fmt.Sprintf("git -C %s for-each-ref --sort=-creatordate --format='%%(refname:short)' refs/tags", shellQuote(s.path)))
	if err != nil {
		return nil, sshCommandError(err, "读取 git 标签")
	}
	tags := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			tags = append(tags, line)
		}
	}
	return tags, nil
}

func (s *sshProvider) ResolveRef(ctx context.Context, ref string) (string, error) {
	out, err := s.run(ctx, fmt.Sprintf("git -C %s rev-parse --verify %s^{commit}", shellQuote(s.path), shellQuote(ref)))
	if err != nil {
		return "", sshCommandError(err, "解析 git commit")
	}
	sha := strings.TrimSpace(string(out))
	if len(sha) < 7 {
		return "", NewError(CodeNotGitRepo, "SSH 路径不是 Git 仓库或没有有效 commit")
	}
	return sha, nil
}

func (s *sshProvider) ListDockerfiles(ctx context.Context, _ string) ([]string, error) {
	out, err := s.run(ctx, fmt.Sprintf("cd %s && find . -type f \\( -name Dockerfile -o -name 'Dockerfile.*' -o -name '*.Dockerfile' \\) -not -path './.git/*' -not -path './node_modules/*' -not -path './vendor/*'", shellQuote(s.path)))
	if err != nil {
		return nil, sshCommandError(err, "扫描 Dockerfile")
	}
	paths := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, line)
		}
	}
	return filterDockerfiles(paths), nil
}

func (s *sshProvider) DetectDockerfile(ctx context.Context, ref, dockerfilePath string) (bool, error) {
	path := strings.TrimRight(s.path, "/") + "/" + strings.TrimLeft(dockerfilePath, "/")
	_, err := s.run(ctx, "test -f "+shellQuote(path))
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(*ssh.ExitError); ok && exitErr.ExitStatus() == 1 {
		return false, nil
	}
	return false, sshCommandError(err, "检查 Dockerfile")
}

func (s *sshProvider) ReadFile(ctx context.Context, _ string, filePath string) ([]byte, error) {
	path := strings.TrimRight(s.path, "/") + "/" + strings.TrimLeft(filePath, "/")
	out, err := s.run(ctx, "head -c 262144 "+shellQuote(path))
	if err != nil {
		return nil, sshCommandError(err, "读取文件")
	}
	return out, nil
}

func (s *sshProvider) OpenSnapshot(ctx context.Context, commit string) (io.ReadCloser, error) {
	session, err := s.client.NewSession()
	if err != nil {
		return nil, NewError(CodeUnreachable, "创建 SSH 快照会话失败")
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		return nil, NewError(CodeUnreachable, "SSH 快照管道失败")
	}
	var stderr bytes.Buffer
	session.Stderr = &stderr
	if err := session.Start("tar -C " + shellQuote(s.path) + " -cf - ."); err != nil {
		session.Close()
		return nil, sshCommandError(err, "启动只读快照")
	}
	go func() { _ = session.Wait() }()
	return &sshSnapshotReader{Reader: stdout, session: session, stderr: &stderr}, nil
}

type sshSnapshotReader struct {
	io.Reader
	session *ssh.Session
	stderr  *bytes.Buffer
}

func (r *sshSnapshotReader) Close() error {
	_ = r.session.Signal(ssh.SIGTERM)
	return r.session.Close()
}

func sshCommandError(err error, action string) error {
	if exitErr, ok := err.(*ssh.ExitError); ok {
		msg := strings.ToLower(exitErr.Error())
		switch {
		case strings.Contains(msg, "permission denied"):
			return NewError(CodeAuthFailed, action+"失败：SSH 用户无权限")
		case exitErr.ExitStatus() == 128, strings.Contains(msg, "not a git repository"):
			return NewError(CodeNotGitRepo, action+"失败：路径不是 Git 仓库")
		default:
			return NewError(CodePathNotFound, fmt.Sprintf("%s失败：退出码 %d", action, exitErr.ExitStatus()))
		}
	}
	return NewError(CodeUnreachable, action+"失败: "+err.Error())
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
