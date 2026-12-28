// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config 是 Runner 进程配置。
type Config struct {
	ControlPlaneURL  string
	Token            string
	RunnerID         string
	Version          string
	Hostname         string
	WorkDir          string
	BuildkitdBin     string
	BuildctlBin      string
	MaxSnapshotBytes int64
	PollInterval     time.Duration
	BuildkitConfig   string
	RegistryInsecure bool
	// RegistryMirrors 按 host 指定拉取镜像的镜像源，用于受限网络下的依赖拉取。
	RegistryMirrors map[string][]string
	// BuildProxyHTTP/BuildProxyHTTPS/BuildProxyNoProxy 是构建期出网代理，
	// 注入 buildkitd 与每个 RUN 步骤，用于 npm/pip/go 等依赖下载。
	BuildProxyHTTP    string
	BuildProxyHTTPS   string
	BuildProxyAll     string
	BuildProxyNoProxy string
	// BuildkitRoot 是 buildkitd 的状态目录（通常挂 PVC），用于跨任务复用层缓存；
	// 为空时每个任务使用工作目录下的临时目录，缓存随任务结束丢失。
	BuildkitRoot string
	// RegistryCache 开启 registry 级构建缓存，跨 Pod/节点复用层缓存。
	RegistryCache bool
	// CacheMode 是 registry 缓存模式（min/max），默认 max。
	CacheMode string
	// BuildMirrorNPM/PIP/GO 是语言生态就近源，作为默认 build-arg 注入，
	// 项目显式配置同名 build-arg 时以项目为准。
	BuildMirrorNPM string
	BuildMirrorPIP string
	BuildMirrorGO  string
	// HealthAddr 是探针监听地址；为空表示不启动探针端口。
	HealthAddr string
}

// TaskTarget 是任务中的单个 Dockerfile → 镜像仓库映射。
type TaskTarget struct {
	DockerfilePath string   `json:"dockerfile_path"`
	Repository     string   `json:"repository"`
	Tags           []string `json:"tags"`
}

// Task 与内部 API 的任务结构一致。
type Task struct {
	BuildID        string            `json:"build_id"`
	ProjectID      string            `json:"project_id"`
	SourceKind     string            `json:"source_kind"`
	StripTopLevel  bool              `json:"strip_top_level"`
	Ref            string            `json:"ref"`
	CommitSHA      string            `json:"commit_sha"`
	DockerfilePath string            `json:"dockerfile_path"`
	SnapshotURL    string            `json:"snapshot_url"`
	Registry       string            `json:"registry"`
	Repository     string            `json:"repository"`
	Tags           []string          `json:"tags"`
	Targets        []TaskTarget      `json:"targets,omitempty"`
	Username       string            `json:"username"`
	Password       string            `json:"password"`
	BuildArgs      map[string]string `json:"build_args"`
	Secrets        map[string]string `json:"secrets"`
	TimeoutSeconds int               `json:"timeout_seconds"`
}

// buildTargets 返回本次构建的全部目标；旧任务没有 Targets 时回退到顶层字段。
func (t *Task) buildTargets() []TaskTarget {
	if len(t.Targets) > 0 {
		return t.Targets
	}
	return []TaskTarget{{
		DockerfilePath: t.DockerfilePath,
		Repository:     t.Repository,
		Tags:           t.Tags,
	}}
}

type resultArtifact struct {
	Digest         string          `json:"digest"`
	Size           int64           `json:"size,omitempty"`
	Tags           []string        `json:"tags,omitempty"`
	Registry       string          `json:"registry,omitempty"`
	Repository     string          `json:"repository,omitempty"`
	DockerfilePath string          `json:"dockerfile_path,omitempty"`
	SBOMFormat     string          `json:"sbom_format,omitempty"`
	SBOM           json.RawMessage `json:"sbom,omitempty"`
}

type resultPayload struct {
	RunnerID    string           `json:"runner_id,omitempty"`
	Status      string           `json:"status"`
	ErrorCode   string           `json:"error_code,omitempty"`
	ErrorDetail string           `json:"error_detail,omitempty"`
	Digest      string           `json:"digest,omitempty"`
	Size        int64            `json:"size,omitempty"`
	Tags        []string         `json:"tags,omitempty"`
	Registry    string           `json:"registry,omitempty"`
	Repository  string           `json:"repository,omitempty"`
	Artifacts   []resultArtifact `json:"artifacts,omitempty"`
}

