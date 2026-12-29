// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"k8s.io/client-go/kubernetes"

	"github.com/fast-cicd/fast-cicd/internal/ai"
	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/metrics"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/netguard"
	"github.com/fast-cicd/fast-cicd/internal/netproxy"
	"github.com/fast-cicd/fast-cicd/internal/notify"
	"github.com/fast-cicd/fast-cicd/internal/settings"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

//go:embed web/index.html web/app.js web/app.css web/cli.md web/install.sh
var consoleAssets embed.FS

const (
	sessionCookie = "fc_session"
	maxBodyBytes  = 1 << 20
	inviteTTL     = 72 * time.Hour
)

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxMembership
	ctxRole
	ctxPrincipal
	ctxIdempotencyKey
	ctxReplayed
)

// BuildInfo 由 main 注入 ldflags 信息。
type BuildInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// Server 聚合 HTTP 依赖。
type Server struct {
	cfg       config.Config
	store     store.Store
	sessions  *auth.SessionManager
	enc       *crypto.Encryptor
	log       *slog.Logger
	build     BuildInfo
	now       func() time.Time
	probe     func(context.Context, kube.AuthPayload, string) (*kube.Result, error)
	publicURL string
	limiter   *ipRateLimiter
	// loginLimiter 是登录失败计数与锁定的本地第一层（IP + 邮箱双维度）；共享状态在 PostgreSQL。
	loginLimiter *loginLimiter

	// 系统设置：SMTP/publicURL/AI/运行限制均为运行时读取，保存后立即生效。
	settings   *settings.Service
	mailSender func(mail.Config) mail.Sender
	aiFactory  func(ai.Config) ai.Provider
	aiTimeout  time.Duration

	sourceFactory func(source.Config) (source.Provider, error)
	maxSnapshot   int64
	buildTimeout  time.Duration
	runnerLease   time.Duration

	// proxy 是控制面出网代理，与 Runner 构建代理分离。
	proxy netproxy.Config
	// metrics 是进程内 HTTP 指标；业务计数从数据库聚合，多副本可加总。
	metrics *metrics.Registry
	// instanceID 标识当前控制面副本，用于部署租约与选主身份。
	instanceID string

	// aiProvider 仅用于测试注入；生产从 settings 构造。
	aiProvider ai.Provider
	planTTL    time.Duration

	// credentialTester 仅用于测试注入；生产为 nil，走真实网络探测。
	credentialTester func(context.Context, credentialTestRequest) credentialTestResult

	// notifySender 仅用于测试注入；生产为 nil，使用 notify.WebhookSender。
	notifySender notify.Sender
	// notifySync 仅用于测试：同步投递通知，避免测试替身被后台 goroutine 并发读写。
	notifySync bool

	deployFactory func(kube.AuthPayload) (deploy.Cluster, error)
	deployTimeout time.Duration
	deployPoll    time.Duration
	deployDryRun  bool
	// deployWindowWG 跟踪定时窗口触发部署的 goroutine，便于测试同步。
	deployWindowWG sync.WaitGroup
	deployAsync    bool

	// P1-lite 平台镜像自升级：selfKube 为空表示未启用或不在集群内。
	selfKube       kubernetes.Interface
	selfEnabled    bool
	selfNamespace  string
	selfDeployment string
	selfTimeout    time.Duration
	selfRepository string
	selfReadyzURL  string
	selfPlanTTL    time.Duration
}

// New 构造 API Server。
func New(cfg config.Config, st store.Store, log *slog.Logger, build BuildInfo) (*Server, error) {
	enc, err := crypto.New(cfg.MasterKey)
	if err != nil {
		return nil, fmt.Errorf("初始化凭证加密: %w", err)
	}
	sessions, err := auth.NewSessionManager(cfg.SessionSecret, int64(cfg.SessionTTL.Seconds()))
	if err != nil {
		return nil, fmt.Errorf("初始化会话: %w", err)
	}
	// 直接构造配置（如测试）时补齐默认值。
	if cfg.MaxSnapshotSize <= 0 {
		cfg.MaxSnapshotSize = 200 << 20
	}
	if cfg.BuildTimeout <= 0 {
		cfg.BuildTimeout = 20 * time.Minute
	}
	if cfg.RunnerLease <= 0 {
		cfg.RunnerLease = 10 * time.Minute
	}
	if cfg.PlanTTL <= 0 {
		cfg.PlanTTL = 30 * time.Minute
	}
	if cfg.AITimeout <= 0 {
		cfg.AITimeout = 60 * time.Second
	}
	if cfg.DeployTimeout <= 0 {
		cfg.DeployTimeout = 5 * time.Minute
	}
	if cfg.DeployPoll <= 0 {
		cfg.DeployPoll = 2 * time.Second
	}
	srv := &Server{
		cfg:          cfg,
		store:        st,
		sessions:     sessions,
		enc:          enc,
		log:          log,
		build:        build,
		now:          time.Now,
		probe:        kube.Probe,
		publicURL:    cfg.PublicURL,
		limiter:      newIPRateLimiter(),
		loginLimiter: newLoginLimiter(),
		settings:     settings.New(st, enc, log),
		mailSender:   mail.New,
		aiFactory:    ai.New,
		aiTimeout:    cfg.AITimeout,

		sourceFactory: source.New,
		maxSnapshot:   cfg.MaxSnapshotSize,
		buildTimeout:  cfg.BuildTimeout,
		runnerLease:   cfg.RunnerLease,
		proxy:         netproxy.Config{HTTPProxy: cfg.HTTPProxy, HTTPSProxy: cfg.HTTPSProxy, NoProxy: cfg.NoProxy},
		metrics:       metrics.New(),
		instanceID:    instanceIdentity(),

		planTTL: cfg.PlanTTL,

		deployFactory: func(p kube.AuthPayload) (deploy.Cluster, error) { return deploy.NewKubeCluster(p) },
		deployTimeout: cfg.DeployTimeout,
		deployPoll:    cfg.DeployPoll,
		deployDryRun:  cfg.DeployDryRun,
		deployAsync:   true,

		selfEnabled:    cfg.SelfLiteEnabled,
		selfNamespace:  cfg.SelfLiteNamespace,
		selfDeployment: cfg.SelfLiteDeployment,
		selfTimeout:    cfg.SelfLiteTimeout,
		selfRepository: cfg.SelfLiteRepository,
		selfReadyzURL:  cfg.SelfLiteReadyzURL,
		selfPlanTTL:    cfg.PlanTTL,
	}
	srv.enableSelfClient()
	return srv, nil
}

