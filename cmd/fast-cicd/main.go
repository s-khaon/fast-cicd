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
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/api"
	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
	"github.com/fast-cicd/fast-cicd/internal/store/postgres"
)

var (
	version = "0.1.1"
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
	default:
		fmt.Fprintf(os.Stderr, "usage: fast-cicd [serve|migrate|version|deploy-check]\n")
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

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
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
			return err
		}
		log.Info("bootstrap admin created", "email", user.Email)
	} else {
		user, err = st.GetUserByEmail(ctx, cfg.BootstrapEmail)
		if err != nil {
			// 已有用户但引导邮箱不存在：不静默创建第二个管理员。
			log.Warn("bootstrap skipped: user table is not empty and bootstrap email not found")
			return nil
		}
	}

	spaces, err := st.ListSpacesForUser(ctx, user.ID)
	if err != nil {
		return err
	}
	if len(spaces) > 0 {
		return nil
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Personal", "personal-"+uuid.NewString()[:8], model.SpacePersonal, user.ID)
	if err != nil {
		return err
	}
	log.Info("personal space created", "space_id", space.ID)
	return nil
}