// Agent 轮询控制面任务并执行 rootless BuildKit 构建。
type Agent struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client
	health healthState
}

// New 构造 Runner。
func New(cfg Config, log *slog.Logger) *Agent {
	if cfg.WorkDir == "" {
		cfg.WorkDir = "/tmp/fast-cicd-runner"
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 3 * time.Second
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = 200 << 20
	}
	if cfg.HealthAddr == "" {
		cfg.HealthAddr = ":8081"
	}
	if cfg.Hostname == "" {
		if host, err := os.Hostname(); err == nil {
			cfg.Hostname = host
		}
	}
	return &Agent{
		cfg:    cfg,
		log:    log,
		client: &http.Client{},
	}
}

// Run 持续领取任务，直到 ctx 取消。
func (a *Agent) Run(ctx context.Context) error {
	if a.cfg.ControlPlaneURL == "" || a.cfg.Token == "" {
		return errors.New("FAST_CICD_CONTROL_PLANE_URL 与 FAST_CICD_RUNNER_TOKEN 必须配置")
	}
	if err := os.MkdirAll(a.cfg.WorkDir, 0o700); err != nil {
		return err
	}
	if err := a.startHealthServer(ctx); err != nil {
		return err
	}
	a.log.Info("runner started", "runner_id", a.cfg.RunnerID, "control_plane", a.cfg.ControlPlaneURL)
	a.health.ready.Store(true)
	a.health.touch()
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		task, err := a.claim(ctx)
		if err != nil {
			a.log.Warn("claim failed", "error", err)
			sleep(ctx, a.cfg.PollInterval)
			continue
		}
		a.health.touch()
		if task == nil {
			sleep(ctx, a.cfg.PollInterval)
			continue
		}
		a.runTask(ctx, task)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (a *Agent) claim(ctx context.Context) (*Task, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{
		"runner_id": a.cfg.RunnerID,
		"version":   a.cfg.Version,
		"hostname":  a.cfg.Hostname,
	})
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, a.baseURL()+"/internal/v1/runner/claim", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	a.setHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("claim HTTP %d", resp.StatusCode)
	}
	var task Task
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&task); err != nil {
		return nil, err
	}
	if task.BuildID == "" || task.SnapshotURL == "" {
		return nil, errors.New("任务字段缺失")
	}
	return &task, nil
}

func (a *Agent) baseURL() string {
	return strings.TrimRight(a.cfg.ControlPlaneURL, "/")
}

func (a *Agent) setHeaders(req *http.Request) {
	req.Header.Set("X-Runner-Token", a.cfg.Token)
	req.Header.Set("X-Runner-Id", a.cfg.RunnerID)
}

func (a *Agent) postJSON(ctx context.Context, path string, payload any) (*http.Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL()+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	a.setHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	return a.client.Do(req)
}