// enableSelfClient 在启用开关时构造 in-cluster dispatcher 客户端。
// Pod 外（例如本地 serve）拿不到 token 时保持 selfKube 为空，API 返回不可用而不是回退。
func (s *Server) enableSelfClient() {
	if !s.selfEnabled || s.selfKube != nil {
		return
	}
	cs, err := kube.InClusterClientset(kube.SelfDispatchUserAgent)
	if err != nil {
		if s.log != nil {
			s.log.Warn("self-upgrade enabled but in-cluster client unavailable", "error", err)
		}
		return
	}
	s.selfKube = cs
}

// runtimeDuration 读取系统设置中的运行限制；失败时回退到启动配置。
func (s *Server) runtimeDuration(ctx context.Context, key string, fallback time.Duration) time.Duration {
	if s.settings == nil {
		return fallback
	}
	d, err := s.settings.Duration(ctx, key)
	if err != nil || d <= 0 {
		if err != nil && s.log != nil {
			s.log.Warn("read runtime setting failed, using startup fallback", "key", key, "error", err)
		}
		return fallback
	}
	return d
}

func (s *Server) planTTLFor(ctx context.Context) time.Duration {
	return s.runtimeDuration(ctx, settings.KeyPlanTTL, s.planTTL)
}

func (s *Server) buildTimeoutFor(ctx context.Context) time.Duration {
	return s.runtimeDuration(ctx, settings.KeyBuildTimeout, s.buildTimeout)
}

func (s *Server) deployTimeoutFor(ctx context.Context) time.Duration {
	return s.runtimeDuration(ctx, settings.KeyDeployTimeout, s.deployTimeout)
}

// outboundValidator 按当前系统设置构造统一出站校验器。
// 白名单为空或配置非法时保持“只允许公网 HTTPS 默认端口”的默认策略（fail closed）。
func (s *Server) outboundValidator(ctx context.Context) *netguard.Validator {
	raw := ""
	if s.settings != nil {
		value, err := s.settings.String(ctx, settings.KeyAllowedOutboundHosts)
		if err != nil {
			if s.log != nil {
				s.log.Warn("read outbound whitelist failed, using default deny policy", "error", err)
			}
		} else {
			raw = value
		}
	}
	rules, err := netguard.ParseRules(raw)
	if err != nil {
		if s.log != nil {
			s.log.Error("invalid outbound whitelist setting, only public HTTPS is allowed", "error", err)
		}
		rules = nil
	}
	return netguard.New(rules, netguard.WithProxy(s.proxy))
}

// newSourceProvider 统一给源码适配器注入出站白名单与代理配置；
// 项目创建、校验、分支读取与构建快照都走这里，避免 Runner 绕过控制面校验。
func (s *Server) newSourceProvider(ctx context.Context, cfg source.Config) (source.Provider, error) {
	cfg.Validator = s.outboundValidator(ctx)
	return s.sourceFactory(cfg)
}

