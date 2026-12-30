// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/ai"
	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	aiFieldConfidence   = 0.65
	aiHostConfidence    = 0.55
	specPromptVersion   = "v2"
	maxSpecErrorDetails = 10
)

type generateSpecRequest struct {
	BuildID     string `json:"build_id"`
	ArtifactID  string `json:"artifact_id"`
	AIProvider  string `json:"ai_provider"`
	IngressHost string `json:"ingress_host"`
	// Environment 选择项目已配置的部署环境；为空时保持旧行为，使用项目绑定 target。
	Environment string `json:"environment"`
	// SyncCluster 控制是否读取目标集群中当前已部署的资源；nil 表示默认开启。
	SyncCluster *bool `json:"sync_cluster"`
}

type patchSpecRequest struct {
	AppSpec json.RawMessage `json:"app_spec"`
	Note    string          `json:"note"`
}

type confirmSpecRequest struct {
	TargetID    string `json:"target_id"`
	Namespace   string `json:"namespace"`
	IngressHost string `json:"ingress_host"`
}

// specGeneration 是一次 AppSpec 生成的结果；手动生成与自动发布共用。
type specGeneration struct {
	Spec          model.DeploymentSpec
	Validation    appspec.ValidationResult
	Evidence      appspec.Evidence
	AdoptedFields []string
	IngressClass  string
}

func (s *Server) handleGenerateSpec(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	var req generateSpecRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	build, artifact, err := s.resolveSpecBuild(r.Context(), project, req.BuildID, req.ArtifactID)
	if err != nil {
		s.writeSpecError(w, r, err)
		return
	}
	target, hasTarget, environment, err := s.resolveProjectTarget(r.Context(), project, req.Environment)
	if err != nil {
		if errors.Is(err, errEnvironmentNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "环境不存在或绑定的 target 已删除")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if token := agentTokenFrom(r.Context()); token != nil && !tokenAllowsEnv(token, environment) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	sc, err := s.store.GetSourceConnection(r.Context(), project.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	files, err := s.readSpecEvidence(r.Context(), project, sc, build, userFrom(r.Context()))
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	live := s.readLiveStateForSpec(r.Context(), project, target, hasTarget, req.SyncCluster)
	gen, err := s.generateSpec(r.Context(), project, build, artifact, files, target, hasTarget,
		req.IngressHost, req.AIProvider, environment, s.accountID(r.Context()), live)
	if err != nil {
		s.writeSpecError(w, r, err)
		return
	}
	s.transition(r, sid, "deployment_spec", gen.Spec.ID, "", gen.Spec.Status)
	s.audit(r, &sid, "spec.generate", "deployment_spec", gen.Spec.ID.String(), "SUCCESS")

	aiMode := "rules"
	if gen.Evidence.AIUsed || len(gen.AdoptedFields) > 0 {
		aiMode = "ai"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"spec":         maskDeploymentSpec(gen.Spec),
		"validation":   gen.Validation,
		"evidence":     gen.Evidence,
		"fill_rate":    gen.Validation.FillRate,
		"cluster_sync": gen.Evidence.ClusterSync,
		"environment":  environment,
		"ai": map[string]any{
			"mode":           aiMode,
			"provider":       gen.Evidence.Provider,
			"model":          gen.Evidence.Model,
			"configured":     gen.Evidence.Provider != "rules-only" && gen.Evidence.Provider != "",
			"used":           gen.Evidence.AIUsed,
			"fallback":       gen.Evidence.AIFallback,
			"adopted_fields": gen.AdoptedFields,
		},
		"build":         map[string]any{"id": build.ID, "commit_sha": build.CommitSHA},
		"artifact":      artifact,
		"ingress_class": gen.IngressClass,
	})
}

// readLiveStateForSpec 读取集群中当前部署状态作为 AppSpec 生成证据。
// 任何集群访问失败都降级为 warning，不影响规则生成。
func (s *Server) readLiveStateForSpec(ctx context.Context, project model.Project, target model.Target, hasTarget bool, syncEnabled *bool) *appspec.LiveState {
	if !hasTarget || (syncEnabled != nil && !*syncEnabled) {
		return nil
	}
	live := &appspec.LiveState{Namespace: target.Namespace, AppName: projectAppName(project)}
	if s.deployDryRun {
		live.Warnings = append(live.Warnings, "dry-run：未读取集群当前部署")
		return live
	}
	cluster, err := s.clusterForDeployment(ctx, target)
	if err != nil {
		live.Warnings = append(live.Warnings, "读取集群当前部署失败："+clusterReadErrorMessage(err))
		return live
	}
	readCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	state, err := cluster.ReadLive(readCtx, target.Namespace, projectAppName(project))
	if err != nil {
		live.Warnings = append(live.Warnings, "读取集群当前部署失败："+clusterReadErrorMessage(err))
		return live
	}
	state.Namespace = target.Namespace
	if state.AppName == "" {
		state.AppName = projectAppName(project)
	}
	return &state
}

func clusterReadErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := err.(*deploy.Error); ok {
		return de.Message + "（" + de.Code + "）"
	}
	if ke := kube.AsError(err); ke != nil && ke.Message != "" {
		return ke.Message + "（" + ke.Code + "）"
	}
	return err.Error()
}