func (a *Agent) runTask(parent context.Context, task *Task) {
	timeout := time.Duration(task.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	ws, err := os.MkdirTemp(a.cfg.WorkDir, "build-"+shortID(task.BuildID)+"-*")
	if err != nil {
		a.reportFailure(context.Background(), task, "BUILD_FAILED", "创建工作区失败: "+err.Error())
		return
	}
	defer os.RemoveAll(ws)

	redactor := NewRedactor(append(valuesOf(task.Secrets), task.Password)...)
	sink := newLogSink(a, task.BuildID, redactor)
	defer sink.Close()

	heartbeatDone := make(chan struct{})
	go a.heartbeat(ctx, task, cancel, heartbeatDone)
	defer close(heartbeatDone)

	a.log.Info("build started", "build_id", task.BuildID, "ref", task.Ref, "commit", task.CommitSHA)
	if err := a.downloadSnapshot(ctx, task, ws, sink); err != nil {
		code, detail := classifyDownload(err)
		a.reportFailure(context.Background(), task, code, detail)
		return
	}
	targets := task.buildTargets()
	for _, target := range targets {
		if len(target.Tags) == 0 {
			a.reportFailure(context.Background(), task, "BUILD_FAILED", "任务未包含镜像 tag")
			return
		}
		if _, err := os.Stat(filepath.Join(ws, target.DockerfilePath)); err != nil {
			a.reportFailure(context.Background(), task, "NO_DOCKERFILE", "快照中不存在 "+target.DockerfilePath)
			return
		}
	}
	// 从构建上下文清单生成 CycloneDX SBOM；失败不阻断构建，平台仍会记录产物签名。
	sbomJSON, sbomErr := GenerateSBOM(ws)
	if sbomErr != nil {
		a.log.Warn("sbom generation failed", "build_id", task.BuildID, "error", sbomErr)
		sbomJSON = nil
	}

	buildkit, socket, err := a.startBuildkit(ctx, ws, task, sink)
	if err != nil {
		code, detail := Classify(err, sink.Tail(), false, false)
		a.reportFailure(context.Background(), task, code, detail)
		return
	}
	defer buildkit.stop()

	dockerConfigDir, err := writeDockerConfig(ws, task)
	if err != nil {
		a.reportFailure(context.Background(), task, "BUILD_FAILED", "写入 registry 认证失败: "+err.Error())
		return
	}
	secretArgs, err := writeSecretFiles(ws, task.Secrets)
	if err != nil {
		a.reportFailure(context.Background(), task, "BUILD_FAILED", "写入构建 secret 失败: "+err.Error())
		return
	}

	// registry 回读固定直连：仓库多为内网/同域，走构建代理会因为 CONNECT 限制返回 502。
	registryTransport := http.DefaultTransport.(*http.Transport).Clone()
	registryTransport.Proxy = nil
	registry := &RegistryClient{
		Host:     task.Registry,
		Username: task.Username,
		Password: task.Password,
		Insecure: a.cfg.RegistryInsecure,
		HTTP:     &http.Client{Timeout: 60 * time.Second, Transport: registryTransport},
	}
	results := make([]resultArtifact, 0, len(targets))
	pushing := false
	for i, target := range targets {
		metaFile := filepath.Join(ws, fmt.Sprintf("build-metadata-%d.json", i))
		args := buildctlArgsForTarget(socket, task, target, secretArgs, metaFile, a.buildExtras(task, target))
		cmd := exec.CommandContext(ctx, a.cfg.BuildctlBin, args...)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+dockerConfigDir)
		cmd.Stdout = sink
		cmd.Stderr = sink
		a.log.Info("buildctl start", "build_id", task.BuildID, "dockerfile", target.DockerfilePath)
		runErr := cmd.Run()

		if ctx.Err() != nil {
			canceled := errors.Is(ctx.Err(), context.Canceled)
			code, detail := Classify(runErr, sink.Tail(), errors.Is(ctx.Err(), context.DeadlineExceeded), canceled)
			a.reportFailure(context.Background(), task, code, detail)
			return
		}
		if runErr != nil {
			code, detail := Classify(runErr, sink.Tail(), false, false)
			a.reportFailure(context.Background(), task, code, detail)
			return
		}
		if !pushing {
			a.stage(task, "PUSHING")
			pushing = true
		}
		// buildctl 的 metadata 已包含推送后的权威 digest，优先使用，避免多一次网络回读。
		digest := readMetadataDigest(metaFile)
		if digest == "" {
			got, err := registry.ManifestDigest(context.Background(), target.Repository, target.Tags[0])
			if err != nil {
				code, detail := Classify(err, sink.Tail(), false, false)
				a.reportFailure(context.Background(), task, code, detail)
				return
			}
			digest = got
		}
		artifact := resultArtifact{
			Digest:         digest,
			Tags:           target.Tags,
			Registry:       task.Registry,
			Repository:     target.Repository,
			DockerfilePath: target.DockerfilePath,
		}
		if len(sbomJSON) > 0 {
			artifact.SBOMFormat = "cyclonedx-json"
			artifact.SBOM = json.RawMessage(sbomJSON)
		}
		results = append(results, artifact)
	}
	a.reportSuccess(task, results)
}