// controlPlaneHTTPClient 供 AI/SMTP 等控制面外部依赖使用；
// 未配置代理时显式禁用环境代理，避免容器宿主代理意外接管。
func (s *Server) controlPlaneHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 s.proxy.ProxyFunc(),
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// Handler 返回完整路由。
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(s.recoverer)
	r.Use(s.observeHTTPMetrics)
	r.Use(s.accessLog)
	r.Use(s.securityHeaders)

	r.Get("/metrics", s.handleMetrics)
	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	r.Get("/openapi.yaml", s.handleOpenAPIYAML)
	r.Get("/", s.handleConsoleAsset("web/index.html", "text/html; charset=utf-8"))
	r.Get("/app.js", s.handleConsoleAsset("web/app.js", "application/javascript; charset=utf-8"))
	r.Get("/app.css", s.handleConsoleAsset("web/app.css", "text/css; charset=utf-8"))
	r.Get("/cli.md", s.handleCLIAsset("web/cli.md", "text/markdown; charset=utf-8"))
	r.Get("/install.sh", s.handleCLIAsset("web/install.sh", "text/x-shellscript; charset=utf-8"))

	r.Route("/internal/v1", func(r chi.Router) {
		r.Use(s.requireRunner)
		r.Use(s.requireJSON)
		r.Post("/runner/claim", s.handleRunnerClaim)
		r.Get("/builds/{bid}/snapshot", s.handleRunnerSnapshot)
		r.Post("/builds/{bid}/logs", s.handleRunnerLogs)
		r.Post("/builds/{bid}/stage", s.handleRunnerStage)
		r.Post("/builds/{bid}/heartbeat", s.handleRunnerHeartbeat)
		r.Post("/builds/{bid}/result", s.handleRunnerResult)
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(s.requireJSON)
		r.Get("/version", s.handleVersion)
		r.Get("/openapi.yaml", s.handleOpenAPIYAML)
		r.Get("/supply-chain/public-key", s.handleSupplyChainPublicKey)
		r.Post("/auth/login", s.handleLogin)
		r.With(s.rateLimit("register", 10, time.Minute)).Post("/auth/register", s.handleRegister)
		r.With(s.rateLimit("invite-view", 60, time.Minute)).Get("/invitations/{token}", s.handleGetInvitation)
		r.With(s.rateLimit("invite-accept", 20, time.Minute), s.requireAuth).Post("/invitations/{token}/accept", s.handleAcceptInvitation)
		r.With(s.rateLimit("forgot-password", 10, time.Minute)).Post("/auth/forgot-password", s.handleForgotPassword)
		r.With(s.rateLimit("reset-password", 20, time.Minute)).Post("/auth/reset-password", s.handleResetPassword)
		// CLI 设备授权：start/token 为公开端点，批准/拒绝需要登录会话。
		r.With(s.rateLimit("cli-auth-start", 30, time.Minute)).Post("/auth/cli/start", s.handleCLIAuthStart)
		r.With(s.rateLimit("cli-auth-token", 240, time.Minute)).Post("/auth/cli/token", s.handleCLIAuthToken)
		// 公开 Webhook 回调：由项目密钥签名/令牌校验，不依赖登录会话。
		r.With(s.rateLimit("webhook", 120, time.Minute)).Post("/webhooks/github/{pid}", s.handleGitHubWebhook)
		r.With(s.rateLimit("webhook", 120, time.Minute)).Post("/webhooks/gitlab/{pid}", s.handleGitLabWebhook)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Post("/auth/logout", s.handleLogout)
			r.With(s.rateLimitActor("password-change", 5, time.Minute)).Post("/me/password", s.handleChangePassword)
			r.Get("/me", s.handleMe)
			r.Get("/me/agent-tokens", s.handleListMyAgentTokens)
			r.Post("/me/agent-tokens/{tid}/revoke", s.handleRevokeMyAgentToken)
			r.Get("/agent/me", s.handleAgentMe)
			r.With(s.rateLimitActor("cli-auth-view", 120, time.Minute)).Get("/auth/cli/requests/{code}", s.handleGetCLIAuthRequest)
			r.With(s.rateLimitActor("cli-auth-approve", 30, time.Minute)).Post("/auth/cli/requests/{code}/approve", s.handleApproveCLIAuthRequest)
			r.With(s.rateLimitActor("cli-auth-deny", 30, time.Minute)).Post("/auth/cli/requests/{code}/deny", s.handleDenyCLIAuthRequest)
			r.Get("/ai/status", s.handleAIStatus)

			r.Get("/spaces", s.handleListSpaces)
			r.Post("/spaces", s.handleCreateSpace)

			r.Route("/spaces/{sid}", func(r chi.Router) {
				r.With(s.requirePermission(authz.SpaceRead, "permissions.read")).Get("/permissions", s.handleGetPermissions)
				r.With(s.requirePermission(authz.SpaceTransfer, "space.transfer")).Post("/transfer", s.handleTransferSpace)
				r.With(s.requirePermission(authz.RoleRead, "role.list")).Get("/roles", s.handleListRoles)
				r.With(s.requirePermission(authz.AgentTokenRead, "agent_token.list")).Get("/agent-tokens", s.handleListAgentTokens)
				r.With(s.requirePermission(authz.AgentTokenManage, "agent_token.create")).Post("/agent-tokens", s.handleCreateAgentToken)
				r.With(s.requirePermission(authz.AgentTokenManage, "agent_token.revoke")).Post("/agent-tokens/{tid}/revoke", s.handleRevokeAgentToken)
				r.With(s.requirePermission(authz.RoleManage, "role.create")).Post("/roles", s.handleCreateRole)
				r.With(s.requirePermission(authz.RoleManage, "role.update")).Patch("/roles/{rid}", s.handleUpdateRole)
				r.With(s.requirePermission(authz.RoleManage, "role.delete")).Delete("/roles/{rid}", s.handleDeleteRole)

				r.With(s.requirePermission(authz.MemberRead, "member.list")).Get("/members", s.handleListMembers)
				r.With(s.requirePermission(authz.MemberInvite, "member.invite"), s.rateLimit("member-add", 30, time.Minute)).Post("/members", s.handleAddMember)
				r.With(s.requirePermission(authz.MemberUpdate, "member.update")).Patch("/members/{uid}", s.handleUpdateMemberRole)
				r.With(s.requirePermission(authz.MemberRemove, "member.remove")).Delete("/members/{uid}", s.handleRemoveMember)
				r.With(s.requirePermission(authz.MemberRead, "invitation.list")).Get("/invitations", s.handleListInvitations)
				r.With(s.requirePermission(authz.MemberInvite, "invitation.revoke")).Delete("/invitations/{iid}", s.handleRevokeInvitation)
				r.With(s.requirePermission(authz.MemberInvite, "invitation.resend"), s.rateLimit("invite-resend", 30, time.Minute)).Post("/invitations/{iid}/resend", s.handleResendInvitation)

				r.With(s.requirePermission(authz.CredentialRead, "credential.list")).Get("/credentials", s.handleListCredentials)
				r.With(s.requirePermission(authz.CredentialRead, "credential.references")).Get("/credentials/{cid}/references", s.handleCredentialReferences)
				r.With(s.requireAnyPermission([]string{authz.CredentialCreatePrivate, authz.CredentialCreateShared}, "credential.create")).Post("/credentials", s.handleCreateCredential)
				r.With(s.requireAnyPermission([]string{authz.CredentialDeleteOwn, authz.CredentialDeleteShared}, "credential.revoke")).Delete("/credentials/{cid}", s.handleRevokeCredential)
				r.With(s.requireAnyPermission([]string{authz.CredentialUpdateOwn, authz.CredentialUpdateShared}, "credential.update")).Patch("/credentials/{cid}", s.handleUpdateCredential)
				r.With(s.requireAnyPermission([]string{authz.CredentialTestOwn, authz.CredentialTestShared}, "credential.test"),
					s.rateLimitActor("credential-test", 10, time.Minute)).Post("/credentials/test", s.handleTestCredential)
				r.With(s.requireAnyPermission([]string{authz.CredentialCreatePrivate, authz.CredentialCreateShared}, "credential.ssh_key.generate")).Post("/credentials/ssh-key", s.handleGenerateSSHKey)

				r.With(s.requirePermission(authz.SpaceRead, "onboarding.read")).Get("/onboarding", s.handleGetOnboarding)
				r.With(s.requirePermission(authz.SpaceOnboarding, "onboarding.update")).Patch("/onboarding", s.handlePatchOnboarding)

				r.With(s.requirePermission(authz.ProjectCreate, "demo.create")).Post("/demo-projects", s.handleCreateDemoProject)
				r.With(s.requirePermission(authz.ProjectCreate, "demo.reset")).Post("/demo-projects/{pid}/reset", s.handleResetDemoProject)
				r.With(s.requirePermission(authz.ProjectCreate, "demo.delete")).Delete("/demo-projects/{pid}", s.handleDeleteDemoProject)

				r.With(s.requirePermission(authz.TargetRead, "target.list")).Get("/targets", s.handleListTargets)
				r.With(s.requirePermission(authz.TargetCreate, "target.create")).Post("/targets", s.handleCreateTarget)
				r.With(s.requirePermission(authz.TargetDelete, "target.delete")).Delete("/targets/{tid}", s.handleDeleteTarget)
				r.With(s.requirePermission(authz.TargetTest, "target.test")).Post("/targets/{tid}/probe", s.handleProbeTarget)
				r.With(s.requirePermission(authz.TargetRead, "target.namespaces")).Get("/targets/{tid}/namespaces", s.handleTargetNamespaces)

				r.With(s.requirePermission(authz.RunnerRead, "runner.list")).Get("/runners", s.handleListRunners)
				r.With(s.requirePermission(authz.RunnerManage, "runner.manage")).Patch("/runners/{rid}", s.handleUpdateRunner)

				r.With(s.requirePermission(authz.ProjectRead, "project.list")).Get("/projects", s.handleListProjects)
				r.With(s.requirePermission(authz.ProjectCreate, "project.create")).Post("/projects", s.handleCreateProject)
				r.With(s.requirePermission(authz.ProjectCreate, "project.detect")).Post("/projects/detect", s.handleDetectProject)
				r.With(s.requirePermission(authz.ProjectRead, "project.recommend")).Get("/projects/recommend", s.handleRecommendProject)
				r.With(s.requirePermission(authz.ProjectRead, "project.read")).Get("/projects/{pid}", s.handleGetProject)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.update")).Patch("/projects/{pid}", s.handleUpdateProject)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.validate")).Post("/projects/{pid}/validate", s.handleValidateProject)
				r.With(s.requirePermission(authz.ProjectRead, "project.refs")).Get("/projects/{pid}/refs", s.handleProjectRefs)
				r.With(s.requirePermission(authz.ProjectRead, "project.dockerfiles")).Get("/projects/{pid}/dockerfiles", s.handleProjectDockerfiles)
				r.With(s.requirePermission(authz.ProjectRead, "project.images")).Get("/projects/{pid}/images", s.handleListProjectImages)
				r.With(s.requirePermission(authz.ProjectRead, "project.environments.read")).Get("/projects/{pid}/environments", s.handleListEnvironments)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.environments.update")).Put("/projects/{pid}/environments", s.handleReplaceEnvironments)
				r.With(s.requirePermission(authz.ProjectRead, "project.auto_deploy_rules.read")).Get("/projects/{pid}/auto-deploy-rules", s.handleListAutoDeployRules)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.auto_deploy_rules.update")).Post("/projects/{pid}/auto-deploy-rules", s.handleCreateAutoDeployRule)
				r.With(s.requirePermission(authz.ProjectRead, "project.auto_deploy_rules.preview")).Post("/projects/{pid}/auto-deploy-rules/preview", s.handlePreviewAutoDeployRule)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.auto_deploy_rules.update")).Put("/projects/{pid}/auto-deploy-rules/{rid}", s.handleUpdateAutoDeployRule)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.auto_deploy_rules.update")).Delete("/projects/{pid}/auto-deploy-rules/{rid}", s.handleDeleteAutoDeployRule)
				r.With(s.requirePermission(authz.DeploymentCreate, "deployment.promote")).Post("/projects/{pid}/environments/{name}/promote", s.handlePromoteEnvironment)
				r.With(s.requirePermission(authz.DeploymentRead, "deployment.approval.list")).Get("/projects/{pid}/approvals", s.handleListApprovals)
				r.With(s.requirePermission(authz.DeploymentApprove, "deployment.approval.approve")).Post("/projects/{pid}/approvals/{aid}/approve", s.handleApproveApproval)
				r.With(s.requirePermission(authz.DeploymentApprove, "deployment.approval.reject")).Post("/projects/{pid}/approvals/{aid}/reject", s.handleRejectApproval)
				r.With(s.requirePermission(authz.DeploymentCreate, "deployment.approval.cancel")).Post("/projects/{pid}/approvals/{aid}/cancel", s.handleCancelApproval)
				r.With(s.requirePermission(authz.DeploymentCreate, "deployment.approval.remind")).Post("/projects/{pid}/approvals/{aid}/remind", s.handleRemindApproval)
				r.With(s.requirePermission(authz.DeploymentConfirm, "deployment.approval.execute")).Post("/projects/{pid}/approvals/{aid}/execute", s.handleExecuteApproval)
				r.With(s.requirePermission(authz.ProjectRead, "project.previews.read")).Get("/projects/{pid}/previews", s.handleListProjectPreviews)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.previews.close")).Post("/projects/{pid}/previews/{prid}/close", s.handleCloseProjectPreview)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.previews.renew")).Post("/projects/{pid}/previews/{prid}/renew", s.handleRenewProjectPreview)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.previews.gate")).Post("/projects/{pid}/previews/{prid}/gate/refresh", s.handleRefreshProjectPreviewGate)
				r.With(s.requirePermission(authz.ProjectRead, "project.webhook.read")).Get("/projects/{pid}/webhook", s.handleGetProjectWebhook)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.webhook.update")).Put("/projects/{pid}/webhook", s.handleUpdateProjectWebhook)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.webhook.rotate")).Post("/projects/{pid}/webhook/rotate", s.handleRotateProjectWebhook)
				r.With(s.requirePermission(authz.ProjectUpdate, "project.webhook.delete")).Delete("/projects/{pid}/webhook", s.handleDeleteProjectWebhook)
				r.With(s.requirePermission(authz.DataTaskRead, "data_task.list")).Get("/projects/{pid}/data-tasks", s.handleListDataTasks)
				r.With(s.requirePermission(authz.DataTaskManage, "data_task.create")).Post("/projects/{pid}/data-tasks", s.handleCreateDataTask)
				r.With(s.requirePermission(authz.DataTaskManage, "data_task.update")).Patch("/projects/{pid}/data-tasks/{tid}", s.handleUpdateDataTask)
				r.With(s.requirePermission(authz.DataTaskManage, "data_task.delete")).Delete("/projects/{pid}/data-tasks/{tid}", s.handleDeleteDataTask)
				r.With(s.requirePermission(authz.DataTaskRun, "data_task.run")).Post("/projects/{pid}/data-tasks/{tid}/run", s.handleRunDataTask)
				r.With(s.requirePermission(authz.DataTaskRead, "data_task.run.read")).Get("/projects/{pid}/data-tasks/{tid}/runs/{rid}", s.handleGetDataTaskRun)
				r.With(s.requirePermission(authz.DataTaskRun, "data_task.rollback")).Post("/projects/{pid}/data-tasks/{tid}/runs/{rid}/rollback", s.handleRollbackDataTaskRun)
				r.With(s.requirePermission(authz.ProjectRead, "build.list")).Get("/projects/{pid}/builds", s.handleListProjectBuilds)
				r.With(s.requirePermission(authz.BuildTrigger, "build.create")).Post("/projects/{pid}/builds", s.handleCreateBuild)
				r.With(s.requirePermission(authz.ProjectBuild, "spec.generate")).Post("/projects/{pid}/specs/generate", s.handleGenerateSpec)

				r.With(s.requirePermission(authz.AuditRead, "audit.list")).Get("/audit-events", s.handleListAuditEvents)
				r.With(s.requirePermission(authz.AuditRead, "audit.export")).Get("/audit/export", s.handleExportAuditEvents)
			})

			r.Get("/builds/{bid}", s.handleGetBuild)
			r.Get("/builds/{bid}/artifacts/{aid}/attestation", s.handleArtifactAttestation)
			r.Get("/builds/{bid}/logs", s.handleBuildLogs)
			r.Post("/builds/{bid}/cancel", s.handleCancelBuild)

			r.With(s.requirePlatformAdmin).Get("/users", s.handleListUsers)
			r.With(s.requirePlatformAdmin).Post("/users/{uid}/reset-password", s.handleAdminResetPassword)
			r.With(s.requirePlatformAdmin).Patch("/users/{uid}/status", s.handleAdminUpdateUserStatus)
			r.With(s.requirePlatformAdmin).Post("/runners/{rid}/token", s.handleIssueRunnerToken)
			r.With(s.requirePlatformAdmin).Delete("/runners/{rid}/token", s.handleRevokeRunnerToken)

			r.With(s.requirePlatformAdmin).Get("/self", s.handleSelfStatus)
			r.With(s.requirePlatformAdmin).Post("/self/upgrades/plan", s.handleSelfPlan)
			r.With(s.requirePlatformAdmin).Get("/self/upgrades", s.handleSelfList)
			r.With(s.requirePlatformAdmin).Get("/self/upgrades/{id}", s.handleSelfGet)
			r.With(s.requirePlatformAdmin).Post("/self/upgrades/{id}/confirm", s.handleSelfConfirm)
			r.With(s.requirePlatformAdmin).Post("/self/upgrades/{id}/abort", s.handleSelfAbort)

			// 系统设置：仅平台管理员；secret 只写不读。
			r.With(s.requirePlatformAdmin).Get("/system/settings", s.handleGetSystemSettings)
			r.With(s.requirePlatformAdmin).Put("/system/settings", s.handleUpdateSystemSettings)
			r.With(s.requirePlatformAdmin, s.rateLimit("system-test-email", 5, time.Minute)).
				Post("/system/settings/test-email", s.handleTestSystemEmail)
			r.With(s.requirePlatformAdmin, s.rateLimit("system-test-ai", 5, time.Minute)).
				Post("/system/settings/test-ai", s.handleTestSystemAI)

			r.Get("/specs/{spec_id}", s.handleGetSpec)
			r.Patch("/specs/{spec_id}", s.handlePatchSpec)
			r.Post("/specs/{spec_id}/confirm", s.handleConfirmSpec)
			r.Get("/plans/{plan_hash}", s.handleGetPlan)
			r.Get("/plans/{plan_hash}/manifest", s.handlePlanManifest)

			r.Post("/plans/{plan_hash}/deploy", s.handleDeployPlan)
			r.Get("/deployments/{did}", s.handleGetDeployment)
			r.Get("/deployments/{did}/logs", s.handleDeploymentLogs)
			r.Get("/deployments/{did}/status", s.handleDeploymentStatus)
			r.Get("/deployments/{did}/diagnostics", s.handleDeploymentDiagnostics)
			r.Get("/deployments/{did}/pods/{pod}/logs", s.handleDeploymentPodLogs)
			r.Get("/deployments/{did}/manifest", s.handleDeploymentManifest)
			r.Get("/deployments/{did}/live-manifest", s.handleDeploymentLiveManifest)
			r.Post("/deployments/{did}/rollback", s.handleRollbackDeployment)
			r.Post("/deployments/{did}/retry", s.handleRetryDeployment)
			r.Get("/spaces/{sid}/projects/{pid}/deployments", s.handleListDeployments)

			// 通知订阅：空间级与项目级渠道；webhook 加签密钥只写不读。
			r.Get("/spaces/{sid}/notifications", s.handleListNotificationChannels)
			r.Post("/spaces/{sid}/notifications", s.handleCreateNotificationChannel)
			r.Patch("/spaces/{sid}/notifications/{cid}", s.handleUpdateNotificationChannel)
			r.Delete("/spaces/{sid}/notifications/{cid}", s.handleDeleteNotificationChannel)
			r.Post("/spaces/{sid}/notifications/{cid}/test", s.handleTestNotificationChannel)
		})
	})

	return r
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "reason": "database"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.build)
}

