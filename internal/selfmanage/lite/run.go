// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

// Job 退出码（稳定契约；控制面据此落 system_upgrade.status）。
const (
	ExitSuccess          = 0
	ExitImagePullFailed  = 11
	ExitMigrationFailed  = 12
	ExitRolloutTimeout   = 13
	ExitRollbackFailed   = 14
	ExitPrecondition     = 20
	ExitRollbackRequired = 21
)

// Result 是 Job 内自升级的最终结果。
type Result struct {
	ErrorCode  string
	Message    string
	RolledBack bool
	ExitCode   int
}

// RunOptions 允许测试注入 fake clientset、就绪检查与超时。
type RunOptions struct {
	Client  kubernetes.Interface
	Plan    Plan
	Poll    time.Duration
	Timeout time.Duration
	ReadyZ  func(ctx context.Context) error
	Logger  *slog.Logger
}

// Run 执行 Job 内的完整流程：预检 → patch → watch rollout → readyz → 失败回滚。
func Run(ctx context.Context, opts RunOptions) Result {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	plan := opts.Plan
	if err := plan.Validate(); err != nil {
		log.Error("self-upgrade preflight rejected", "error", err)
		return Result{ErrorCode: ErrPreconditionChanged, Message: err.Error(), ExitCode: ExitPrecondition}
	}
	if opts.Client == nil {
		return Result{ErrorCode: ErrPreconditionChanged, Message: "缺少 Kubernetes 客户端", ExitCode: ExitPrecondition}
	}
	poll := opts.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = PlanTimeoutOrDefault(plan)
	}
	readyz := opts.ReadyZ
	if readyz == nil {
		readyz = defaultReadyz(PlanReadyzURL(plan))
	}

	d, err := opts.Client.AppsV1().Deployments(plan.Namespace).Get(ctx, plan.Deployment, metav1.GetOptions{})
	if err != nil {
		log.Error("get deployment failed", "error", err)
		return Result{ErrorCode: ErrPreconditionChanged, Message: "读取 Deployment 失败: " + err.Error(), ExitCode: ExitPrecondition}
	}

	// 幂等：目标计划已应用且两个 image 仍是目标值。
	// Helm upgrade 可能重置 image 但保留 applied-plan 注解，此时不能误报成功。
	if AppliedPlan(d) == plan.PlanHash && BothImagesEqual(d, plan.ToImage) {
		log.Info("plan already applied, checking health")
		if rolloutHealthy(d) {
			if err := readyzWithRetry(ctx, readyz, poll, 30*time.Second); err == nil {
				unlock(ctx, opts.Client, plan, log)
				return Result{ExitCode: ExitSuccess}
			}
		}
		prev, perr := PreviousImages(d)
		if perr != nil {
			return Result{ErrorCode: ErrRollbackRequired, Message: "已应用计划不健康且缺少旧 image: " + perr.Error(), ExitCode: ExitRollbackRequired}
		}
		res := rollback(ctx, opts.Client, plan, prev, poll, timeout, log)
		if res.ExitCode == ExitSuccess {
			return Result{ErrorCode: ErrRolloutTimeout, Message: "已应用计划不健康，已回滚", RolledBack: true, ExitCode: ExitRolloutTimeout}
		}
		return res
	}

	if !BothImagesEqual(d, plan.FromImage) {
		return Result{
			ErrorCode: ErrPreconditionChanged,
			Message:   "当前 image 与计划 from_image 不一致，可能已被其他操作修改",
			ExitCode:  ExitPrecondition,
		}
	}
	if lock := UpgradeLock(d); lock != "" && lock != JobName(plan.PlanHash) {
		if LockActive(d, time.Now()) {
			return Result{ErrorCode: ErrPreconditionChanged, Message: "Deployment 已有升级锁: " + lock, ExitCode: ExitPrecondition}
		}
		log.Warn("ignoring expired upgrade lock", "lock", lock)
	}

	applied, err := applyWithRetry(ctx, opts.Client, plan, log)
	if err != nil {
		return Result{ErrorCode: ErrPreconditionChanged, Message: "应用镜像失败: " + err.Error(), ExitCode: ExitPrecondition}
	}
	log.Info("image patched, waiting rollout", "to_image", plan.ToImage, "timeout", timeout)

	failure, message := waitForRollout(ctx, opts.Client, plan, poll, timeout, plan.ToImage)
	if failure == "" {
		if err := readyzWithRetry(ctx, readyz, poll, 30*time.Second); err != nil {
			failure, message = ErrReadyzFailed, "就绪检查失败: "+err.Error()
		}
	}
	if failure == "" {
		unlock(ctx, opts.Client, plan, log)
		log.Info("self-upgrade succeeded", "image", plan.ToImage)
		return Result{ExitCode: ExitSuccess}
	}

	log.Warn("rollout failed, rolling back", "error_code", failure, "message", message)
	prev, perr := PreviousImages(applied)
	if perr != nil {
		return Result{ErrorCode: ErrRollbackRequired, Message: "缺少旧 image，无法回滚: " + perr.Error(), ExitCode: ExitRollbackRequired}
	}
	res := rollback(ctx, opts.Client, plan, prev, poll, timeout, log)
	if res.ExitCode == ExitSuccess {
		return Result{ErrorCode: failure, Message: message, RolledBack: true, ExitCode: exitFor(failure)}
	}
	return res
}