// generateSpec 依据构建、镜像产物与仓库文件生成并保存 AppSpec（规则 + AI 补全 + 语义校验）。
// 手动生成与「构建成功后自动发布」共用同一实现，保证两条路径产出的 spec 一致。
// actor 为 uuid.Nil 表示系统触发（无登录用户）。
func (s *Server) generateSpec(ctx context.Context, project model.Project, build model.Build, artifact model.ImageArtifact,
	files map[string][]byte, target model.Target, hasTarget bool, ingressHost, aiChoice, environment string, actor uuid.UUID, live *appspec.LiveState) (specGeneration, error) {
	baseDomain := ""
	namespace := ""
	quota := map[string]string{}
	ingressClass := ""
	if hasTarget {
		baseDomain = target.BaseDomain
		namespace = target.Namespace
		ingressClass = target.IngressClass
		quota = normalizeQuota(target.QuotaSnapshot)
	}
	dockerfilePath := project.DockerfilePath
	if artifact.DockerfilePath != "" {
		dockerfilePath = artifact.DockerfilePath
	}
	facts := appspec.ExtractFacts(files, appspec.Options{
		DockerfilePath:  dockerfilePath,
		AppName:         projectAppName(project),
		BaseDomain:      baseDomain,
		TargetNamespace: namespace,
		Quota:           quota,
		ImageRepository: artifactImageRef(artifact),
		ImageDigest:     artifact.Digest,
		ImageArtifactID: artifact.ID.String(),
	})
	if host := strings.TrimSpace(ingressHost); host != "" {
		facts.ManifestIngress = &appspec.Ingress{Enabled: true, Host: host, Path: "/", PathType: "Prefix", TLS: true}
	}
	baseline := appspec.BuildBaselineWithLive(facts, live)
	spec := baseline.Spec
	evidence := baseline.Evidence
	evidence.PromptVersion = specPromptVersion

	provider, aiTimeout, providerErr := s.selectAIProvider(ctx, aiChoice)
	fallback := false
	adopted := []string{}
	switch {
	case providerErr != nil:
		fallback = true
		evidence.Warnings = append(evidence.Warnings, providerErr.Error())
		evidence.Provider = "rules-only"
	case provider == nil:
		evidence.Provider = "rules-only"
		evidence.Warnings = append(evidence.Warnings, "AI 补全未启用或未配置，仅使用内置规则生成（可在 设置 → 系统配置 → AI 配置）")
	default:
		evidence.Provider = provider.Name()
		evidence.Model = provider.Model()
		missing := ai.MissingFields(spec, evidence)
		if len(missing) > 0 {
			aiCtx, cancel := context.WithTimeout(ctx, aiTimeout)
			resp, aiErr := provider.Complete(aiCtx, ai.Request{Facts: facts, Skeleton: spec, Missing: missing})
			cancel()
			if aiErr != nil {
				fallback = true
				e := ai.AsError(aiErr)
				evidence.Warnings = append(evidence.Warnings, "AI 不可用（"+e.Code+"），已降级为规则结果")
				evidence.Provider = "rules-only"
				evidence.Model = ""
				s.log.Warn("ai completion failed", "code", e.Code, "provider", provider.Name())
			} else {
				evidence.AIUsed = true
				adopted = appspec.MergeAIFields(&spec, &evidence, resp.AppSpec, resp.Provider, resp.Model, aiFieldConfidence)
				if spec.Ingress.Enabled {
					if meta, ok := evidence.Get("ingress.host"); ok && meta.Origin == appspec.OriginAI {
						meta.Confidence = aiHostConfidence
						evidence.Set("ingress.host", meta)
					}
				}
			}
		}
	}
	evidence.AIFallback = fallback
	evidence.FillRate = appspec.FillRate(spec, evidence)
	spec.SchemaVersion = appspec.SchemaVersion
	// 应用名由项目决定，AI 与用户都不能改写；部署与回滚按项目归属同一工作负载。
	spec.App.Name = projectAppName(project)
	if strings.HasPrefix(environment, "preview-pr-") {
		applyPreviewOverrides(project, &spec)
	}

	allowedDigests, err := s.projectDigests(ctx, project.ID, artifact)
	if err != nil {
		return specGeneration{}, err
	}
	existingHosts, err := s.existingHosts(ctx, project, target, hasTarget)
	if err != nil {
		return specGeneration{}, err
	}
	rawSpec, _ := json.Marshal(spec)
	validation := appspec.Validate(appspec.ValidationInput{
		Spec:           spec,
		Evidence:       evidence,
		AllowedDigests: allowedDigests,
		ExistingHosts:  existingHosts,
		Quota:          quota,
		RawJSON:        rawSpec,
	})

	revision := 1
	if latest, err := s.store.LatestDeploymentSpec(ctx, project.ID); err == nil {
		revision = latest.Revision + 1
	} else if !errors.Is(err, store.ErrNotFound) {
		return specGeneration{}, err
	}
	evidenceJSON, _ := json.Marshal(evidence)
	validationJSON, _ := json.Marshal(validation)
	var createdBy *uuid.UUID
	if actor != uuid.Nil {
		id := actor
		createdBy = &id
	}
	created, err := s.store.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID:         project.SpaceID,
		ProjectID:       project.ID,
		ImageArtifactID: artifact.ID,
		Revision:        revision,
		AppSpecJSON:     rawSpec,
		AppSpecHash:     appspec.HashBytes(rawSpec),
		EvidenceJSON:    evidenceJSON,
		EvidenceHash:    appspec.HashBytes(evidenceJSON),
		ValidationJSON:  validationJSON,
		Status:          validation.Status,
		AIProvider:      evidence.Provider,
		AIModel:         evidence.Model,
		Environment:     environment,
		CreatedBy:       createdBy,
	})
	if err != nil {
		return specGeneration{}, err
	}
	// 预览环境 spec 独立于主发布流程，不能 supersede 主流程的待确认 spec。
	if !strings.HasPrefix(environment, "preview-pr-") {
		if superseded, err := s.store.SupersedeOpenSpecs(ctx, project.ID, created.ID); err == nil {
			for _, oldID := range superseded {
				_, _ = s.store.InvalidateOpenPlansForSpec(ctx, oldID, "superseded_by_new_spec")
			}
		}
	}
	return specGeneration{
		Spec:          created,
		Validation:    validation,
		Evidence:      evidence,
		AdoptedFields: adopted,
		IngressClass:  ingressClass,
	}, nil
}