func (s *Server) handleConsoleAsset(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := consoleAssets.ReadFile(name)
		if err != nil {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}
}

// handleCLIAsset 返回 CLI 文档与安装脚本，并把当前版本与控制面公开地址渲染进内容。
func (s *Server) handleCLIAsset(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := consoleAssets.ReadFile(name)
		if err != nil {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		version := strings.TrimPrefix(strings.TrimSpace(s.build.Version), "v")
		rendered := strings.ReplaceAll(string(body), "{{VERSION}}", version)
		rendered = strings.ReplaceAll(rendered, "{{PUBLIC_URL}}", s.publicBaseURL(r))
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(rendered))
	}
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic recovered", "request_id", middleware.GetReqID(r.Context()), "panic", rec)
				writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// observeHTTPMetrics 只记录 chi 路由模板，避免把实体 ID、邀请 token 等写入标签。
func (s *Server) observeHTTPMetrics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if s.metrics == nil {
			return
		}
		route := "unmatched"
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			if pattern := strings.TrimSpace(rctx.RoutePattern()); pattern != "" {
				route = pattern
			}
		}
		if route == "/metrics" {
			return
		}
		s.metrics.ObserveHTTP(route, r.Method, ww.Status(), time.Since(start))
	})
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)

		actor := ""
		if u := userFrom(r.Context()); u != nil {
			actor = u.ID.String()
		}
		// 邀请 token 属于一次性凭证，访问日志只保留路由模板。
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/v1/invitations/") {
			path = "/api/v1/invitations/{token}"
		}
		s.log.Info("http request",
			"request_id", middleware.GetReqID(r.Context()),
			"method", r.Method,
			"path", path,
			"status", ww.Status(),
			"bytes", ww.BytesWritten(),
			"duration_ms", time.Since(start).Milliseconds(),
			"actor_id", actor,
		)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		if reqID := middleware.GetReqID(r.Context()); reqID != "" {
			w.Header().Set("X-Request-Id", reqID)
		}
		if s.build.Version != "" {
			w.Header().Set("X-Server-Version", s.build.Version)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			ct := r.Header.Get("Content-Type")
			if !strings.HasPrefix(strings.ToLower(ct), "application/json") {
				writeError(w, r, http.StatusUnsupportedMediaType, CodeUnsupportedMedia,
					"写操作必须使用 application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type ctxRunnerBinding struct{}

func boundRunnerID(r *http.Request) string {
	value, _ := r.Context().Value(ctxRunnerBinding{}).(string)
	return value
}

func (s *Server) requireRunner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Runner-Token")
		if got == "" {
			if s.cfg.RunnerToken == "" {
				writeError(w, r, http.StatusServiceUnavailable, CodeInternal, "Runner 未配置")
				return
			}
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "Runner 认证失败")
			return
		}
		// 兼容部署级共享 Token（Helm/旧 Runner）；若配置了共享 Token 且匹配则完成认证。
		if s.cfg.RunnerToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.RunnerToken)) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		// 单 Runner 独立 Token：只保存哈希；验证成功后绑定 Runner 身份，后续 handler 强制校验。
		runner, err := s.store.VerifyRunnerToken(r.Context(), hashRunnerToken(got), s.now())
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "Runner 认证失败")
				return
			}
			s.log.Error("verify runner token failed", "error", err)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
			return
		}
		ctx := context.WithValue(r.Context(), ctxRunnerBinding{}, runner.ID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token != "" && strings.HasPrefix(token, agentTokenPrefix) {
			agentToken, status, code, msg := s.authenticateAgentToken(r, token)
			if status != 0 {
				writeError(w, r, status, code, msg)
				return
			}
			s.withAgentAuth(next, agentToken).ServeHTTP(w, r)
			return
		}
		if token == "" {
			if c, err := r.Cookie(sessionCookie); err == nil {
				token = c.Value
			}
		}
		if token == "" {
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "请先登录")
			return
		}
		st, err := s.sessions.Verify(token, s.now().Unix())
		if err != nil {
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "会话无效或已过期")
			return
		}
		uid, err := uuid.Parse(st.UserID)
		if err != nil {
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "会话载荷非法")
			return
		}
		user, err := s.store.GetUser(r.Context(), uid)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if user.Status != "ACTIVE" {
			writeError(w, r, http.StatusForbidden, CodeAccountDisabled, "账号已禁用")
			return
		}
		// 修改密码后，修改前签发的旧会话立即失效；修改响应会重新签发当前会话。
		if user.PasswordChangedAt != nil && st.IssuedAt < user.PasswordChangedAt.Unix() {
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "密码已修改，请重新登录")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUser, &user)
		ctx = context.WithValue(ctx, ctxPrincipal, &principal{user: &user, method: r.Method})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requirePermission(perm, action string) func(http.Handler) http.Handler {
	return s.requireAnyPermission([]string{perm}, action)
}

