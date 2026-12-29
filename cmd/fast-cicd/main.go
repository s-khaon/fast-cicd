// SPDX-License-Identifier: Apache-2.0

// fast-cicd 控制面入口：serve / migrate / version。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "time/tzdata" // 定时发布窗口需要 IANA 时区库，内嵌保证不依赖基础镜像

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/agentcli"
	"github.com/fast-cicd/fast-cicd/internal/api"
	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/retention"
	"github.com/fast-cicd/fast-cicd/internal/selfmanage/lite"
	"github.com/fast-cicd/fast-cicd/internal/settings"
	"github.com/fast-cicd/fast-cicd/internal/store"
	"github.com/fast-cicd/fast-cicd/internal/store/postgres"
)

var (
	version = "0.1.53"
	commit  = "dev"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "serve":
		if err := runServe(); err != nil {
			fmt.Fprintln(os.Stderr, "fast-cicd:", err)
			os.Exit(1)
		}
	case "migrate":
		if err := runMigrate(); err != nil {
			fmt.Fprintln(os.Stderr, "fast-cicd migrate:", err)
			os.Exit(1)
		}
		fmt.Println("migrations applied")
	case "version":
		fmt.Printf("fast-cicd %s (%s)\n", version, commit)
	case "deploy-check":
		if err := runDeployCheck(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "fast-cicd deploy-check:", err)
			os.Exit(1)
		}
	case "self-upgrade":
		code, err := runSelfUpgrade(os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "fast-cicd self-upgrade:", err)
		}
		if code != 0 {
			os.Exit(code)
		}
	case "maintenance":
		if err := runMaintenance(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "fast-cicd maintenance:", err)
			os.Exit(1)
		}
	case "auth", "project", "build", "deploy", "approval":
		os.Exit(agentcli.Run(os.Args[1:], os.Stdout, os.Stderr))
	default:
		fmt.Fprintf(os.Stderr, "usage: fast-cicd [serve|migrate|version|deploy-check|self-upgrade|maintenance|auth|project|build|deploy|approval]\n")
		os.Exit(2)
	}
}

// runDeployCheck 用本地 kubeconfig 对渲染清单做预检；默认 dry-run，不 apply。
func runDeployCheck(args []string) error {
	fs := flag.NewFlagSet("deploy-check", flag.ContinueOnError)
	kubeconfig := fs.String("kubeconfig", os.Getenv("FAST_CICD_KUBECONFIG"), "kubeconfig 路径")
	namespace := fs.String("namespace", "", "覆盖清单中的 namespace")
	manifestPath := fs.String("manifest", "", "渲染清单路径")
	apply := fs.Bool("apply", false, "预检通过后执行 server-side apply 并等待 rollout")
	timeout := fs.Duration("timeout", 5*time.Minute, "rollout 超时")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *manifestPath == "" {
		return errors.New("--manifest 必填")
	}
	payload, err := kube.LoadKubeconfigFile(*kubeconfig)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		return fmt.Errorf("读取清单失败: %w", err)
	}
	in, err := deploy.InspectManifest(manifest)
	if err != nil {
		return err
	}
	if *namespace != "" {
		in.Namespace = *namespace
	}
	cluster, err := deploy.NewKubeCluster(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout+30*time.Second)
	defer cancel()
	preflight, err := cluster.Preflight(ctx, in)
	if err != nil {
		return err
	}
	result := map[string]any{
		"dry_run":   !*apply,
		"preflight": preflight,
		"app":       in.AppName,
		"namespace": in.Namespace,
	}
	if *apply {
		if err := cluster.Apply(ctx, in.Namespace, manifest); err != nil {
			return err
		}
		rollout, err := cluster.WaitRollout(ctx, in.Namespace, in.AppName, *timeout, 2*time.Second)
		if err != nil {
			return err
		}
		result["rollout"] = rollout
	}
	body, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println(string(body))
	return nil
}