// resolveSpecBuild 选择用于生成 AppSpec 的成功构建与镜像产物。
func validArtifactDigest(digest string) bool {
	return strings.HasPrefix(digest, "sha256:") && len(digest) == 71
}

func (s *Server) resolveSpecBuild(ctx context.Context, project model.Project, buildID, artifactID string) (model.Build, model.ImageArtifact, error) {
	if strings.TrimSpace(artifactID) != "" {
		aid, parseErr := uuid.Parse(strings.TrimSpace(artifactID))
		if parseErr != nil {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "artifact_id 不是合法 UUID")
		}
		artifact, err := s.store.GetImageArtifact(ctx, aid)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "镜像不存在")
			}
			return model.Build{}, model.ImageArtifact{}, err
		}
		if strings.TrimSpace(buildID) != "" {
			bid, parseErr := uuid.Parse(strings.TrimSpace(buildID))
			if parseErr != nil {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "build_id 不是合法 UUID")
			}
			if bid != artifact.BuildID {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "artifact_id 不属于指定构建")
			}
		}
		build, err := s.store.GetBuild(ctx, artifact.BuildID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "构建不存在")
			}
			return model.Build{}, model.ImageArtifact{}, err
		}
		if build.ProjectID != project.ID || build.SpaceID != project.SpaceID {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "镜像不属于当前项目")
		}
		if build.Status != model.BuildSucceeded {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "只有成功的构建才能生成 AppSpec")
		}
		if !validArtifactDigest(artifact.Digest) {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrImageNotPushed, "镜像没有可用的 digest，请重新构建")
		}
		return build, artifact, nil
	}
	var build model.Build
	var err error
	if strings.TrimSpace(buildID) != "" {
		id, parseErr := uuid.Parse(strings.TrimSpace(buildID))
		if parseErr != nil {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "build_id 不是合法 UUID")
		}
		build, err = s.store.GetBuild(ctx, id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "构建不存在")
			}
			return model.Build{}, model.ImageArtifact{}, err
		}
		if build.ProjectID != project.ID || build.SpaceID != project.SpaceID {
			return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "构建不属于当前项目")
		}
	} else {
		build, err = s.store.LatestSucceededBuild(ctx, project.ID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Build{}, model.ImageArtifact{}, specError(model.ErrImageNotPushed, "项目尚无成功构建，请先完成一次构建")
			}
			return model.Build{}, model.ImageArtifact{}, err
		}
	}
	if build.Status != model.BuildSucceeded {
		return model.Build{}, model.ImageArtifact{}, specError(model.ErrNoBuild, "只有成功的构建才能生成 AppSpec")
	}
	artifacts, err := s.store.ListArtifactsByBuild(ctx, build.ID)
	if err != nil {
		return model.Build{}, model.ImageArtifact{}, err
	}
	for _, a := range artifacts {
		if validArtifactDigest(a.Digest) {
			return build, a, nil
		}
	}
	return model.Build{}, model.ImageArtifact{}, specError(model.ErrImageNotPushed, "构建没有可用的镜像 digest，请重新构建")
}

// readSpecEvidence 从只读快照中提取 Dockerfile / 清单 / .env.example 等证据，不落盘。
func (s *Server) readSpecEvidence(ctx context.Context, project model.Project, sc model.SourceConnection, build model.Build, user *model.User) (map[string][]byte, error) {
	provider, err := s.projectSource(ctx, project, sc, user)
	if err != nil {
		return nil, err
	}
	defer provider.Close()
	rc, err := provider.OpenSnapshot(ctx, build.CommitSHA)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	limits := appspec.DefaultSnapshotLimits()
	if s.maxSnapshot > 0 && s.maxSnapshot < limits.MaxBytes {
		limits.MaxBytes = s.maxSnapshot
	}
	return appspec.ReadSnapshotFiles(rc, limits)
}