// requireAnyPermission 要求至少具备一个权限；owner 由 authz.Has bypass。
func (s *Server) requireAnyPermission(perms []string, action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := principalFrom(r.Context())
			if p == nil {
				writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "请先登录")
				return
			}
			sid, err := uuid.Parse(chi.URLParam(r, "sid"))
			if err != nil {
				writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
				return
			}
			if p.isAgent() {
				token := p.token
				if token.SpaceID != sid {
					writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
					return
				}
				if !hasAny(perms, token.Scopes) {
					writeJSON(w, http.StatusForbidden, errorEnvelope{Error: errorBody{
						Code:                CodeAgentScopeDenied,
						Message:             "Agent Token 缺少所需 scope",
						Action:              action,
						RequiredPermissions: perms,
						RequestID:           middleware.GetReqID(r.Context()),
					}})
					return
				}
				role, err := s.store.GetRole(r.Context(), sid, token.RoleID)
				if err != nil {
					if errors.Is(err, store.ErrNotFound) {
						writePermissionForbidden(w, r, action, perms, "当前角色无权执行该操作")
						return
					}
					s.writeStoreError(w, r, err)
					return
				}
				allowed := false
				for _, perm := range perms {
					if authz.Has(role, perm) {
						allowed = true
						break
					}
				}
				if !allowed {
					writePermissionForbidden(w, r, action, perms, "当前角色无权执行该操作")
					return
				}
				if pidStr := chi.URLParam(r, "pid"); pidStr != "" {
					pid, err := uuid.Parse(pidStr)
					if err != nil || !tokenAllowsProject(token, pid) {
						writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
						return
					}
				}
				pattern := ""
				if rctx := chi.RouteContext(r.Context()); rctx != nil {
					pattern = rctx.RoutePattern()
				}
				if strings.Contains(pattern, "/environments/{name}") {
					name := chi.URLParam(r, "name")
					if !tokenAllowsEnv(token, name) {
						writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
						return
					}
				}
				cp := *p
				cp.role = &role
				ctx := context.WithValue(r.Context(), ctxPrincipal, &cp)
				ctx = context.WithValue(ctx, ctxRole, &role)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			user := userFrom(r.Context())
			if user == nil {
				writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "请先登录")
				return
			}
			m, err := s.store.GetMembership(r.Context(), sid, user.ID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					// 非本空间成员统一返回 404，避免泄露空间是否存在。
					writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
					return
				}
				s.writeStoreError(w, r, err)
				return
			}
			role, err := s.store.GetRole(r.Context(), sid, m.RoleID)
			if err != nil {
				s.writeStoreError(w, r, err)
				return
			}
			allowed := false
			for _, p := range perms {
				if authz.Has(role, p) {
					allowed = true
					break
				}
			}
			if !allowed {
				writePermissionForbidden(w, r, action, perms, "当前角色无权执行该操作")
				return
			}
			ctx := context.WithValue(r.Context(), ctxMembership, &m)
			ctx = context.WithValue(ctx, ctxRole, &role)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// requirePlatformAdmin 只允许 is_platform_admin=true 的用户访问平台自升级接口。