// maintenanceStage 描述一类数据的保留期清理结果。
type maintenanceStage struct {
	Days    int    `json:"days"`
	Cutoff  string `json:"cutoff,omitempty"`
	Matched int64  `json:"matched,omitempty"`
	Deleted int64  `json:"deleted"`
	Oldest  string `json:"oldest,omitempty"`
	Newest  string `json:"newest,omitempty"`
}

type maintenanceReport struct {
	DryRun     bool             `json:"dry_run"`
	Actor      string           `json:"actor"`
	Audit      maintenanceStage `json:"audit"`
	BuildLog   maintenanceStage `json:"build_log"`
	Approval   maintenanceStage `json:"approval"`
	AutoDeploy maintenanceStage `json:"auto_deploy_attempt"`
}

type retentionPurgeDetail struct {
	Deleted int64  `json:"deleted"`
	Oldest  string `json:"oldest"`
	Newest  string `json:"newest"`
	Before  string `json:"before"`
	Days    int    `json:"days"`
	Actor   string `json:"actor"`
}

// runMaintenance 按系统配置的保留期清理 audit_event、build_log、已结束审批与自动发布尝试记录。
// 审计清理在删除的同一事务内写入审计留痕；0 天表示不清理。
func runMaintenance(args []string) error {
	fs := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	dbURL := fs.String("database-url", os.Getenv("FAST_CICD_DATABASE_URL"), "数据库连接串")
	auditDays := fs.Int("audit-days", -1, "覆盖 retention.audit_days；0 表示不清理")
	buildLogDays := fs.Int("build-log-days", -1, "覆盖 retention.build_log_days；0 表示不清理")
	approvalDays := fs.Int("approval-days", -1, "覆盖 retention.approval_days；0 表示不清理")
	autoDeployDays := fs.Int("auto-deploy-days", -1, "覆盖 retention.auto_deploy_days；0 表示不清理")
	dryRun := fs.Bool("dry-run", false, "只统计将清理的行数，不删除")
	actorFlag := fs.String("actor", "", "执行者标识，默认 cli:<当前系统用户>")
	actorEmail := fs.String("actor-email", "", "可选：关联平台用户邮箱，作为审计 actor_id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbURL == "" {
		return errors.New("FAST_CICD_DATABASE_URL 或 --database-url 未配置")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	st, err := postgres.New(ctx, *dbURL)
	if err != nil {
		return err
	}
	defer st.Close()

	// 维护命令只读取非 secret 的 retention.* 设置，因此不需要加密器。
	settingSvc := settings.New(st, nil, nil)
	if *auditDays < 0 {
		*auditDays, err = settingSvc.Int(ctx, settings.KeyRetentionAuditDays)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", settings.KeyRetentionAuditDays, err)
		}
	}
	if *buildLogDays < 0 {
		*buildLogDays, err = settingSvc.Int(ctx, settings.KeyRetentionBuildLogDays)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", settings.KeyRetentionBuildLogDays, err)
		}
	}
	if *approvalDays < 0 {
		*approvalDays, err = settingSvc.Int(ctx, settings.KeyRetentionApprovalDays)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", settings.KeyRetentionApprovalDays, err)
		}
	}
	if *autoDeployDays < 0 {
		*autoDeployDays, err = settingSvc.Int(ctx, settings.KeyRetentionAutoDeployDays)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", settings.KeyRetentionAutoDeployDays, err)
		}
	}
	if err := retention.ValidateDays(*auditDays); err != nil {
		return fmt.Errorf("审计保留期: %w", err)
	}
	if err := retention.ValidateDays(*buildLogDays); err != nil {
		return fmt.Errorf("构建日志保留期: %w", err)
	}
	if err := retention.ValidateDays(*approvalDays); err != nil {
		return fmt.Errorf("审批保留期: %w", err)
	}
	if err := retention.ValidateDays(*autoDeployDays); err != nil {
		return fmt.Errorf("自动发布尝试保留期: %w", err)
	}

	actor := strings.TrimSpace(*actorFlag)
	if actor == "" {
		actor = "cli:" + defaultOSUser()
	}
	if len(actor) > 200 {
		actor = actor[:200]
	}
	var actorID *uuid.UUID
	if email := strings.ToLower(strings.TrimSpace(*actorEmail)); email != "" {
		user, err := st.GetUserByEmail(ctx, email)
		if err != nil {
			return fmt.Errorf("关联审计执行者失败: %w", err)
		}
		actorID = &user.ID
		actor = user.Email
	}

	now := time.Now().UTC()
	auditCutoff, auditOn := retention.Cutoff(now, *auditDays)
	buildCutoff, buildOn := retention.Cutoff(now, *buildLogDays)
	approvalCutoff, approvalOn := retention.Cutoff(now, *approvalDays)
	autoDeployCutoff, autoDeployOn := retention.Cutoff(now, *autoDeployDays)
	report := maintenanceReport{
		DryRun: *dryRun,
		Actor:  actor,
		Audit:  maintenanceStage{Days: *auditDays},
		BuildLog: maintenanceStage{
			Days: *buildLogDays,
		},
		Approval:   maintenanceStage{Days: *approvalDays},
		AutoDeploy: maintenanceStage{Days: *autoDeployDays},
	}
	if auditOn {
		report.Audit.Cutoff = auditCutoff.Format(time.RFC3339)
	}
	if buildOn {
		report.BuildLog.Cutoff = buildCutoff.Format(time.RFC3339)
	}
	if approvalOn {
		report.Approval.Cutoff = approvalCutoff.Format(time.RFC3339)
	}
	if autoDeployOn {
		report.AutoDeploy.Cutoff = autoDeployCutoff.Format(time.RFC3339)
	}

	if *dryRun {
		if auditOn {
			n, err := st.CountAuditEventsBefore(ctx, auditCutoff)
			if err != nil {
				return fmt.Errorf("统计审计事件失败: %w", err)
			}
			report.Audit.Matched = n
		}
		if buildOn {
			n, err := st.CountBuildLogsBefore(ctx, buildCutoff)
			if err != nil {
				return fmt.Errorf("统计构建日志失败: %w", err)
			}
			report.BuildLog.Matched = n
		}
		if approvalOn {
			n, err := st.CountApprovalRequestsBefore(ctx, approvalCutoff)
			if err != nil {
				return fmt.Errorf("统计审批请求失败: %w", err)
			}
			report.Approval.Matched = n
		}
		if autoDeployOn {
			n, err := st.CountAutoDeployAttemptsBefore(ctx, autoDeployCutoff)
			if err != nil {
				return fmt.Errorf("统计自动发布尝试失败: %w", err)
			}
			report.AutoDeploy.Matched = n
		}
		return printMaintenanceReport(report)
	}

	if auditOn {
		stats, err := st.PurgeAuditEventsBefore(ctx, auditCutoff, func(stats store.PurgeStats) model.AuditEvent {
			detail := retentionPurgeDetail{
				Deleted: stats.Deleted,
				Oldest:  stats.Oldest.UTC().Format(time.RFC3339),
				Newest:  stats.Newest.UTC().Format(time.RFC3339),
				Before:  auditCutoff.Format(time.RFC3339),
				Days:    *auditDays,
				Actor:   actor,
			}
			raw, _ := json.Marshal(detail)
			return model.AuditEvent{
				ActorID:      actorID,
				Action:       "audit.retention.purge",
				ResourceType: "audit_event",
				ResourceID:   string(raw),
				Result:       "SUCCESS",
			}
		})
		if err != nil {
			return fmt.Errorf("清理审计事件失败: %w", err)
		}
		report.Audit.Deleted = stats.Deleted
		report.Audit.Oldest = optionalTime(stats.Oldest)
		report.Audit.Newest = optionalTime(stats.Newest)
	}

	if buildOn {
		stats, err := st.PurgeBuildLogsBefore(ctx, buildCutoff)
		if err != nil {
			return fmt.Errorf("清理构建日志失败: %w", err)
		}
		report.BuildLog.Deleted = stats.Deleted
		report.BuildLog.Oldest = optionalTime(stats.Oldest)
		report.BuildLog.Newest = optionalTime(stats.Newest)
		if stats.Deleted > 0 {
			detail := retentionPurgeDetail{
				Deleted: stats.Deleted,
				Oldest:  stats.Oldest.UTC().Format(time.RFC3339),
				Newest:  stats.Newest.UTC().Format(time.RFC3339),
				Before:  buildCutoff.Format(time.RFC3339),
				Days:    *buildLogDays,
				Actor:   actor,
			}
			raw, _ := json.Marshal(detail)
			if err := st.InsertAuditEvent(ctx, model.AuditEvent{
				ActorID:      actorID,
				Action:       "build_log.retention.purge",
				ResourceType: "build_log",
				ResourceID:   string(raw),
				Result:       "SUCCESS",
			}); err != nil {
				return fmt.Errorf("写入构建日志清理审计失败: %w", err)
			}
		}
	}
	if approvalOn {
		stats, err := st.PurgeApprovalRequestsBefore(ctx, approvalCutoff)
		if err != nil {
			return fmt.Errorf("清理审批请求失败: %w", err)
		}
		report.Approval.Deleted = stats.Deleted
		report.Approval.Oldest = optionalTime(stats.Oldest)
		report.Approval.Newest = optionalTime(stats.Newest)
		if stats.Deleted > 0 {
			detail := retentionPurgeDetail{
				Deleted: stats.Deleted,
				Oldest:  stats.Oldest.UTC().Format(time.RFC3339),
				Newest:  stats.Newest.UTC().Format(time.RFC3339),
				Before:  approvalCutoff.Format(time.RFC3339),
				Days:    *approvalDays,
				Actor:   actor,
			}
			raw, _ := json.Marshal(detail)
			if err := st.InsertAuditEvent(ctx, model.AuditEvent{
				ActorID:      actorID,
				Action:       "environment_approval.retention.purge",
				ResourceType: "environment_approval",
				ResourceID:   string(raw),
				Result:       "SUCCESS",
			}); err != nil {
				return fmt.Errorf("写入审批清理审计失败: %w", err)
			}
		}
	}
	if autoDeployOn {
		stats, err := st.PurgeAutoDeployAttemptsBefore(ctx, autoDeployCutoff)
		if err != nil {
			return fmt.Errorf("清理自动发布尝试失败: %w", err)
		}
		report.AutoDeploy.Deleted = stats.Deleted
		report.AutoDeploy.Oldest = optionalTime(stats.Oldest)
		report.AutoDeploy.Newest = optionalTime(stats.Newest)
		if stats.Deleted > 0 {
			detail := retentionPurgeDetail{
				Deleted: stats.Deleted,
				Oldest:  stats.Oldest.UTC().Format(time.RFC3339),
				Newest:  stats.Newest.UTC().Format(time.RFC3339),
				Before:  autoDeployCutoff.Format(time.RFC3339),
				Days:    *autoDeployDays,
				Actor:   actor,
			}
			raw, _ := json.Marshal(detail)
			if err := st.InsertAuditEvent(ctx, model.AuditEvent{
				ActorID:      actorID,
				Action:       "auto_deploy_attempt.retention.purge",
				ResourceType: "auto_deploy_attempt",
				ResourceID:   string(raw),
				Result:       "SUCCESS",
			}); err != nil {
				return fmt.Errorf("写入自动发布尝试清理审计失败: %w", err)
			}
		}
	}
	return printMaintenanceReport(report)
}