func (s *Server) projectTarget(ctx context.Context, project model.Project) (model.Target, bool, error) {
	if project.TargetID == nil {
		return model.Target{}, false, nil
	}
	target, err := s.store.GetTarget(ctx, project.SpaceID, *project.TargetID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Target{}, false, nil
		}
		return model.Target{}, false, err
	}
	return target, true, nil
}

func (s *Server) projectDigests(ctx context.Context, projectID uuid.UUID, primary model.ImageArtifact) ([]string, error) {
	digests := []string{primary.Digest}
	builds, err := s.store.ListBuildsByProject(ctx, projectID, 50)
	if err != nil {
		return digests, nil
	}
	for _, b := range builds {
		if b.Status != model.BuildSucceeded {
			continue
		}
		artifacts, err := s.store.ListArtifactsByBuild(ctx, b.ID)
		if err != nil {
			continue
		}
		for _, a := range artifacts {
			digests = append(digests, a.Digest)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(digests))
	for _, d := range digests {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out, nil
}

func (s *Server) existingHosts(ctx context.Context, project model.Project, target model.Target, hasTarget bool) ([]string, error) {
	if !hasTarget {
		return nil, nil
	}
	return s.store.ListPlanHosts(ctx, project.SpaceID, target.ID, target.Namespace, project.ID)
}

// selectAIProvider 每次请求从系统设置读取 AI 配置，保存后立即生效。
func (s *Server) selectAIProvider(ctx context.Context, choice string) (ai.Provider, time.Duration, error) {
	timeout := s.aiTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	choice = strings.ToLower(strings.TrimSpace(choice))
	switch choice {
	case "", "auto", "http", "cloud", "openai":
		if s.aiProvider != nil {
			return s.aiProvider, timeout, nil
		}
		cfg, err := s.settings.AIConfig(ctx)
		if err != nil {
			return nil, timeout, ai.NewError(ai.CodeNotConfigured, "读取 AI 设置失败")
		}
		if cfg.Timeout > 0 {
			timeout = cfg.Timeout
		}
		cfg.HTTPClient = s.controlPlaneHTTPClient(timeout)
		configured := cfg.Enabled && strings.TrimSpace(cfg.Endpoint) != "" && strings.TrimSpace(cfg.Model) != ""
		if choice == "" || choice == "auto" {
			if !configured {
				return nil, timeout, nil
			}
			return s.aiFactory(cfg), timeout, nil
		}
		if !configured {
			return nil, timeout, ai.NewError(ai.CodeNotConfigured, "AI 网关未启用或未配置，无法强制使用 AI 补全")
		}
		provider := s.aiFactory(cfg)
		if _, ok := provider.(*ai.MockProvider); ok {
			return nil, timeout, ai.NewError(ai.CodeNotConfigured, "AI 网关未配置，当前仅支持内置规则 Provider")
		}
		return provider, timeout, nil
	case "mock":
		return &ai.MockProvider{}, timeout, nil
	case "rules", "none", "disabled":
		return nil, timeout, nil
	default:
		return nil, timeout, ai.NewError(ai.CodeNotConfigured, "未知的 ai_provider，可选 auto/rules/http")
	}
}

// maskSpecJSON 把 AppSpec 中的 Secret 值替换为占位符后再返回前端；
// 数据库与渲染清单中的真实值保持不变。
func maskSpecJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	spec, err := appspec.ParseSpec(raw)
	if err != nil || len(spec.Secrets) == 0 {
		return raw
	}
	body, err := json.Marshal(spec.MaskSecrets())
	if err != nil {
		return raw
	}
	return body
}

// maskDeploymentSpec 返回打码后的 spec 副本，避免 Secret 明文出现在 API 响应里。
func maskDeploymentSpec(spec model.DeploymentSpec) model.DeploymentSpec {
	spec.AppSpecJSON = maskSpecJSON(spec.AppSpecJSON)
	return spec
}

// maskDeployment 返回打码后的部署副本（部署记录里冗余保存了 spec 快照）。
func maskDeployment(deployment model.Deployment) model.Deployment {
	deployment.AppSpecJSON = maskSpecJSON(deployment.AppSpecJSON)
	return deployment
}

func (s *Server) handleGetSpec(w http.ResponseWriter, r *http.Request) {
	spec, project, _, ok := s.authorizeSpec(w, r, authz.DeploymentRead, "spec.read")
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spec":    maskDeploymentSpec(spec),
		"project": project,
	})
}