func (a *Agent) downloadSnapshot(ctx context.Context, task *Task, ws string, sink *logSink) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+task.SnapshotURL, nil)
	if err != nil {
		return err
	}
	a.setHeaders(req)
	resp, err := a.client.Do(req)
	if err != nil {
		return &Error{Code: "SNAPSHOT_FAILED", Message: "下载快照失败: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &Error{Code: "SNAPSHOT_FAILED", Message: fmt.Sprintf("快照 HTTP %d: %s", resp.StatusCode, string(body))}
	}
	sink.Add("下载只读快照: " + task.CommitSHA)
	_, err = ExtractTar(ws, resp.Body, a.cfg.MaxSnapshotBytes, task.StripTopLevel)
	return err
}

func classifyDownload(err error) (string, string) {
	if errors.Is(err, ErrArchiveTooLarge) {
		return "ARCHIVE_TOO_LARGE", "快照超过大小上限"
	}
	var codeErr *Error
	if errors.As(err, &codeErr) && codeErr.Code != "" {
		return codeErr.Code, codeErr.Message
	}
	return "SNAPSHOT_FAILED", err.Error()
}

// buildkitProc 跟踪 buildkitd 子进程，避免 Wait 竞态。
type buildkitProc struct {
	cmd  *exec.Cmd
	done chan error
}

func (a *Agent) startBuildkit(ctx context.Context, ws string, task *Task, sink *logSink) (*buildkitProc, string, error) {
	socket := filepath.Join(ws, "buildkitd.sock")
	root := filepath.Join(ws, "buildkit-root")
	if a.cfg.BuildkitRoot != "" {
		// 持久 root：层缓存与依赖缓存跨任务/重启复用，PVC 由 Helm 挂载。
		root = filepath.Join(a.cfg.BuildkitRoot, "buildkit-root")
	}
	home := filepath.Join(ws, "home")
	runDir := filepath.Join(ws, "run")
	for _, dir := range []string{root, home, runDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, "", err
		}
	}
	configPath := filepath.Join(ws, "buildkitd.toml")
	if a.cfg.BuildkitConfig != "" {
		configPath = a.cfg.BuildkitConfig
	} else if err := os.WriteFile(configPath, []byte(buildkitConfigTOML(a.cfg.RegistryMirrors)), 0o600); err != nil {
		return nil, "", err
	}
	args := []string{
		"--addr", "unix://" + socket,
		"--root", root,
		"--config", configPath,
		"--oci-worker-no-process-sandbox",
	}
	cmd := exec.CommandContext(ctx, a.cfg.BuildkitdBin, args...)
	buildNoProxy := mergeNoProxy(firstNonEmpty(a.cfg.BuildProxyNoProxy, os.Getenv("NO_PROXY"), os.Getenv("no_proxy")), task.Registry)
	env := append(os.Environ(),
		"HOME="+home,
		"XDG_RUNTIME_DIR="+runDir,
		"NO_PROXY="+buildNoProxy,
		"no_proxy="+buildNoProxy,
	)
	// 构建代理：buildkitd 拉取基础镜像时生效（镜像层仍优先走 registry mirror）。
	if a.cfg.BuildProxyHTTP != "" {
		env = append(env, "HTTP_PROXY="+a.cfg.BuildProxyHTTP, "http_proxy="+a.cfg.BuildProxyHTTP)
	}
	if a.cfg.BuildProxyHTTPS != "" {
		env = append(env, "HTTPS_PROXY="+a.cfg.BuildProxyHTTPS, "https_proxy="+a.cfg.BuildProxyHTTPS)
	}
	if a.cfg.BuildProxyAll != "" {
		env = append(env, "ALL_PROXY="+a.cfg.BuildProxyAll, "all_proxy="+a.cfg.BuildProxyAll)
	}
	cmd.Env = env
	cmd.Stdout = sink
	cmd.Stderr = sink
	if err := cmd.Start(); err != nil {
		return nil, "", fmt.Errorf("启动 buildkitd 失败: %w", err)
	}
	proc := &buildkitProc{cmd: cmd, done: make(chan error, 1)}
	go func() { proc.done <- cmd.Wait() }()

	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(socket); err == nil {
			return proc, socket, nil
		}
		select {
		case err := <-proc.done:
			return nil, "", fmt.Errorf("buildkitd 提前退出: %v", err)
		case <-ctx.Done():
			proc.stop()
			return nil, "", ctx.Err()
		case <-deadline.C:
			proc.stop()
			return nil, "", errors.New("buildkitd 启动超时")
		case <-ticker.C:
		}
	}
}

