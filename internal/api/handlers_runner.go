// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const imagePullSecretName = "fast-cicd-registry"

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type registryCredential struct {
	Registry string `json:"registry"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func parseRegistryCredential(raw []byte) (registryCredential, error) {
	var p registryCredential
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, errors.New("registry 凭证不是合法 JSON")
	}
	p.Registry = strings.TrimSpace(p.Registry)
	p.Registry = strings.TrimPrefix(p.Registry, "https://")
	p.Registry = strings.TrimPrefix(p.Registry, "http://")
	p.Registry = strings.TrimRight(p.Registry, "/")
	if len(strings.Split(p.Registry, "/")) > 1 {
		return p, errors.New("registry 只填写主机名[:端口]，不要包含仓库路径")
	}
	if p.Registry == "" || p.Username == "" || p.Password == "" {
		return p, errors.New("registry 凭证需要 registry、username、password")
	}
	return p, nil
}

type runnerTarget struct {
	DockerfilePath string   `json:"dockerfile_path"`
	Repository     string   `json:"repository"`
	Tags           []string `json:"tags"`
}

type runnerTask struct {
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
	Targets        []runnerTarget    `json:"targets,omitempty"`
	Username       string            `json:"username"`
	Password       string            `json:"password"`
	BuildArgs      map[string]string `json:"build_args,omitempty"`
	Secrets        map[string]string `json:"secrets,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds"`
}

func shortSHA(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func buildTags(ref, commit string) []string {
	branch := slugify(strings.ReplaceAll(ref, "/", "-"))
	if len(branch) > 40 {
		branch = branch[:40]
	}
	short := shortSHA(commit)
	tags := []string{branch + "-" + short}
	if short != "" && short != tags[0] {
		tags = append(tags, short)
	}
	return tags
}

func (s *Server) handleRunnerClaim(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RunnerID string `json:"runner_id"`
		Version  string `json:"version"`
		Hostname string `json:"hostname"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	runnerID, ok := resolveRunnerID(w, r, req.RunnerID)
	if !ok {
		return
	}
	if runnerID == "" {
		runnerID = "runner"
	}
	if len(runnerID) > 128 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "runner_id 不能超过 128 个字符")
		return
	}
	runner, err := s.store.UpsertRunnerHeartbeat(r.Context(), runnerID, cleanRunnerMeta(req.Version, 64), cleanRunnerMeta(req.Hostname, 255), s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// 排空（draining）只阻止领取新任务；正在执行的构建继续由原 Runner 心跳完成。
	if runner.Draining {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	build, claimed, err := s.store.ClaimBuild(r.Context(), runnerID, s.runnerLease)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !claimed {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.transition(r, build.SpaceID, "build", build.ID, model.BuildQueued, model.BuildBuilding)
	s.audit(r, &build.SpaceID, "build.claim", "build", build.ID.String(), "SUCCESS")

	task, err := s.runnerTask(r.Context(), build)
	if err != nil {
		s.failClaimedBuild(r.Context(), build, "TASK_PREPARE_FAILED", err.Error())
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) runnerTask(ctx context.Context, build model.Build) (*runnerTask, error) {
	var cfg model.BuildConfig
	if err := json.Unmarshal(build.ConfigJSON, &cfg); err != nil {
		return nil, errors.New("构建配置损坏")
	}
	if cfg.SourceKind != model.SourceDemo {
		if _, _, err := s.credentialPayload(ctx, build.SpaceID, cfg.SourceCredentialID, sourceUse(cfg.SourceKind), nil); err != nil {
			return nil, fmt.Errorf("源码凭证不可用: %w", err)
		}
	}
	_, regRaw, err := s.credentialPayload(ctx, build.SpaceID, cfg.RegistryCredentialID, "registry_push", nil)
	if err != nil {
		return nil, fmt.Errorf("镜像仓库凭证不可用: %w", err)
	}
	reg, err := parseRegistryCredential(regRaw)
	if err != nil {
		return nil, err
	}

	secrets := map[string]string{}
	for _, ref := range cfg.Secrets {
		cred, raw, err := s.credentialPayload(ctx, build.SpaceID, ref.CredentialID, "build_secret", nil)
		if err != nil {
			return nil, fmt.Errorf("构建 secret %s 不可用: %w", ref.ID, err)
		}
		if cred.Type != model.CredentialBuildSecret {
			return nil, fmt.Errorf("构建 secret %s 类型不正确", ref.ID)
		}
		var payload struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil || payload.Value == "" {
			return nil, fmt.Errorf("构建 secret %s 内容非法", ref.ID)
		}
		secrets[ref.ID] = payload.Value
	}

	buildCfgTargets := cfg.Targets
	if len(buildCfgTargets) == 0 {
		buildCfgTargets = []model.BuildTarget{{
			DockerfilePath:  cfg.DockerfilePath,
			ImageRepository: cfg.ImageRepository,
		}}
	}
	fallbackRepo := ""
	resolveRepo := func(raw string) (string, error) {
		repository := strings.Trim(strings.TrimSpace(raw), "/")
		repository = strings.TrimPrefix(repository, reg.Registry+"/")
		if repository != "" {
			return repository, nil
		}
		if fallbackRepo != "" {
			return fallbackRepo, nil
		}
		project, err := s.store.GetProject(ctx, build.SpaceID, build.ProjectID)
		if err != nil {
			return "", err
		}
		space, err := s.store.GetSpace(ctx, build.SpaceID)
		if err != nil {
			return "", err
		}
		fallbackRepo = space.Slug + "/" + slugify(project.Name)
		return fallbackRepo, nil
	}
	tags := buildTags(build.Ref, build.CommitSHA)
	if len(cfg.Tags) > 0 {
		tags = append([]string(nil), cfg.Tags...)
	}
	targets := make([]runnerTarget, 0, len(buildCfgTargets))
	for _, t := range buildCfgTargets {
		repository, err := resolveRepo(t.ImageRepository)
		if err != nil {
			return nil, err
		}
		dockerfilePath := strings.TrimSpace(t.DockerfilePath)
		if dockerfilePath == "" {
			dockerfilePath = cfg.DockerfilePath
		}
		targets = append(targets, runnerTarget{
			DockerfilePath: dockerfilePath,
			Repository:     repository,
			Tags:           tags,
		})
	}
	first := targets[0]
	return &runnerTask{
		BuildID:        build.ID.String(),
		ProjectID:      build.ProjectID.String(),
		SourceKind:     cfg.SourceKind,
		StripTopLevel:  cfg.SourceKind != model.SourceSSH,
		Ref:            build.Ref,
		CommitSHA:      build.CommitSHA,
		DockerfilePath: first.DockerfilePath,
		SnapshotURL:    "/internal/v1/builds/" + build.ID.String() + "/snapshot",
		Registry:       reg.Registry,
		Repository:     first.Repository,
		Tags:           first.Tags,
		Targets:        targets,
		Username:       reg.Username,
		Password:       reg.Password,
		BuildArgs:      cfg.BuildArgs,
		Secrets:        secrets,
		TimeoutSeconds: cfg.TimeoutSeconds,
	}, nil
}

func (s *Server) failClaimedBuild(ctx context.Context, build model.Build, code, detail string) {
	if len(detail) > 4000 {
		detail = detail[:4000]
	}
	updated, err := s.store.UpdateBuildStatus(ctx, build.ID, build.Status, model.BuildFailed, code, detail, true)
	if err != nil {
		s.log.Error("mark build failed", "build_id", build.ID, "error", err)
		return
	}
	s.recordTransition(ctx, build.SpaceID, build, build.Status, updated.Status)
}

func (s *Server) recordTransition(ctx context.Context, spaceID uuid.UUID, build model.Build, from, to string) {
	err := s.store.InsertStateTransition(ctx, model.StateTransition{
		SpaceID:      &spaceID,
		ResourceType: "build",
		ResourceID:   build.ID,
		FromState:    from,
		ToState:      to,
	})
	if err != nil {
		s.log.Error("write build transition failed", "build_id", build.ID, "error", err)
	}
}

func (s *Server) handleRunnerSnapshot(w http.ResponseWriter, r *http.Request) {
	bid, err := uuid.Parse(chiURLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	build, err := s.store.GetBuild(r.Context(), bid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if build.Status != model.BuildBuilding {
		writeError(w, r, http.StatusConflict, CodeValidation, "构建不在 BUILDING 状态")
		return
	}
	var cfg model.BuildConfig
	if err := json.Unmarshal(build.ConfigJSON, &cfg); err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "构建配置损坏")
		return
	}
	var plaintext []byte
	if cfg.SourceKind != model.SourceDemo {
		_, plaintext, err = s.credentialPayload(r.Context(), build.SpaceID, cfg.SourceCredentialID, sourceUse(cfg.SourceKind), nil)
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
	}
	provider, err := s.newSourceProvider(r.Context(), source.Config{
		Kind:       cfg.SourceKind,
		Endpoint:   cfg.Endpoint,
		RepoRef:    cfg.RepoRef,
		Path:       cfg.Path,
		Credential: plaintext,
	})
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	defer provider.Close()

	body, err := provider.OpenSnapshot(r.Context(), cfg.CommitSHA)
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Snapshot-Commit", cfg.CommitSHA)
	w.WriteHeader(http.StatusOK)
	hasher := sha256.New()
	limit := s.maxSnapshot
	n, copyErr := io.Copy(io.MultiWriter(w, hasher), io.LimitReader(body, limit+1))
	if n > limit {
		s.failClaimedBuild(r.Context(), build, model.ErrArchiveTooLarge,
			fmt.Sprintf("快照超过上限 %d 字节", limit))
		return
	}
	if copyErr != nil {
		s.failClaimedBuild(r.Context(), build, model.ErrSnapshotFailed, "快照传输失败: "+copyErr.Error())
		return
	}
	if err := s.store.UpdateBuildSnapshot(r.Context(), build.ID, hex.EncodeToString(hasher.Sum(nil)), n); err != nil {
		s.log.Error("update snapshot meta failed", "build_id", build.ID, "error", err)
	}
}

func chiURLParam(r *http.Request, name string) string {
	return chi.URLParam(r, name)
}
func (s *Server) handleRunnerLogs(w http.ResponseWriter, r *http.Request) {
	bid, err := uuid.Parse(chiURLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req struct {
		Lines []string `json:"lines"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Lines) > 200 {
		req.Lines = req.Lines[len(req.Lines)-200:]
	}
	for i, line := range req.Lines {
		line = strings.ReplaceAll(line, "\x00", "")
		if len(line) > 8192 {
			line = line[:8192]
		}
		req.Lines[i] = line
	}
	if err := s.store.AppendBuildLogs(r.Context(), bid, req.Lines); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunnerStage(w http.ResponseWriter, r *http.Request) {
	bid, err := uuid.Parse(chiURLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Status != model.BuildBuilding && req.Status != model.BuildPushing {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "stage 只能是 BUILDING 或 PUSHING")
		return
	}
	build, err := s.store.GetBuild(r.Context(), bid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if build.Status == req.Status || isTerminalBuild(build.Status) {
		writeJSON(w, http.StatusOK, build)
		return
	}
	updated, err := s.store.UpdateBuildStage(r.Context(), bid, build.Status, req.Status)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusOK, build)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.recordTransition(r.Context(), build.SpaceID, build, build.Status, updated.Status)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleRunnerHeartbeat(w http.ResponseWriter, r *http.Request) {
	bid, err := uuid.Parse(chiURLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req struct {
		RunnerID string `json:"runner_id"`
		Version  string `json:"version"`
		Hostname string `json:"hostname"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	runnerID, ok := resolveRunnerID(w, r, req.RunnerID)
	if !ok {
		return
	}
	req.RunnerID = runnerID
	if strings.TrimSpace(req.RunnerID) != "" {
		if _, err := s.store.UpsertRunnerHeartbeat(r.Context(), strings.TrimSpace(req.RunnerID), cleanRunnerMeta(req.Version, 64), cleanRunnerMeta(req.Hostname, 255), s.now()); err != nil && s.log != nil {
			s.log.Warn("runner heartbeat update failed", "runner_id", req.RunnerID, "error", err)
		}
	}
	cancel, err := s.store.HeartbeatBuild(r.Context(), bid, req.RunnerID, s.runnerLease)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// 租约已过期并被回收/改派：要求旧 Runner 停止，避免继续占用构建槽位。
			writeJSON(w, http.StatusOK, map[string]bool{"cancel_requested": true})
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancel_requested": cancel})
}

type runnerArtifact struct {
	Digest         string          `json:"digest"`
	Size           int64           `json:"size"`
	Tags           []string        `json:"tags"`
	Registry       string          `json:"registry"`
	Repository     string          `json:"repository"`
	DockerfilePath string          `json:"dockerfile_path"`
	SBOMFormat     string          `json:"sbom_format,omitempty"`
	SBOM           json.RawMessage `json:"sbom,omitempty"`
}

type runnerResult struct {
	RunnerID    string           `json:"runner_id"`
	Status      string           `json:"status"`
	ErrorCode   string           `json:"error_code"`
	ErrorDetail string           `json:"error_detail"`
	Digest      string           `json:"digest"`
	Size        int64            `json:"size"`
	Tags        []string         `json:"tags"`
	Registry    string           `json:"registry"`
	Repository  string           `json:"repository"`
	SBOMFormat  string           `json:"sbom_format,omitempty"`
	SBOM        json.RawMessage  `json:"sbom,omitempty"`
	Artifacts   []runnerArtifact `json:"artifacts,omitempty"`
}

var allowedBuildErrors = map[string]bool{
	model.ErrDockerfileSyntax:       true,
	model.ErrBaseImagePull:          true,
	model.ErrProxyUnreachable:       true,
	model.ErrRegistryAuth:           true,
	model.ErrRegistryUnreachable:    true,
	model.ErrRegistryDigestMismatch: true,
	model.ErrRegistryQuota:          true,
	model.ErrBuildTimeout:           true,
	model.ErrDiskFull:               true,
	model.ErrBuildFailed:            true,
	model.ErrCanceled:               true,
	model.ErrSnapshotFailed:         true,
	model.ErrArchiveTooLarge:        true,
	model.ErrSourceAuth:             true,
	model.ErrSourcePath:             true,
	model.ErrSourceUnreachable:      true,
	model.ErrHostKeyMismatch:        true,
	model.ErrNoDockerfile:           true,
}

func (s *Server) handleRunnerResult(w http.ResponseWriter, r *http.Request) {
	bid, err := uuid.Parse(chiURLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req runnerResult
	if !decodeJSON(w, r, &req) {
		return
	}
	runnerID, ok := resolveRunnerID(w, r, req.RunnerID)
	if !ok {
		return
	}
	req.RunnerID = runnerID
	build, err := s.store.GetBuild(r.Context(), bid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if strings.TrimSpace(req.RunnerID) != "" {
		if _, err := s.store.UpsertRunnerHeartbeat(r.Context(), strings.TrimSpace(req.RunnerID), "", "", s.now()); err != nil && s.log != nil {
			s.log.Warn("runner heartbeat update failed", "runner_id", req.RunnerID, "error", err)
		}
	}
	if isTerminalBuild(build.Status) {
		writeJSON(w, http.StatusOK, build)
		return
	}
	// 租约过期后构建可能已回到队列等待重领（claim_count>0）；旧 Runner 的迟到结果必须忽略。
	if build.Status == model.BuildQueued && build.ClaimCount > 0 && strings.TrimSpace(req.RunnerID) != "" {
		writeError(w, r, http.StatusConflict, "BUILD_LEASE_LOST", "构建已回到队列，旧 Runner 结果被忽略")
		return
	}
	// 租约过期后构建可能已被其他 Runner 重领；旧 Runner 的结果不能覆盖新执行。
	if req.RunnerID != "" && build.RunnerID != "" && req.RunnerID != build.RunnerID {
		writeError(w, r, http.StatusConflict, "BUILD_LEASE_LOST", "构建租约已失效，结果被忽略")
		return
	}

	if req.Status == model.BuildSucceeded {
		items := req.Artifacts
		if len(items) == 0 {
			items = []runnerArtifact{{
				Digest:     req.Digest,
				Size:       req.Size,
				Tags:       req.Tags,
				Registry:   req.Registry,
				Repository: req.Repository,
				SBOMFormat: req.SBOMFormat,
				SBOM:       req.SBOM,
			}}
		}
		var cfg model.BuildConfig
		_ = json.Unmarshal(build.ConfigJSON, &cfg)
		pending := make([]model.ImageArtifact, 0, len(items))
		for i, item := range items {
			if !digestPattern.MatchString(item.Digest) {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "digest 必须是 sha256:<64 hex>")
				return
			}
			registry := strings.TrimPrefix(strings.TrimPrefix(item.Registry, "https://"), "http://")
			registry = strings.TrimRight(registry, "/")
			rawRepo := item.Repository
			if rawRepo == "" {
				rawRepo = req.Repository
			}
			repository := strings.Trim(rawRepo, "/")
			repository = strings.TrimPrefix(repository, registry+"/")
			if registry == "" || repository == "" || len(item.Tags) == 0 {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "registry/repository/tags 不能为空")
				return
			}
			dockerfilePath := strings.TrimSpace(item.DockerfilePath)
			if dockerfilePath == "" {
				if i < len(cfg.Targets) && cfg.Targets[i].DockerfilePath != "" {
					dockerfilePath = cfg.Targets[i].DockerfilePath
				} else {
					dockerfilePath = cfg.DockerfilePath
				}
			}
			if safe, ok := safeDockerfilePath(dockerfilePath); ok {
				dockerfilePath = safe
			} else {
				dockerfilePath = ""
			}
			sbomJSON, sbomFormat, sbomDigest, sbomCount, err := validateArtifactSBOM(item.SBOMFormat, item.SBOM)
			if err != nil {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "SBOM 校验失败："+err.Error())
				return
			}
			pending = append(pending, model.ImageArtifact{
				BuildID:            build.ID,
				Registry:           registry,
				Repository:         repository,
				Tag:                item.Tags[0],
				Tags:               item.Tags,
				DockerfilePath:     dockerfilePath,
				Digest:             item.Digest,
				Size:               item.Size,
				SBOMFormat:         sbomFormat,
				SBOMDigest:         sbomDigest,
				SBOMJSON:           json.RawMessage(sbomJSON),
				SBOMComponentCount: sbomCount,
			})
		}
		artifacts := make([]model.ImageArtifact, 0, len(pending))
		for _, artifact := range pending {
			out, err := s.store.InsertImageArtifact(r.Context(), artifact)
			if err != nil {
				s.writeStoreError(w, r, err)
				return
			}
			if err := s.signArtifactAttestation(&out, build, s.now()); err != nil {
				s.log.Error("sign artifact attestation failed", "build_id", build.ID, "artifact_id", out.ID, "error", err)
				writeError(w, r, http.StatusInternalServerError, CodeInternal, "生成产物签名失败")
				return
			}
			out, err = s.store.UpdateImageArtifactAttestation(r.Context(), out)
			if err != nil {
				s.writeStoreError(w, r, err)
				return
			}
			artifacts = append(artifacts, out)
		}
		updated, err := s.store.UpdateBuildStatus(r.Context(), bid, build.Status, model.BuildSucceeded, "", "", true)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		s.recordTransition(r.Context(), build.SpaceID, build, build.Status, updated.Status)
		s.auditAs(r, nil, &build.SpaceID, "build.finish", "build", build.ID.String(), "SUCCESS")
		// 构建成功后按项目配置自动发布（默认关闭）；PR/MR 预览构建走独立部署路径。
		s.maybeAutoDeploy(r.Context(), updated, artifacts)
		s.maybeDeployPreview(r.Context(), updated, artifacts)
		// 构建结果通知：订阅了 build.succeeded 的渠道异步收到推送。
		s.notifyBuildResult(r.Context(), updated, artifacts)

		first := artifacts[0]
		secretResult := req
		secretResult.Registry = first.Registry
		secretResult.Repository = first.Repository
		secretResult.Tags = first.Tags
		warning := s.ensureImagePullSecret(r.Context(), build, secretResult)
		resp := map[string]any{"build": updated, "artifact": first, "artifacts": artifacts}
		if warning != "" {
			resp["warning"] = warning
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	final := model.BuildFailed
	if req.Status == model.BuildTimeout {
		final = model.BuildTimeout
	}
	code := strings.TrimSpace(req.ErrorCode)
	if !allowedBuildErrors[code] {
		code = model.ErrBuildFailed
	}
	detail := req.ErrorDetail
	if len(detail) > 16000 {
		detail = detail[len(detail)-16000:]
	}
	updated, err := s.store.UpdateBuildStatus(r.Context(), bid, build.Status, final, code, detail, true)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.recordTransition(r.Context(), build.SpaceID, build, build.Status, updated.Status)
	s.auditAs(r, nil, &build.SpaceID, "build.finish", "build", build.ID.String(), "FAILURE")
	s.notifyBuildResult(r.Context(), updated, nil)
	writeJSON(w, http.StatusOK, updated)
}

// ensureImagePullSecret 在目标 namespace 维护 Harbor robot 账号 Secret；失败不改变构建结果。
func (s *Server) ensureImagePullSecret(ctx context.Context, build model.Build, req runnerResult) string {
	var cfg model.BuildConfig
	if err := json.Unmarshal(build.ConfigJSON, &cfg); err != nil {
		return "构建配置损坏，未同步 imagePullSecret"
	}
	project, err := s.store.GetProject(ctx, build.SpaceID, build.ProjectID)
	if err != nil || project.TargetID == nil {
		return ""
	}
	target, err := s.store.GetTarget(ctx, build.SpaceID, *project.TargetID)
	if err != nil {
		return "target 不可用，未同步 imagePullSecret"
	}
	cred, targetRaw, err := s.credentialPayload(ctx, build.SpaceID, target.CredentialID, "kube_deploy", nil)
	_ = cred
	if err != nil {
		return "target 凭证不可用，未同步 imagePullSecret"
	}
	payload, err := kube.ParseAuthPayload(targetRaw)
	if err != nil {
		return "target 凭证解析失败，未同步 imagePullSecret"
	}
	_, regRaw, err := s.credentialPayload(ctx, build.SpaceID, cfg.RegistryCredentialID, "registry_push", nil)
	if err != nil {
		return "镜像仓库凭证不可用，未同步 imagePullSecret"
	}
	reg, err := parseRegistryCredential(regRaw)
	if err != nil {
		return "镜像仓库凭证解析失败，未同步 imagePullSecret"
	}
	if err := kube.EnsureImagePullSecret(ctx, payload, target.Namespace, imagePullSecretName,
		req.Registry, reg.Username, reg.Password); err != nil {
		s.log.Warn("ensure imagePullSecret failed", "build_id", build.ID, "error", err)
		return "构建成功，但 imagePullSecret 同步失败: " + err.Error()
	}
	return ""
}