func (s *Server) handlePatchSpec(w http.ResponseWriter, r *http.Request) {
	spec, project, _, ok := s.authorizeSpec(w, r, authz.DeploymentCreate, "spec.update")
	if !ok {
		return
	}
	var req patchSpecRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.AppSpec) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "app_spec 不能为空")
		return
	}
	if spec.Status == model.SpecSuperseded {
		writeError(w, r, http.StatusConflict, model.ErrSpecNotConfirmable, "已作废的 spec 不能再修改，请重新生成")
		return
	}
	if forbidden := appspec.ForbiddenIssues(req.AppSpec); len(forbidden) > 0 {
		writeError(w, r, http.StatusUnprocessableEntity, "FORBIDDEN_FIELD",
			"AppSpec 包含禁止字段", issueDetails(forbidden)...)
		return
	}
	var newSpec appspec.AppSpec
	if err := strictUnmarshal(req.AppSpec, &newSpec); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "app_spec 不是合法 AppSpec: "+err.Error())
		return
	}
	if newSpec.App.Name != projectAppName(project) {
		writeError(w, r, http.StatusUnprocessableEntity, "APP_NAME_IMMUTABLE",
			"应用名由项目决定（"+projectAppName(project)+"），不能通过 spec 修改")
		return
	}
	var oldSpec appspec.AppSpec
	if err := json.Unmarshal(spec.AppSpecJSON, &oldSpec); err != nil {
		writeError(w, r, http.StatusConflict, CodeValidation, "当前 spec 无法解析，请重新生成")
		return
	}
	// 前端回传的 Secret 值是占位符时，用服务端已保存的值补齐，避免「编辑其它字段清空密钥」。
	newSpec = appspec.MergeMaskedSecrets(oldSpec, newSpec)
	evidence := appspec.Evidence{}
	if len(spec.EvidenceJSON) > 0 {
		if err := json.Unmarshal(spec.EvidenceJSON, &evidence); err != nil {
			writeError(w, r, http.StatusConflict, CodeValidation, "证据数据损坏，请重新生成")
			return
		}
	}
	if evidence.Fields == nil {
		evidence.Fields = map[string]appspec.FieldMeta{}
	}
	appspec.MarkUserEdits(oldSpec, newSpec, &evidence)
	newRaw, _ := json.Marshal(newSpec)
	allowedDigests, quota, existingHosts, err := s.validationContext(r.Context(), project, spec)
	if err != nil {
		s.writeEnvironmentAwareStoreError(w, r, err)
		return
	}
	validation := appspec.Validate(appspec.ValidationInput{
		Spec:           newSpec,
		Evidence:       evidence,
		AllowedDigests: allowedDigests,
		ExistingHosts:  existingHosts,
		Quota:          quota,
		RawJSON:        newRaw,
	})
	evidence.FillRate = validation.FillRate
	evidenceJSON, _ := json.Marshal(evidence)
	validationJSON, _ := json.Marshal(validation)
	updated := spec
	updated.AppSpecJSON = newRaw
	updated.AppSpecHash = appspec.HashBytes(newRaw)
	updated.EvidenceJSON = evidenceJSON
	updated.EvidenceHash = appspec.HashBytes(evidenceJSON)
	updated.ValidationJSON = validationJSON
	updated.Status = validation.Status

	// 已确认的 spec 不可原地修改：生成新 revision 并作废旧 spec 与旧 plan。
	if spec.Status == model.SpecConfirmed {
		revision := spec.Revision + 1
		if latest, err := s.store.LatestDeploymentSpec(r.Context(), project.ID); err == nil && latest.Revision >= revision {
			revision = latest.Revision + 1
		}
		createdBy := s.accountID(r.Context())
		created := updated
		created.ID = uuid.Nil
		created.Revision = revision
		created.CreatedBy = &createdBy
		saved, err := s.store.CreateDeploymentSpec(r.Context(), created)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if n, err := s.store.InvalidateOpenPlansForSpec(r.Context(), spec.ID, "spec_updated"); err == nil && n > 0 {
			s.audit(r, &saved.SpaceID, "plan.invalidate", "deployment_spec", spec.ID.String(), "SUCCESS")
		}
		old := spec
		old.Status = model.SpecSuperseded
		if _, err := s.store.UpdateDeploymentSpec(r.Context(), old); err == nil {
			s.transition(r, spec.SpaceID, "deployment_spec", spec.ID, spec.Status, model.SpecSuperseded)
		}
		s.transition(r, saved.SpaceID, "deployment_spec", saved.ID, "", saved.Status)
		s.audit(r, &saved.SpaceID, "spec.update", "deployment_spec", saved.ID.String(), "SUCCESS")
		writeJSON(w, http.StatusOK, map[string]any{
			"spec": maskDeploymentSpec(saved), "validation": validation, "evidence": evidence,
			"superseded_spec_id": spec.ID.String(), "revision": saved.Revision,
		})
		return
	}

	saved, err := s.store.UpdateDeploymentSpec(r.Context(), updated)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// 字段一经改动，旧 plan 立即失效。
	if n, err := s.store.InvalidateOpenPlansForSpec(r.Context(), saved.ID, "spec_updated"); err == nil && n > 0 {
		s.audit(r, &saved.SpaceID, "plan.invalidate", "deployment_spec", saved.ID.String(), "SUCCESS")
	}
	if spec.Status != saved.Status {
		s.transition(r, saved.SpaceID, "deployment_spec", saved.ID, spec.Status, saved.Status)
	}
	s.audit(r, &saved.SpaceID, "spec.update", "deployment_spec", saved.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"spec": maskDeploymentSpec(saved), "validation": validation, "evidence": evidence})
}