func (s *Server) requirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r.Context())
		if user == nil {
			writeError(w, r, http.StatusUnauthorized, CodeAuthRequired, "请先登录")
			return
		}
		if !user.IsPlatformAdmin {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "仅平台管理员可执行该操作")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func userFrom(ctx context.Context) *model.User {
	u, _ := ctx.Value(ctxUser).(*model.User)
	return u
}

func membershipFrom(ctx context.Context) *model.Membership {
	m, _ := ctx.Value(ctxMembership).(*model.Membership)
	return m
}

func roleFrom(ctx context.Context) *model.Role {
	r, _ := ctx.Value(ctxRole).(*model.Role)
	return r
}

// hasSpacePermission 用于全局资源（build/spec/plan/deployment）按所属空间做权限判定。
func (s *Server) hasSpacePermission(ctx context.Context, spaceID, userID uuid.UUID, perm string) (bool, error) {
	if p := principalFrom(ctx); p != nil && p.isAgent() {
		err := s.checkSpaceAccess(ctx, spaceID, uuid.Nil, "", false, perm)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, errAccessPermissionDenied), errors.Is(err, errAccessScopeDenied), errors.Is(err, errAccessHidden):
			return false, nil
		default:
			return false, err
		}
	}
	m, err := s.store.GetMembership(ctx, spaceID, userID)
	if err != nil {
		return false, err
	}
	role, err := s.store.GetRole(ctx, spaceID, m.RoleID)
	if err != nil {
		return false, err
	}
	return authz.Has(role, perm), nil
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodeValidation, "请求体过大")
			return false
		}
		writeError(w, r, http.StatusBadRequest, CodeValidation, "请求体不是合法 JSON 或包含未知字段")
		return false
	}
	return true
}