func (p *buildkitProc) stop() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	if id == "" {
		return "task"
	}
	return id
}

func (a *Agent) heartbeat(ctx context.Context, task *Task, cancel context.CancelFunc, done <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			callCtx, c := context.WithTimeout(context.Background(), 10*time.Second)
			resp, err := a.postJSON(callCtx, "/internal/v1/builds/"+task.BuildID+"/heartbeat", map[string]string{
				"runner_id": a.cfg.RunnerID,
				"version":   a.cfg.Version,
				"hostname":  a.cfg.Hostname,
			})
			if err == nil {
				a.health.touch()
				var out struct {
					Cancel bool `json:"cancel_requested"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				if out.Cancel {
					a.log.Info("build cancel requested", "build_id", task.BuildID)
					cancel()
				}
			}
			c()
		}
	}
}

func (a *Agent) stage(task *Task, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := a.postJSON(ctx, "/internal/v1/builds/"+task.BuildID+"/stage", map[string]string{"status": status})
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

func (a *Agent) reportSuccess(task *Task, artifacts []resultArtifact) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	payload := resultPayload{
		RunnerID:  a.cfg.RunnerID,
		Status:    "SUCCEEDED",
		Artifacts: artifacts,
	}
	if len(artifacts) > 0 {
		first := artifacts[0]
		payload.Digest = first.Digest
		payload.Tags = first.Tags
		payload.Registry = first.Registry
		payload.Repository = first.Repository
	}
	resp, err := a.postJSON(ctx, "/internal/v1/builds/"+task.BuildID+"/result", payload)
	if err != nil {
		a.log.Error("report success failed", "build_id", task.BuildID, "error", err)
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func (a *Agent) reportFailure(ctx context.Context, task *Task, code, detail string) {
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := a.postJSON(callCtx, "/internal/v1/builds/"+task.BuildID+"/result", resultPayload{
		RunnerID:    a.cfg.RunnerID,
		Status:      "FAILED",
		ErrorCode:   code,
		ErrorDetail: detail,
	})
	if err != nil {
		a.log.Error("report failure failed", "build_id", task.BuildID, "code", code, "error", err)
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	a.log.Warn("build failed", "build_id", task.BuildID, "code", code)
}

// buildExtras 是平台注入到 buildctl 的额外参数：buildArgs 以 --opt build-arg 形式
// 传入（代理/就近源），args 是原始参数（registry 缓存导入导出）。
type buildExtras struct {
	buildArgs []string
	args      []string
}

func buildctlArgs(socket string, task *Task, secretArgs []string, metaFile string, extras buildExtras) []string {
	return buildctlArgsForTarget(socket, task, TaskTarget{
		DockerfilePath: task.DockerfilePath,
		Repository:     task.Repository,
		Tags:           task.Tags,
	}, secretArgs, metaFile, extras)
}

func buildctlArgsForTarget(socket string, task *Task, target TaskTarget, secretArgs []string, metaFile string, extras buildExtras) []string {
	args := []string{
		"--addr", "unix://" + socket,
		"build",
		"--frontend", "dockerfile.v0",
		"--local", "context=.",
		"--local", "dockerfile=.",
		"--opt", "filename=" + target.DockerfilePath,
	}
	keys := make([]string, 0, len(task.BuildArgs))
	for k := range task.BuildArgs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--opt", "build-arg:"+k+"="+task.BuildArgs[k])
	}
	for _, s := range secretArgs {
		args = append(args, "--secret", s)
	}
	for _, kv := range extras.buildArgs {
		args = append(args, "--opt", "build-arg:"+kv)
	}
	args = append(args, extras.args...)
	names := make([]string, 0, len(target.Tags))
	for _, tag := range target.Tags {
		names = append(names, task.Registry+"/"+target.Repository+":"+tag)
	}
	// 多个 tag 必须合并进单个 name 属性并按 CSV 规则整体加引号，
	// 否则 buildctl 会把它拆成多个 name 键，只有最后一个生效。
	args = append(args, "--output", `type=image,"name=`+strings.Join(names, ",")+`",push=true`)
	args = append(args, "--metadata-file", metaFile, "--progress", "plain")
	return args
}

func writeDockerConfig(ws string, task *Task) (string, error) {
	dir := filepath.Join(ws, "docker-config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	auth := base64.StdEncoding.EncodeToString([]byte(task.Username + ":" + task.Password))
	cfg := map[string]any{
		"auths": map[string]any{
			task.Registry: map[string]string{
				"username": task.Username,
				"password": task.Password,
				"auth":     auth,
			},
		},
	}
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

func writeSecretFiles(ws string, secrets map[string]string) ([]string, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	dir := filepath.Join(ws, "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(secrets))
	for id := range secrets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	args := make([]string, 0, len(ids))
	for _, id := range ids {
		path := filepath.Join(dir, id)
		if err := os.WriteFile(path, []byte(secrets[id]), 0o600); err != nil {
			return nil, err
		}
		args = append(args, "id="+id+",src="+path)
	}
	return args, nil
}

func readMetadataDigest(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ""
	}
	if v, ok := meta["containerimage.digest"].(string); ok {
		return v
	}
	return ""
}

func valuesOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// proxyBuildArgs 把构建代理注入每个 RUN 步骤（npm/pip/go 等依赖下载），
// 与 registry mirror 互补：镜像层就近拉取，构建期外网请求走代理。
// 优先用 FAST_CICD_BUILD_PROXY_*，未配置时回退到 Runner 继承的 HTTP(S)_PROXY。
func (c Config) proxyBuildArgs(registry string) []string {
	httpProxy := firstNonEmpty(c.BuildProxyHTTP, os.Getenv("HTTP_PROXY"), os.Getenv("http_proxy"))
	httpsProxy := firstNonEmpty(c.BuildProxyHTTPS, os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy"))
	allProxy := firstNonEmpty(c.BuildProxyAll, os.Getenv("ALL_PROXY"), os.Getenv("all_proxy"))
	if httpProxy == "" && httpsProxy == "" && allProxy == "" {
		return nil
	}
	noProxy := c.BuildProxyNoProxy
	if noProxy == "" {
		noProxy = firstNonEmpty(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))
	}
	out := make([]string, 0, 6)
	add := func(key, value string) {
		if value != "" {
			out = append(out, key+"="+value)
		}
	}
	add("HTTP_PROXY", httpProxy)
	add("http_proxy", httpProxy)
	add("HTTPS_PROXY", httpsProxy)
	add("https_proxy", httpsProxy)
	add("ALL_PROXY", allProxy)
	add("all_proxy", allProxy)
	merged := mergeNoProxy(noProxy, registry)
	// 语言就近源都是国内直连更快的镜像站，不能被通用代理二次转发或拦截。
	for _, mirror := range []string{c.BuildMirrorNPM, c.BuildMirrorPIP, c.BuildMirrorGO} {
		for _, host := range mirrorHosts(mirror) {
			merged = mergeNoProxy(merged, host)
		}
	}
	add("NO_PROXY", merged)
	add("no_proxy", merged)
	return out
}

// mirrorHosts 从镜像源配置提取主机名；GOPROXY 允许逗号分隔的多个地址（含 direct）。
func mirrorHosts(raw string) []string {
	var hosts []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" || item == "direct" || item == "off" {
			continue
		}
		if !strings.Contains(item, "://") {
			item = "https://" + item
		}
		u, err := url.Parse(item)
		if err != nil || u.Hostname() == "" {
			continue
		}
		hosts = append(hosts, u.Hostname())
	}
	return hosts
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// buildExtras 汇总单个 target 的注入参数：构建代理、语言就近源、registry 缓存。
func (a *Agent) buildExtras(task *Task, target TaskTarget) buildExtras {
	extras := buildExtras{buildArgs: a.cfg.proxyBuildArgs(task.Registry)}
	extras.buildArgs = append(extras.buildArgs, a.cfg.mirrorBuildArgs(task.BuildArgs)...)
	extras.args = a.cfg.cacheArgs(task.Registry, target.Repository)
	return extras
}

// mirrorBuildArgs 注入语言生态就近源；项目显式配置同名 build-arg 时以项目为准。
func (c Config) mirrorBuildArgs(project map[string]string) []string {
	pairs := [][2]string{
		{"NPM_CONFIG_REGISTRY", c.BuildMirrorNPM},
		{"PIP_INDEX_URL", c.BuildMirrorPIP},
		{"GOPROXY", c.BuildMirrorGO},
	}
	out := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if pair[1] == "" {
			continue
		}
		if _, ok := project[pair[0]]; ok {
			continue
		}
		out = append(out, pair[0]+"="+pair[1])
	}
	return out
}

// cacheArgs 把层缓存导入/导出到镜像仓库，没有 PVC 的冷 Pod 也能复用缓存。
func (c Config) cacheArgs(registry, repository string) []string {
	if !c.RegistryCache {
		return nil
	}
	mode := c.CacheMode
	if mode == "" {
		mode = "max"
	}
	ref := strings.TrimSuffix(registry, "/") + "/" + strings.Trim(repository, "/") + ":buildcache"
	return []string{
		"--import-cache", "type=registry,ref=" + ref,
		"--export-cache", "type=registry,ref=" + ref + ",mode=" + mode,
	}
}

func mergeNoProxy(current, host string) string {
	parts := []string{}
	for _, p := range strings.Split(current, ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	for _, p := range parts {
		if p == host || p == "*" {
			return strings.Join(parts, ",")
		}
	}
	parts = append(parts, host)
	return strings.Join(parts, ",")
}

func buildkitConfigTOML(mirrors map[string][]string) string {
	var b strings.Builder
	b.WriteString("[worker.oci]\n  enabled = true\n")
	hosts := make([]string, 0, len(mirrors))
	for host := range mirrors {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	for _, host := range hosts {
		list := mirrors[host]
		if len(list) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n[registry.%q]\n  mirrors = [", host)
		for i, m := range list {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%q", m)
		}
		b.WriteString("]\n")
	}
	return b.String()
}

// logSink 缓冲并批量上报构建日志，同时保留错误分类所需的尾部。
type logSink struct {
	agent   *Agent
	buildID string
	red     *Redactor
	mu      sync.Mutex
	buf     []string
	tail    []string
	stop    chan struct{}
	done    chan struct{}
}

func newLogSink(a *Agent, buildID string, red *Redactor) *logSink {
	s := &logSink{
		agent:   a,
		buildID: buildID,
		red:     red,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go s.loop()
	return s
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range strings.Split(string(p), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		line = s.red.Redact(line)
		s.buf = append(s.buf, line)
		s.tail = append(s.tail, line)
		if len(s.tail) > 300 {
			s.tail = s.tail[len(s.tail)-300:]
		}
		if len(s.buf) >= 100 {
			s.flushLocked()
		}
	}
	return len(p), nil
}

func (s *logSink) Add(line string) {
	_, _ = s.Write([]byte(line + "\n"))
}

func (s *logSink) loop() {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.mu.Lock()
			s.flushLocked()
			s.mu.Unlock()
		case <-s.stop:
			s.mu.Lock()
			s.flushLocked()
			s.mu.Unlock()
			close(s.done)
			return
		}
	}
}

func (s *logSink) flushLocked() {
	if len(s.buf) == 0 {
		return
	}
	lines := append([]string(nil), s.buf...)
	s.buf = s.buf[:0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := s.agent.postJSON(ctx, "/internal/v1/builds/"+s.buildID+"/logs", map[string]any{"lines": lines})
	if err != nil {
		s.agent.log.Warn("send build logs failed", "build_id", s.buildID, "error", err)
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func (s *logSink) Close() {
	close(s.stop)
	<-s.done
}

func (s *logSink) Tail() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tail...)
}