func (s *Server) handleConfirmSpec(w http.ResponseWriter, r *http.Request) {
	spec, project, _, ok := s.authorizeSpec(w, r, authz.DeploymentConfirm, "spec.confirm")
	if !ok {
		return
	}
	var req confirmSpecRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if spec.Status != model.SpecPendingConfirm {
		details := s.specIssueDetails(spec)
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrSpecNotConfirmable,
			"spec 尚未通过校验或已确认，不能生成 DeployPlan", details...)
		return
	}
	target, hasTarget, _, err := s.resolveProjectTarget(r.Context(), project, spec.Environment)
	if err != nil {
		if errors.Is(err, errEnvironmentNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "环境不存在或绑定的 target 已删除")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if !hasTarget {
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrNoTarget, "项目尚未绑定 Kubernetes target")
		return
	}
	if v := strings.TrimSpace(req.TargetID); v != "" && v != target.ID.String() {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "target_id 与项目绑定的 target 不一致")
		return
	}
	namespace := target.Namespace
	if v := strings.TrimSpace(req.Namespace); v != "" && v != namespace {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "namespace 必须与 target 一致")
		return
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(spec.AppSpecJSON, &current); err != nil {
		writeError(w, r, http.StatusConflict, CodeValidation, "spec 无法解析，请重新生成")
		return
	}
	if current.App.Name != projectAppName(project) {
		writeError(w, r, http.StatusUnprocessableEntity, "APP_NAME_IMMUTABLE",
			"spec 的应用名（"+current.App.Name+"）与项目应用名（"+projectAppName(project)+"）不一致，请重新生成 spec")
		return
	}
	if v := strings.TrimSpace(req.IngressHost); v != "" && !strings.EqualFold(v, current.Ingress.Host) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "修改 host 属于字段改动，请先 PATCH spec 再确认")
		return
	}
	allowedDigests, quota, existingHosts, err := s.validationContext(r.Context(), project, spec)
	if err != nil {
		s.writeEnvironmentAwareStoreError(w, r, err)
		return
	}
	var evidence appspec.Evidence
	if len(spec.EvidenceJSON) > 0 {
		_ = json.Unmarshal(spec.EvidenceJSON, &evidence)
	}
	if evidence.Fields == nil {
		evidence.Fields = map[string]appspec.FieldMeta{}
	}
	rawSpec, _ := json.Marshal(current)
	validation := appspec.Validate(appspec.ValidationInput{
		Spec:           current,
		Evidence:       evidence,
		AllowedDigests: allowedDigests,
		ExistingHosts:  existingHosts,
		Quota:          quota,
		RawJSON:        rawSpec,
	})
	if validation.Status != appspec.StatusPendingConfirm {
		validationJSON, _ := json.Marshal(validation)
		updated := spec
		updated.Status = validation.Status
		updated.ValidationJSON = validationJSON
		if _, err := s.store.UpdateDeploymentSpec(r.Context(), updated); err == nil {
			s.transition(r, spec.SpaceID, "deployment_spec", spec.ID, spec.Status, updated.Status)
		}
		details := issueDetails(validation.Issues)
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrSpecNotConfirmable, "语义校验未通过，请修正字段", details...)
		return
	}

	plan, err := s.planForSpec(r.Context(), s.accountID(r.Context()), spec, project, target, namespace, current)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	savedPlan := plan
	updated := spec
	updated.Status = model.SpecConfirmed
	validationJSON, _ := json.Marshal(validation)
	updated.ValidationJSON = validationJSON
	if _, err := s.store.UpdateDeploymentSpec(r.Context(), updated); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.transition(r, spec.SpaceID, "deployment_spec", spec.ID, spec.Status, model.SpecConfirmed)
	s.audit(r, &spec.SpaceID, "spec.confirm", "deploy_plan", savedPlan.PlanHash, "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{
		"plan":          savedPlan,
		"spec":          maskDeploymentSpec(updated),
		"manifest":      savedPlan.ManifestYAML,
		"diff":          savedPlan.DiffYAML,
		"state":         appspec.EvaluatePlan(s.now(), savedPlan.ExpiresAt, savedPlan.InvalidatedAt, savedPlan.UsedAt),
		"plan_warnings": s.planWarnings(r.Context(), target, namespace, current),
	})
}

// planWarnings 在生成 DeployPlan 时提前检查线上 host/selector 冲突，失败不影响 plan 生成。
func (s *Server) planWarnings(ctx context.Context, target model.Target, namespace string, current appspec.AppSpec) []deploy.PlanWarning {
	warnings := []deploy.PlanWarning{}
	cluster, err := s.clusterForDeployment(ctx, target)
	if err != nil {
		return warnings
	}
	in := deploy.PreflightInput{
		Namespace:        namespace,
		AppName:          current.App.Name,
		ExpectedSelector: appspec.SelectorLabels(current.App.Name),
	}
	if current.Ingress.Enabled && current.Ingress.Host != "" {
		in.Hosts = []string{current.Ingress.Host}
	}
	out, err := cluster.PlanWarnings(ctx, in)
	if err != nil || len(out) == 0 {
		return warnings
	}
	return out
}

