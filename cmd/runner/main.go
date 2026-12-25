// SPDX-License-Identifier: Apache-2.0

// fast-cicd-runner 是 rootless BuildKit 构建执行器，采用 pull 模型领取任务。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/runner"
)

var (
	version = "0.1.41"
	commit  = "dev"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("fast-cicd-runner %s (%s)\n", version, commit)
		return
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel()}))
	slog.SetDefault(log)

	cfg := runner.Config{
		ControlPlaneURL:   strings.TrimSpace(os.Getenv("FAST_CICD_CONTROL_PLANE_URL")),
		Token:             os.Getenv("FAST_CICD_RUNNER_TOKEN"),
		RunnerID:          runnerID(),
		Version:           version,
		WorkDir:           strings.TrimSpace(os.Getenv("FAST_CICD_RUNNER_WORKDIR")),
		BuildkitdBin:      envOr("FAST_CICD_BUILDKITD_BIN", "buildkitd"),
		BuildctlBin:       envOr("FAST_CICD_BUILDCTL_BIN", "buildctl"),
		BuildkitConfig:    strings.TrimSpace(os.Getenv("FAST_CICD_BUILDKIT_CONFIG")),
		RegistryInsecure:  envBool("FAST_CICD_REGISTRY_INSECURE"),
		RegistryMirrors:   parseMirrors(os.Getenv("FAST_CICD_REGISTRY_MIRRORS")),
		BuildProxyHTTP:    strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_PROXY_HTTP")),
		BuildProxyHTTPS:   strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_PROXY_HTTPS")),
		BuildProxyAll:     strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_PROXY_ALL")),
		BuildProxyNoProxy: strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_PROXY_NO_PROXY")),
		BuildkitRoot:      strings.TrimSpace(os.Getenv("FAST_CICD_BUILDKIT_ROOT")),
		RegistryCache:     envBool("FAST_CICD_BUILD_REGISTRY_CACHE"),
		CacheMode:         envOr("FAST_CICD_BUILD_CACHE_MODE", "max"),
		BuildMirrorNPM:    strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_MIRROR_NPM")),
		BuildMirrorPIP:    strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_MIRROR_PIP")),
		BuildMirrorGO:     strings.TrimSpace(os.Getenv("FAST_CICD_BUILD_MIRROR_GO")),
		HealthAddr:        envOr("FAST_CICD_RUNNER_HEALTH_ADDR", ":8081"),
	}
	if cfg.CacheMode != "min" && cfg.CacheMode != "max" {
		fatal("FAST_CICD_BUILD_CACHE_MODE 必须是 min 或 max: " + cfg.CacheMode)
	}
	if v := strings.TrimSpace(os.Getenv("FAST_CICD_MAX_SNAPSHOT_BYTES")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			fatal("FAST_CICD_MAX_SNAPSHOT_BYTES 非法: " + v)
		}
		cfg.MaxSnapshotBytes = n
	}
	if v := strings.TrimSpace(os.Getenv("FAST_CICD_RUNNER_POLL_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 500*time.Millisecond || d > time.Minute {
			fatal("FAST_CICD_RUNNER_POLL_INTERVAL 必须在 500ms 到 1m 之间")
		}
		cfg.PollInterval = d
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	agent := runner.New(cfg, log)
	if err := agent.Run(ctx); err != nil {
		fatal(err.Error())
	}
	log.Info("runner stopped")
}

func runnerID() string {
	if v := strings.TrimSpace(os.Getenv("FAST_CICD_RUNNER_ID")); v != "" {
		return v
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "runner"
	}
	return host
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}

func logLevel() slog.Level {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(os.Getenv("FAST_CICD_LOG_LEVEL"))); err != nil {
		return slog.LevelInfo
	}
	return lvl
}

// parseMirrors 解析 `docker.io=https://mirror.example.com|https://mirror2;ghcr.io=...`。
func parseMirrors(raw string) map[string][]string {
	out := map[string][]string{}
	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		host, list, ok := strings.Cut(entry, "=")
		host = strings.TrimSpace(host)
		if !ok || host == "" {
			continue
		}
		for _, m := range strings.Split(list, "|") {
			if m = strings.TrimSpace(m); m != "" {
				out[host] = append(out[host], m)
			}
		}
	}
	return out
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "fast-cicd-runner:", msg)
	os.Exit(1)
}