func applyWithRetry(ctx context.Context, client kubernetes.Interface, plan Plan, log *slog.Logger) (*appsv1.Deployment, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		d, err := client.AppsV1().Deployments(plan.Namespace).Get(ctx, plan.Deployment, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		if AppliedPlan(d) == plan.PlanHash && BothImagesEqual(d, plan.ToImage) {
			return d, nil
		}
		if !BothImagesEqual(d, plan.FromImage) {
			return nil, fmt.Errorf("当前 image 已变化，放弃 patch")
		}
		patch, err := BuildApplyPatch(d, plan.ToImage, plan.PlanHash, JobName(plan.PlanHash))
		if err != nil {
			return nil, err
		}
		out, err := client.AppsV1().Deployments(plan.Namespace).Patch(ctx, plan.Deployment, "application/json-patch+json", patch, metav1.PatchOptions{})
		if err == nil {
			return out, nil
		}
		lastErr = err
		log.Warn("patch deployment failed, retrying", "attempt", attempt+1, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, lastErr
}

func waitForRollout(ctx context.Context, client kubernetes.Interface, plan Plan, poll, timeout time.Duration, wantImage string) (string, string) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		d, err := client.AppsV1().Deployments(plan.Namespace).Get(ctx, plan.Deployment, metav1.GetOptions{})
		if err == nil {
			if wantImage != "" && !BothImagesEqual(d, wantImage) {
				// 其他写入者改回了 image；继续等待由超时兜底。
				if time.Now().After(deadline) {
					return ErrRolloutTimeout, "image 在 rollout 期间发生变化"
				}
			} else {
				if code, msg := deploymentProgressFailure(d); code != "" {
					return code, msg
				}
				pods, listErr := listDeploymentPods(ctx, client, plan, d)
				if listErr == nil {
					if code, msg := podFailure(pods, wantImage); code != "" {
						return code, msg
					}
				}
				if rolloutHealthy(d) {
					return "", ""
				}
			}
		}
		if time.Now().After(deadline) {
			return ErrRolloutTimeout, fmt.Sprintf("rollout 超过 %s 未完成", timeout)
		}
		select {
		case <-ctx.Done():
			return ErrRolloutTimeout, "上下文已取消: " + ctx.Err().Error()
		case <-ticker.C:
		}
	}
}