// planForSpec 基于 spec 重新渲染清单并生成 DeployPlan。
// confirm、「重试部署」与自动发布共用：重试不需要重新确认 spec，但同样要重算 manifest、diff 与 TTL。
// actor 为 uuid.Nil 表示系统触发（自动发布）。
func (s *Server) planForSpec(ctx context.Context, actor uuid.UUID, spec model.DeploymentSpec, project model.Project, target model.Target, namespace string, current appspec.AppSpec) (model.DeployPlan, error) {
	imagePullSecret := ""
	credID, credErr := s.registryCredentialForSpec(ctx, project, spec.ImageArtifactID)
	if credErr != nil {
		return model.DeployPlan{}, credErr
	}
	if credID != nil {
		imagePullSecret = imagePullSecretName
	}
	manifest, err := appspec.Render(current, appspec.RenderOptions{
		Namespace:              namespace,
		IngressClass:           target.IngressClass,
		SpecHash:               spec.AppSpecHash,
		ImagePullSecret:        imagePullSecret,
		ProgressDeadlineSecond: int(s.deployTimeoutFor(ctx).Seconds()),
	})
	if err != nil {
		return model.DeployPlan{}, err
	}
	previous := ""
	if prevPlan, err := s.store.GetLatestPlanForProject(ctx, project.ID, target.ID, namespace); err == nil {
		previous = prevPlan.ManifestYAML
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.DeployPlan{}, err
	}
	now := s.now()
	plan := model.DeployPlan{
		SpaceID: spec.SpaceID,
		SpecID:  spec.ID,
		PlanHash: appspec.ComputePlanHash(appspec.PlanInput{
			SpecHash:    spec.AppSpecHash,
			TargetID:    target.ID.String(),
			Namespace:   namespace,
			ImageDigest: current.Image.Digest,
			IssuedAt:    now.UTC().Format(time.RFC3339Nano),
			Nonce:       uuid.NewString(),
		}),
		AppSpecHash:  spec.AppSpecHash,
		ImageDigest:  current.Image.Digest,
		TargetID:     target.ID,
		Environment:  spec.Environment,
		Namespace:    namespace,
		IngressHost:  current.Ingress.Host,
		ManifestYAML: string(manifest),
		ManifestHash: appspec.ManifestHash(manifest),
		DiffYAML:     appspec.Diff([]byte(previous), manifest),
		ExpiresAt:    now.Add(s.planTTLFor(ctx)),
		// deploy_plan.confirmed_by 有 user 外键：系统触发的部署没有登录用户，归属空间 owner。
		ConfirmedBy: s.systemActorID(ctx, actor, spec.SpaceID),
	}
	// 同一 spec 只保留一个未使用的 plan。
	if n, err := s.store.InvalidateOpenPlansForSpec(ctx, spec.ID, "replanned"); err == nil && n > 0 {
		s.auditContext(ctx, actorPtr(actor), &spec.SpaceID, "plan.invalidate", "deployment_spec", spec.ID.String(), "SUCCESS")
	}
	saved, err := s.store.CreateDeployPlan(ctx, plan)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			if existing, getErr := s.store.GetDeployPlanByHash(ctx, plan.PlanHash); getErr == nil {
				return existing, nil
			}
		}
		return model.DeployPlan{}, err
	}
	return saved, nil
}

// systemActorID 把系统触发（自动/定时发布）的空 actor 解析为空间 owner，
// 满足 deploy_plan.confirmed_by 指向 user 的外键约束。
func (s *Server) systemActorID(ctx context.Context, actor, spaceID uuid.UUID) uuid.UUID {
	if actor != uuid.Nil {
		return actor
	}
	space, err := s.store.GetSpace(ctx, spaceID)
	if err == nil && space.OwnerUserID != uuid.Nil {
		return space.OwnerUserID
	}
	return actor
}

func (s *Server) handleGetPlan(w http.ResponseWriter, r *http.Request) {
	plan, spec, project, ok := s.authorizePlan(w, r, authz.DeploymentRead, "plan.read")
	if !ok {
		return
	}
	state := appspec.EvaluatePlan(s.now(), plan.ExpiresAt, plan.InvalidatedAt, plan.UsedAt)
	writeJSON(w, http.StatusOK, map[string]any{
		"plan":     plan,
		"spec":     spec,
		"project":  project,
		"manifest": plan.ManifestYAML,
		"state":    state,
	})
}

func (s *Server) handlePlanManifest(w http.ResponseWriter, r *http.Request) {
	plan, _, _, ok := s.authorizePlan(w, r, authz.DeploymentRead, "plan.read")
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(plan.ManifestYAML))
}