func pathUUID(w http.ResponseWriter, r *http.Request, name, notFoundMessage string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, notFoundMessage)
		return uuid.Nil, false
	}
	return id, true
}

func (s *Server) transition(r *http.Request, spaceID uuid.UUID, resourceType string, resourceID uuid.UUID, from, to string) {
	var actorID uuid.UUID
	if user := userFrom(r.Context()); user != nil {
		actorID = user.ID
	}
	s.transitionContext(r.Context(), spaceID, resourceType, resourceID, actorID, from, to)
}

// transitionContext 记录状态迁移；actorID 为 uuid.Nil 表示系统触发（Webhook / 自动发布）。
func (s *Server) transitionContext(ctx context.Context, spaceID uuid.UUID, resourceType string, resourceID, actorID uuid.UUID, from, to string) {
	err := s.store.InsertStateTransition(ctx, model.StateTransition{
		SpaceID:      &spaceID,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		FromState:    from,
		ToState:      to,
		ActorID:      actorPtr(actorID),
	})
	if err != nil {
		s.log.Error("write state transition failed", "resource_type", resourceType, "resource_id", resourceID, "error", err)
	}
}

func (s *Server) audit(r *http.Request, spaceID *uuid.UUID, action, resourceType, resourceID, result string) {
	var actor *uuid.UUID
	if user := userFrom(r.Context()); user != nil {
		id := user.ID
		actor = &id
	}
	s.auditAs(r, actor, spaceID, action, resourceType, resourceID, result)
}

func (s *Server) auditAs(r *http.Request, actor, spaceID *uuid.UUID, action, resourceType, resourceID, result string) {
	event := model.AuditEvent{
		SpaceID:      spaceID,
		ActorID:      actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Result:       result,
		RequestID:    middleware.GetReqID(r.Context()),
	}
	applyAgentAudit(r.Context(), &event)
	if err := s.store.InsertAuditEvent(r.Context(), event); err != nil {
		// 审计写入失败不应改变主流程结果，但必须留下错误日志。
		s.log.Error("write audit event failed", "action", action, "error", err)
	}
}

// auditContext 供后台任务（自动发布等无 HTTP 请求的场景）写审计事件。
func (s *Server) auditContext(ctx context.Context, actor, spaceID *uuid.UUID, action, resourceType, resourceID, result string) {
	event := model.AuditEvent{
		SpaceID:      spaceID,
		ActorID:      actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Result:       result,
	}
	applyAgentAudit(ctx, &event)
	if err := s.store.InsertAuditEvent(ctx, event); err != nil {
		s.log.Error("write audit event failed", "action", action, "error", err)
	}
}

// actorPtr 把可选的用户 ID 转成审计用的 actor 指针；uuid.Nil 视为系统触发。
func actorPtr(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