func printMaintenanceReport(report maintenanceReport) error {
	body, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(body))
	return nil
}

func optionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func defaultOSUser() string {
	for _, key := range []string{"USER", "LOGNAME"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return "unknown"
}

func newLogger(level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
}

func runMigrate() error {
	dbURL := os.Getenv("FAST_CICD_DATABASE_URL")
	if dbURL == "" {
		return errors.New("FAST_CICD_DATABASE_URL 未配置")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Helm initContainer 可能在 PostgreSQL 就绪前启动，这里做有限重试。
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := postgres.Migrate(ctx, dbURL)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		fmt.Fprintln(os.Stderr, "database not ready, retrying migration...")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func connectStore(ctx context.Context, dbURL string, log *slog.Logger) (*postgres.Postgres, error) {
	deadline := time.Now().Add(60 * time.Second)
	for {
		st, err := postgres.New(ctx, dbURL)
		if err == nil {
			return st, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		log.Warn("waiting for database", "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func runServe() error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)
	serverOverrides, err := kube.ConfiguredServerOverrides()
	if err != nil {
		return fmt.Errorf("解析 FAST_CICD_KUBE_SERVER_OVERRIDES: %w", err)
	}
	for _, override := range serverOverrides {
		log.Info("kube api server override enabled", "from", override.From, "to", override.To)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := connectStore(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := bootstrapAdmin(ctx, st, cfg, log); err != nil {
		return fmt.Errorf("初始化管理员: %w", err)
	}

	server, err := api.New(cfg, st, log, api.BuildInfo{Version: version, Commit: commit})
	if err != nil {
		return err
	}
	server.StartSelfReconciler(ctx)
	server.StartDeploymentReconciler(ctx)
	server.StartBuildReconciler(ctx)
	server.StartDeployWindowScheduler(ctx)
	server.StartApprovalExpiryScheduler(ctx)
	server.StartRateLimitCleanupScheduler(ctx)
	server.StartPreviewExpiryScheduler(ctx)

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// 生成 AppSpec 需要拉取源码快照（可能 30s+），部署日志使用 SSE 流式输出，
		// 不能设置固定写超时；请求生命周期由客户端断开与 context 超时控制。
		WriteTimeout: 0,
		IdleTimeout:  60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("fast-cicd started", "addr", cfg.Addr, "version", version, "commit", commit)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

// bootstrapAdmin 仅在库中没有用户时创建初始管理员，并确保其拥有个人空间。
func bootstrapAdmin(ctx context.Context, st store.Store, cfg config.Config, log *slog.Logger) error {
	if cfg.BootstrapEmail == "" {
		return nil
	}
	count, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}

	var user model.User
	if count == 0 {
		hash, err := auth.HashPassword(cfg.BootstrapSecret)
		if err != nil {
			return err
		}
		user, err = st.CreateUser(ctx, store.CreateUserParams{
			Email:        cfg.BootstrapEmail,
			PasswordHash: hash,
			DisplayName:  "Administrator",
		})
		if err != nil {
			// 多副本同时启动时另一个副本可能已创建；冲突后按邮箱读取，保持幂等。
			if !errors.Is(err, store.ErrConflict) {
				return err
			}
			user, err = st.GetUserByEmail(ctx, cfg.BootstrapEmail)
			if err != nil {
				return err
			}
			log.Info("bootstrap admin created by another replica", "email", user.Email)
		} else {
			log.Info("bootstrap admin created", "email", user.Email)
		}
	} else {
		user, err = st.GetUserByEmail(ctx, cfg.BootstrapEmail)
		if err != nil {
			// 已有用户但引导邮箱不存在：不静默创建第二个管理员。
			log.Warn("bootstrap skipped: user table is not empty and bootstrap email not found")
			return nil
		}
	}

	// bootstrap 邮箱始终是平台管理员，避免自升级功能被锁死。
	if !user.IsPlatformAdmin {
		user, err = st.SetUserPlatformAdmin(ctx, user.ID, true)
		if err != nil {
			return err
		}
		log.Info("bootstrap admin granted platform admin", "email", user.Email)
	}

	spaces, err := st.ListSpacesForUser(ctx, user.ID)
	if err != nil {
		return err
	}
	if len(spaces) > 0 {
		return nil
	}
	// slug 由用户 ID 推导，配合 0012 的 personal 唯一索引：多副本竞争时只有一个成功，
	// 其他副本通过冲突分支读取已创建的空间，不会产生重复个人空间。
	slug := "personal-" + strings.ToLower(user.ID.String()[:8])
	for attempt := 0; attempt < 3; attempt++ {
		space, err := st.CreateSpaceWithOwner(ctx, "Personal", slug, model.SpacePersonal, user.ID)
		if err == nil {
			log.Info("personal space created", "space_id", space.ID)
			return nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
		spaces, listErr := st.ListSpacesForUser(ctx, user.ID)
		if listErr != nil {
			return listErr
		}
		if len(spaces) > 0 {
			log.Info("personal space already created by another replica", "space_id", spaces[0].ID)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("创建个人空间冲突且未找到已存在空间，请检查数据库唯一约束")
}

// runSelfUpgrade 是自升级 Job 与平台管理员授权入口。
// image 子命令只在升级 Job Pod 内执行；Pod 外会因缺少 in-cluster 凭据被明确拒绝。
func runSelfUpgrade(args []string) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("需要子命令 image、grant 或 revoke")
	}
	switch args[0] {
	case "image":
		return runSelfUpgradeImage()
	case "grant":
		return runSelfUpgradeAdmin(args[1:], true)
	case "revoke":
		return runSelfUpgradeAdmin(args[1:], false)
	default:
		return 2, fmt.Errorf("未知子命令 %q", args[0])
	}
}

func runSelfUpgradeImage() (int, error) {
	raw := os.Getenv(lite.EnvPlan)
	if raw == "" {
		return lite.ExitPrecondition, errors.New("FAST_CICD_LITE_PLAN 未配置")
	}
	plan, err := lite.ParsePlan(raw)
	if err != nil {
		return lite.ExitPrecondition, err
	}
	if id := os.Getenv(lite.EnvUpgradeID); id != "" && id != plan.UpgradeID.String() {
		return lite.ExitPrecondition, errors.New("upgrade id 与计划不一致")
	}
	if ns := os.Getenv(lite.EnvNamespace); ns != "" && ns != plan.Namespace {
		return lite.ExitPrecondition, errors.New("namespace 与计划不一致")
	}
	if dep := os.Getenv(lite.EnvDeployment); dep != "" && dep != plan.Deployment {
		return lite.ExitPrecondition, errors.New("deployment 与计划不一致")
	}
	if err := plan.Validate(); err != nil {
		return lite.ExitPrecondition, err
	}
	client, err := kube.InClusterClientset(kube.SelfUpgraderUserAgent)
	if err != nil {
		return lite.ExitPrecondition, fmt.Errorf("self-upgrade image 只能在升级 Job Pod 内执行: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lite.PlanTimeoutOrDefault(plan)+5*time.Minute)
	defer cancel()
	res := lite.Run(ctx, lite.RunOptions{Client: client, Plan: plan})
	if res.ErrorCode != "" {
		return res.ExitCode, fmt.Errorf("%s: %s", res.ErrorCode, res.Message)
	}
	return res.ExitCode, nil
}

func runSelfUpgradeAdmin(args []string, grant bool) (int, error) {
	fs := flag.NewFlagSet("self-upgrade admin", flag.ContinueOnError)
	email := fs.String("email", "", "平台管理员邮箱")
	dbURL := fs.String("database-url", os.Getenv("FAST_CICD_DATABASE_URL"), "数据库连接串")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	emailValue := strings.ToLower(strings.TrimSpace(*email))
	if emailValue == "" {
		return 2, errors.New("--email 必填")
	}
	if *dbURL == "" {
		return 2, errors.New("FAST_CICD_DATABASE_URL 或 --database-url 未配置")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := postgres.New(ctx, *dbURL)
	if err != nil {
		return 1, err
	}
	defer st.Close()
	user, err := st.GetUserByEmail(ctx, emailValue)
	if err != nil {
		return 1, err
	}
	updated, err := st.SetUserPlatformAdmin(ctx, user.ID, grant)
	if err != nil {
		return 1, err
	}
	action := "grant"
	if !grant {
		action = "revoke"
	}
	fmt.Printf("%s is_platform_admin=%t (%s)\n", updated.Email, updated.IsPlatformAdmin, action)
	return 0, nil
}