func rollback(ctx context.Context, client kubernetes.Interface, plan Plan, prev map[string]string, poll, timeout time.Duration, log *slog.Logger) Result {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		d, err := client.AppsV1().Deployments(plan.Namespace).Get(ctx, plan.Deployment, metav1.GetOptions{})
		if err != nil {
			lastErr = err
			break
		}
		patch, err := BuildRollbackPatch(d, prev)
		if err != nil {
			return Result{ErrorCode: ErrRollbackFailed, Message: err.Error(), ExitCode: ExitRollbackFailed}
		}
		if patch == nil {
			return Result{ErrorCode: ErrRollbackFailed, Message: "没有可回滚的字段", ExitCode: ExitRollbackFailed}
		}
		if _, err := client.AppsV1().Deployments(plan.Namespace).Patch(ctx, plan.Deployment, "application/json-patch+json", patch, metav1.PatchOptions{}); err == nil {
			if code, msg := waitForRollout(ctx, client, plan, poll, timeout, prev[previousImagesMigrate]); code != "" {
				log.Error("rollback rollout failed", "error_code", code, "message", msg)
				return Result{ErrorCode: ErrRollbackRequired, Message: "回滚后 rollout 未恢复: " + msg, ExitCode: ExitRollbackRequired}
			}
			log.Info("rollback succeeded", "image", prev[previousImagesMigrate])
			return Result{RolledBack: true, ExitCode: ExitSuccess}
		} else {
			lastErr = err
			log.Warn("rollback patch failed, retrying", "attempt", attempt+1, "error", err)
		}
		select {
		case <-ctx.Done():
			lastErr = ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return Result{ErrorCode: ErrRollbackFailed, Message: "回滚失败: " + lastErr.Error(), ExitCode: ExitRollbackFailed}
}

func unlock(ctx context.Context, client kubernetes.Interface, plan Plan, log *slog.Logger) {
	d, err := client.AppsV1().Deployments(plan.Namespace).Get(ctx, plan.Deployment, metav1.GetOptions{})
	if err != nil {
		return
	}
	patch, err := BuildUnlockPatch(d)
	if err != nil || len(patch) == 0 {
		return
	}
	if _, err := client.AppsV1().Deployments(plan.Namespace).Patch(ctx, plan.Deployment, "application/json-patch+json", patch, metav1.PatchOptions{}); err != nil {
		log.Warn("remove upgrade lock failed", "error", err)
	}
}

func rolloutHealthy(d *appsv1.Deployment) bool {
	replicas := int32(1)
	if d.Spec.Replicas != nil {
		replicas = *d.Spec.Replicas
	}
	if replicas < 1 {
		replicas = 1
	}
	return d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas >= replicas &&
		d.Status.AvailableReplicas >= replicas &&
		d.Status.ReadyReplicas >= replicas
}

func deploymentProgressFailure(d *appsv1.Deployment) (string, string) {
	for _, cond := range d.Status.Conditions {
		if cond.Type == "Progressing" && cond.Reason == "ProgressDeadlineExceeded" {
			return ErrRolloutTimeout, "Deployment 触发 ProgressDeadlineExceeded"
		}
	}
	return "", ""
}

func listDeploymentPods(ctx context.Context, client kubernetes.Interface, plan Plan, d *appsv1.Deployment) ([]corev1.Pod, error) {
	selector := labels.Set(d.Spec.Selector.MatchLabels).String()
	pods, err := client.CoreV1().Pods(plan.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}
	return pods.Items, nil
}

func podFailure(pods []corev1.Pod, wantImage string) (string, string) {
	for _, pod := range pods {
		if wantImage != "" && !podUsesImage(pod, wantImage) {
			continue
		}
		for _, cs := range pod.Status.InitContainerStatuses {
			if cs.Name != migrateContainerName {
				continue
			}
			if t := cs.State.Terminated; t != nil && (t.Reason == "Error" || t.ExitCode != 0) {
				return ErrMigrationFailed, fmt.Sprintf("migrate 失败（exit=%d）", t.ExitCode)
			}
			if w := cs.State.Waiting; w != nil {
				switch w.Reason {
				case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
					return ErrImagePullFailed, "migrate 镜像拉取失败: " + w.Reason
				}
				if w.Reason == "CrashLoopBackOff" || w.Reason == "Init:CrashLoopBackOff" || w.Reason == "Init:Error" || w.Reason == "Init:ExitCode" {
					return ErrMigrationFailed, "migrate 反复失败: " + w.Reason
				}
			}
		}
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.Name != controlContainerName {
				continue
			}
			if w := cs.State.Waiting; w != nil {
				switch w.Reason {
				case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
					return ErrImagePullFailed, "control-plane 镜像拉取失败: " + w.Reason
				}
			}
		}
	}
	return "", ""
}

func podUsesImage(pod corev1.Pod, image string) bool {
	for _, c := range pod.Spec.InitContainers {
		if c.Image == image {
			return true
		}
	}
	for _, c := range pod.Spec.Containers {
		if c.Image == image {
			return true
		}
	}
	return false
}

func readyzWithRetry(ctx context.Context, check func(context.Context) error, poll, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func defaultReadyz(url string) func(context.Context) error {
	client := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("readyz 返回 %d", resp.StatusCode)
		}
		return nil
	}
}

func exitFor(code string) int {
	switch code {
	case ErrImagePullFailed:
		return ExitImagePullFailed
	case ErrMigrationFailed:
		return ExitMigrationFailed
	case ErrRolloutTimeout, ErrReadyzFailed:
		return ExitRolloutTimeout
	default:
		return ExitPrecondition
	}
}