// authorizeSpec 解析 spec 所属项目并执行空间角色校验。
func (s *Server) authorizeSpec(w http.ResponseWriter, r *http.Request, perm, action string) (model.DeploymentSpec, model.Project, *model.User, bool) {
	specID, err := uuid.Parse(chi.URLParam(r, "spec_id"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return model.DeploymentSpec{}, model.Project{}, nil, false
	}
	spec, err := s.store.GetDeploymentSpec(r.Context(), specID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.DeploymentSpec{}, model.Project{}, nil, false
	}
	project, err := s.store.GetProject(r.Context(), spec.SpaceID, spec.ProjectID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.DeploymentSpec{}, model.Project{}, nil, false
	}
	if err := s.checkSpaceAccess(r.Context(), spec.SpaceID, spec.ProjectID, spec.Environment, true, perm); err != nil {
		s.writeAccessError(w, r, err, action, []string{perm})
		return model.DeploymentSpec{}, model.Project{}, nil, false
	}
	return spec, project, userFrom(r.Context()), true
}

func (s *Server) authorizePlan(w http.ResponseWriter, r *http.Request, perm, action string) (model.DeployPlan, model.DeploymentSpec, model.Project, bool) {
	hash := strings.TrimSpace(chi.URLParam(r, "plan_hash"))
	if hash == "" || len(hash) != 64 {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "plan 不存在")
		return model.DeployPlan{}, model.DeploymentSpec{}, model.Project{}, false
	}
	plan, err := s.store.GetDeployPlanByHash(r.Context(), hash)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.DeployPlan{}, model.DeploymentSpec{}, model.Project{}, false
	}
	spec, err := s.store.GetDeploymentSpec(r.Context(), plan.SpecID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.DeployPlan{}, model.DeploymentSpec{}, model.Project{}, false
	}
	project, err := s.store.GetProject(r.Context(), spec.SpaceID, spec.ProjectID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.DeployPlan{}, model.DeploymentSpec{}, model.Project{}, false
	}
	envName := spec.Environment
	if plan.Environment != "" {
		envName = plan.Environment
	}
	if err := s.checkSpaceAccess(r.Context(), spec.SpaceID, spec.ProjectID, envName, true, perm); err != nil {
		s.writeAccessError(w, r, err, action, []string{perm})
		return model.DeployPlan{}, model.DeploymentSpec{}, model.Project{}, false
	}
	return plan, spec, project, true
}

func (s *Server) validationContext(ctx context.Context, project model.Project, spec model.DeploymentSpec) ([]string, map[string]string, []string, error) {
	artifact, err := s.store.GetImageArtifact(ctx, spec.ImageArtifactID)
	if err != nil {
		return nil, nil, nil, err
	}
	digests, err := s.projectDigests(ctx, project.ID, artifact)
	if err != nil {
		digests = []string{artifact.Digest}
	}
	target, hasTarget, _, err := s.resolveProjectTarget(ctx, project, spec.Environment)
	if err != nil {
		if errors.Is(err, errEnvironmentNotFound) {
			return nil, nil, nil, err
		}
		return nil, nil, nil, err
	}
	quota := map[string]string{}
	hosts := []string{}
	if hasTarget {
		quota = normalizeQuota(target.QuotaSnapshot)
		hosts, err = s.existingHosts(ctx, project, target, hasTarget)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return digests, quota, hosts, nil
}

func (s *Server) specIssueDetails(spec model.DeploymentSpec) []string {
	if len(spec.ValidationJSON) == 0 {
		return nil
	}
	var validation appspec.ValidationResult
	if err := json.Unmarshal(spec.ValidationJSON, &validation); err != nil {
		return nil
	}
	return issueDetails(validation.Issues)
}

func issueDetails(issues []appspec.Issue) []string {
	out := []string{}
	for _, issue := range issues {
		if issue.Severity == appspec.SeverityWarning {
			continue
		}
		out = append(out, fmt.Sprintf("%s: %s (%s)", issue.Field, issue.Message, issue.Code))
		if len(out) >= maxSpecErrorDetails {
			break
		}
	}
	return out
}

// normalizeQuota 把 target.quota_snapshot 归一化为资源名 -> hard 值。
// 兼容新格式 {"items":[{"name":...,"hard":{...},"used":{...}}]}（多 ResourceQuota 汇总 hard）
// 以及旧格式 {"hard":{...}} / 扁平 map。
func normalizeQuota(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}
	merge := func(values map[string]any) {
		for key, value := range values {
			switch v := value.(type) {
			case string:
				out[key] = v
			case float64:
				out[key] = strconv.FormatFloat(v, 'f', -1, 64)
			}
		}
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return out
	}
	if itemsRaw, ok := parsed["items"]; ok {
		var items []struct {
			Hard map[string]any `json:"hard"`
		}
		if err := json.Unmarshal(itemsRaw, &items); err == nil {
			for _, item := range items {
				merge(item.Hard)
			}
			return out
		}
	}
	if hardRaw, ok := parsed["hard"]; ok {
		var hard map[string]any
		if err := json.Unmarshal(hardRaw, &hard); err == nil {
			merge(hard)
			return out
		}
	}
	var flat map[string]any
	if err := json.Unmarshal(raw, &flat); err == nil {
		merge(flat)
	}
	return out
}

func strictUnmarshal(raw []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

type specFailure struct {
	code    string
	message string
}

func (e *specFailure) Error() string { return e.message }

func specError(code, message string) error { return &specFailure{code: code, message: message} }

func (s *Server) writeSpecError(w http.ResponseWriter, r *http.Request, err error) {
	var se *specFailure
	if errors.As(err, &se) {
		writeError(w, r, http.StatusUnprocessableEntity, se.code, se.message)
		return
	}
	s.writeStoreError(w, r, err)
}
