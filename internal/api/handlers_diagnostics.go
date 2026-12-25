// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

const (
	diagSeverityCritical = "CRITICAL"
	diagSeverityWarning  = "WARNING"
	diagSeverityInfo     = "INFO"

	diagOverallCritical = "CRITICAL"
	diagOverallWarning  = "WARNING"
	diagOverallHealthy  = "HEALTHY"
	diagOverallUnknown  = "UNKNOWN"
)

type diagnosticFinding struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Detail     string `json:"detail,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

type diagnosticLog struct {
	Pod       string `json:"pod"`
	Container string `json:"container,omitempty"`
	Previous  bool   `json:"previous,omitempty"`
	Text      string `json:"text,omitempty"`
	Error     string `json:"error,omitempty"`
}

type deploymentDiagnostics struct {
	DeploymentID string                 `json:"deployment_id,omitempty"`
	Overall      string                 `json:"overall"`
	Summary      string                 `json:"summary"`
	Deployment   string                 `json:"deployment_status,omitempty"`
	ErrorCode    string                 `json:"error_code,omitempty"`
	Live         *deploy.WorkloadStatus `json:"live,omitempty"`
	LiveError    string                 `json:"live_error,omitempty"`
	Findings     []diagnosticFinding    `json:"findings"`
	Logs         []diagnosticLog        `json:"logs,omitempty"`
	DryRun       bool                   `json:"dry_run,omitempty"`
	GeneratedAt  time.Time              `json:"generated_at"`
}

// handleDeploymentDiagnostics 汇总部署记录、集群实时状态、事件与问题 Pod 日志，给出故障定位建议。
func (s *Server) handleDeploymentDiagnostics(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	result := deploymentDiagnostics{
		DeploymentID: deployment.ID.String(),
		Deployment:   deployment.Status,
		ErrorCode:    deployment.ErrorCode,
		GeneratedAt:  s.now().UTC(),
		Findings:     []diagnosticFinding{},
	}
	if s.deployDryRun {
		result.DryRun = true
		result.Overall = diagOverallUnknown
		result.Summary = "dry-run 模式未访问集群，仅展示部署记录中的错误信息"
		result.Findings = buildDiagnosticFindings(deploymentDiagnostics{Deployment: deployment.Status, ErrorCode: deployment.ErrorCode})
		result.Findings = append(result.Findings, diagnosticFinding{
			Code: "DRY_RUN", Severity: diagSeverityInfo, Title: "dry-run 模式",
			Detail: "当前服务禁用真实集群调用，无法读取实时 Pod、事件与日志。",
		})
		writeJSON(w, http.StatusOK, result)
		return
	}
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	cluster, err := s.clusterForDeployment(r.Context(), target)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	live, liveErr := cluster.Inspect(ctx, deployment.Namespace, deployment.AppName)
	result.Deployment = deployment.Status
	result.ErrorCode = deployment.ErrorCode
	base := deploymentDiagnostics{Deployment: deployment.Status, ErrorCode: deployment.ErrorCode}
	if liveErr != nil {
		result.LiveError = liveErr.Error()
		base.LiveError = result.LiveError
	} else {
		result.Live = &live
		base.Live = &live
	}
	result.Findings = buildDiagnosticFindings(base)
	sortDiagnosticFindings(result.Findings)
	if liveErr == nil {
		result.Logs = s.collectDiagnosticLogs(ctx, cluster, deployment, live)
	}
	result.Overall, result.Summary = summarizeDiagnostics(result)
	s.metrics.ObserveDiagnostic(result.Overall)
	writeJSON(w, http.StatusOK, result)
}

func hasFindingCode(findings []diagnosticFinding, code string) bool {
	for _, item := range findings {
		if item.Code == code {
			return true
		}
	}
	return false
}

// buildDiagnosticFindings 基于部署记录与实时快照生成启发式诊断结论。
func buildDiagnosticFindings(in deploymentDiagnostics) []diagnosticFinding {
	findings := []diagnosticFinding{}
	add := func(f diagnosticFinding) {
		if hasFindingCode(findings, f.Code) {
			for i := range findings {
				if findings[i].Code == f.Code {
					if f.Evidence != "" {
						if findings[i].Evidence == "" {
							findings[i].Evidence = f.Evidence
						} else if !strings.Contains(findings[i].Evidence, f.Evidence) {
							findings[i].Evidence = truncateDiagnosticText(findings[i].Evidence+"; "+f.Evidence, 600)
						}
					}
					if f.Severity == diagSeverityCritical {
						findings[i].Severity = diagSeverityCritical
					}
					break
				}
			}
			return
		}
		findings = append(findings, f)
	}

	if in.ErrorCode != "" {
		if mapped, ok := deploymentErrorFinding(in.ErrorCode); ok {
			mapped.Detail = strings.TrimSpace(strings.TrimPrefix(mapped.Detail, "部署失败："))
			add(mapped)
		} else {
			add(diagnosticFinding{
				Code: in.ErrorCode, Severity: diagSeverityCritical, Title: "部署失败（" + in.ErrorCode + "）",
				Detail: "部署记录返回错误码 " + in.ErrorCode, Suggestion: "查看部署事件与 Pod 日志，修复后重试或回滚。",
			})
		}
	}
	if in.LiveError != "" {
		add(diagnosticFinding{
			Code: "LIVE_INSPECT_FAILED", Severity: diagSeverityWarning, Title: "读取集群实时状态失败",
			Detail: in.LiveError, Suggestion: "检查目标集群网络连通性、kubeconfig 凭证与 ServiceAccount 只读权限，稍后重试。",
		})
	}
	if in.Live == nil {
		if len(findings) == 0 && in.Deployment != "" && in.Deployment != model.DeploySucceeded {
			add(diagnosticFinding{
				Code: "DEPLOY_NOT_READY", Severity: diagSeverityWarning, Title: "部署尚未成功",
				Detail: "部署状态为 " + in.Deployment + "，且未读取到集群实时状态。", Suggestion: "先点击「读取实时状态」确认集群侧状态与事件。",
			})
		}
		return findings
	}

	live := in.Live
	if !live.Found {
		add(diagnosticFinding{
			Code: "WORKLOAD_NOT_FOUND", Severity: diagSeverityWarning, Title: "集群中未找到 Deployment",
			Detail:     fmt.Sprintf("namespace %s 中不存在 Deployment %s。", live.Namespace, live.AppName),
			Suggestion: "确认部署目标 namespace 是否正确；可重试部署或检查工作负载是否被人工删除。",
		})
	}
	if live.DesiredReplicas > 0 && live.ReadyReplicas < live.DesiredReplicas {
		severity := diagSeverityWarning
		if live.ReadyReplicas == 0 {
			severity = diagSeverityCritical
		}
		add(diagnosticFinding{
			Code: "REPLICAS_NOT_READY", Severity: severity, Title: "副本未全部就绪",
			Detail:     fmt.Sprintf("期望 %d 个副本，就绪 %d 个，未就绪 %d 个。", live.DesiredReplicas, live.ReadyReplicas, live.UnavailableReplicas),
			Evidence:   strings.Join(live.Conditions, "; "),
			Suggestion: "查看下方未就绪 Pod 的容器状态、集群事件与日志，修复后 rollout 会自动收敛。",
		})
	}
	for _, pod := range live.Pods {
		if pod.Phase == "Pending" {
			add(diagnosticFinding{
				Code: "POD_PENDING", Severity: diagSeverityWarning, Title: "Pod 处于 Pending",
				Evidence: pod.Name, Suggestion: "检查节点资源、ResourceQuota、PVC 绑定与调度约束（nodeSelector/亲和性）。",
			})
		}
		if pod.Phase == "Failed" {
			add(diagnosticFinding{
				Code: "POD_FAILED", Severity: diagSeverityCritical, Title: "Pod 处于 Failed",
				Evidence: pod.Name, Suggestion: "查看 Pod 事件与容器日志，确认镜像、启动命令与资源限制后重试部署。",
			})
		}
		for _, c := range pod.Containers {
			evidence := pod.Name + "/" + c.Name + "：" + strings.TrimSpace(c.Reason)
			if c.Message != "" {
				evidence += "（" + truncateDiagnosticText(c.Message, 180) + "）"
			}
			switch c.Reason {
			case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
				add(diagnosticFinding{
					Code: "IMAGE_PULL_BACKOFF", Severity: diagSeverityCritical, Title: "镜像拉取失败",
					Detail: "节点无法拉取容器镜像。", Evidence: evidence,
					Suggestion: "检查镜像地址与 digest 是否正确、imagePullSecret 是否存在且与镜像仓库匹配，并确认节点到仓库的网络连通性。",
				})
			case "CrashLoopBackOff":
				add(diagnosticFinding{
					Code: "CRASH_LOOP_BACKOFF", Severity: diagSeverityCritical, Title: "容器反复崩溃（CrashLoopBackOff）",
					Detail: "容器启动后反复退出。", Evidence: evidence,
					Suggestion: "优先查看下方 Pod 日志（含上一次实例日志），检查启动命令、环境变量、依赖服务与健康检查配置。",
				})
			case "CreateContainerConfigError", "CreateContainerError":
				add(diagnosticFinding{
					Code: "CREATE_CONTAINER_ERROR", Severity: diagSeverityCritical, Title: "容器配置错误",
					Detail: "容器无法创建，通常是 ConfigMap/Secret 缺失或键名错误。", Evidence: evidence,
					Suggestion: "检查引用的 ConfigMap/Secret 是否存在、键是否完整，以及 Secret 挂载权限。",
				})
			case "OOMKilled":
				add(diagnosticFinding{
					Code: "OOM_KILLED", Severity: diagSeverityCritical, Title: "容器内存超限被 OOMKilled",
					Evidence: evidence, Suggestion: "提高内存 limit 或优化应用内存使用；确认 limits 与 requests 配置合理。",
				})
			}
			if c.RestartCount >= 3 && c.Reason != "CrashLoopBackOff" && c.Reason != "OOMKilled" {
				add(diagnosticFinding{
					Code: "POD_RESTARTS", Severity: diagSeverityWarning, Title: "容器频繁重启",
					Evidence:   fmt.Sprintf("%s/%s 已重启 %d 次", pod.Name, c.Name, c.RestartCount),
					Suggestion: "查看 Pod 日志与存活探针配置，确认应用是否存在启动慢或间歇性崩溃。",
				})
			}
		}
		if !pod.Ready && pod.Phase == "Running" && len(pod.Containers) == 0 {
			add(diagnosticFinding{
				Code: "POD_NOT_READY", Severity: diagSeverityWarning, Title: "Pod 未就绪",
				Evidence: pod.Name, Suggestion: "查看 readinessProbe 配置与容器日志，确认应用监听端口与探测路径。",
			})
		}
	}
	for _, event := range live.Events {
		if !strings.EqualFold(event.Type, "Warning") {
			continue
		}
		evidence := fmt.Sprintf("%s %s：%s", event.Reason, event.Object, truncateDiagnosticText(event.Message, 180))
		switch event.Reason {
		case "FailedScheduling":
			add(diagnosticFinding{
				Code: "SCHEDULING_FAILED", Severity: diagSeverityWarning, Title: "Pod 调度失败",
				Evidence: evidence, Suggestion: "检查节点资源余量、taints/tolerations、nodeSelector、亲和性与 ResourceQuota。",
			})
		case "FailedMount", "FailedAttachVolume":
			add(diagnosticFinding{
				Code: "VOLUME_MOUNT_FAILED", Severity: diagSeverityCritical, Title: "存储卷挂载失败",
				Evidence: evidence, Suggestion: "确认 PVC 已 Bound、StorageClass 可用，并检查挂载路径与只读设置。",
			})
		case "Failed", "BackOff", "ErrImagePull", "ImagePullBackOff":
			add(diagnosticFinding{
				Code: "IMAGE_PULL_BACKOFF", Severity: diagSeverityCritical, Title: "镜像拉取失败",
				Detail: "节点无法拉取容器镜像。", Evidence: evidence,
				Suggestion: "检查镜像地址与 digest 是否正确、imagePullSecret 是否存在且与镜像仓库匹配，并确认节点到仓库的网络连通性。",
			})
		case "Evicted":
			add(diagnosticFinding{
				Code: "POD_EVICTED", Severity: diagSeverityCritical, Title: "Pod 被节点驱逐",
				Evidence: evidence, Suggestion: "检查节点磁盘/内存压力与 Pod 资源 requests/limits。",
			})
		case "Unhealthy":
			add(diagnosticFinding{
				Code: "PROBE_UNHEALTHY", Severity: diagSeverityWarning, Title: "健康检查失败",
				Evidence: evidence, Suggestion: "核对 readiness/liveness 探针路径、端口与初始延迟，并查看应用日志。",
			})
		case "FailedCreate":
			add(diagnosticFinding{
				Code: "POD_CREATE_FAILED", Severity: diagSeverityWarning, Title: "工作负载创建 Pod 失败",
				Evidence: evidence, Suggestion: "检查 ResourceQuota/LimitRange、ServiceAccount 权限与 Pod 安全约束。",
			})
		default:
			add(diagnosticFinding{
				Code: "CLUSTER_WARNING_EVENT", Severity: diagSeverityInfo, Title: "集群告警事件",
				Evidence: evidence, Suggestion: "根据事件涉及的资源对象进一步排查。",
			})
		}
	}
	// 历史部署失败但当前工作负载已经健康时，提示可能是后续修复/重试导致。
	if in.Deployment == model.DeployFailed && len(findings) == 0 {
		add(diagnosticFinding{
			Code: "DEPLOY_FAILED_HISTORICAL", Severity: diagSeverityWarning, Title: "部署记录为失败，但当前工作负载运行正常",
			Detail:     "部署记录状态为 FAILED，但集群实时快照显示副本已就绪。",
			Suggestion: "可能是后续重试或人工修复；如无需保留失败记录可直接忽略，或重新执行一次部署确认。",
		})
	}
	return findings
}

func deploymentErrorFinding(code string) (diagnosticFinding, bool) {
	switch code {
	case "IMAGE_PULL_BACKOFF", "IMAGE_NOT_FOUND", "IMAGE_PULL_FAILED":
		return diagnosticFinding{
			Code: "IMAGE_PULL_BACKOFF", Severity: diagSeverityCritical, Title: "镜像拉取失败",
			Detail: "部署因镜像无法拉取而失败。", Suggestion: "检查镜像地址/digest、imagePullSecret 与节点到仓库的网络连通性。",
		}, true
	case "CRASH_LOOP_BACKOFF":
		return diagnosticFinding{
			Code: "CRASH_LOOP_BACKOFF", Severity: diagSeverityCritical, Title: "容器反复崩溃",
			Detail: "部署因容器重启循环而失败。", Suggestion: "查看 Pod 日志（含上一次实例）与启动命令、环境变量、健康检查配置。",
		}, true
	case "CREATE_CONTAINER_ERROR":
		return diagnosticFinding{
			Code: "CREATE_CONTAINER_ERROR", Severity: diagSeverityCritical, Title: "容器配置错误",
			Detail: "部署因容器无法创建而失败。", Suggestion: "检查 ConfigMap/Secret 引用与键名、挂载路径。",
		}, true
	case "ROLLOUT_TIMEOUT":
		return diagnosticFinding{
			Code: "ROLLOUT_TIMEOUT", Severity: diagSeverityCritical, Title: "Rollout 超时",
			Detail: "等待工作负载就绪超时。", Suggestion: "查看未就绪 Pod 状态、事件与日志，确认镜像启动时间与 readinessProbe 是否合理。",
		}, true
	case "QUOTA_EXCEEDED":
		return diagnosticFinding{
			Code: "QUOTA_EXCEEDED", Severity: diagSeverityCritical, Title: "命名空间资源配额不足",
			Detail: "部署所需资源超过 namespace ResourceQuota。", Suggestion: "降低 requests/limits 或副本数，或申请提高 ResourceQuota。",
		}, true
	case "PVC_NOT_FOUND", "PVC_NOT_BOUND":
		return diagnosticFinding{
			Code: "PVC_NOT_BOUND", Severity: diagSeverityCritical, Title: "PVC 不可用",
			Detail: "部署引用的 PVC 不存在或未 Bound。", Suggestion: "先创建 PVC 并确认状态为 Bound，或在项目配置中移除该卷引用。",
		}, true
	case "RBAC_DENIED", "CREDENTIAL_FORBIDDEN":
		return diagnosticFinding{
			Code: "RBAC_DENIED", Severity: diagSeverityCritical, Title: "集群权限不足",
			Detail: "目标集群 ServiceAccount 权限不足。", Suggestion: "按提示为 target ServiceAccount 的 Role 补充所需资源权限。",
		}, true
	case "PREFLIGHT_FAILED":
		return diagnosticFinding{
			Code: "PREFLIGHT_FAILED", Severity: diagSeverityCritical, Title: "部署预检失败",
			Detail: "部署前检查未通过。", Suggestion: "根据错误详情修复预检项（配额、PVC、权限、集群连通性）后重试。",
		}, true
	default:
		return diagnosticFinding{}, false
	}
}

func summarizeDiagnostics(result deploymentDiagnostics) (string, string) {
	overall := diagOverallHealthy
	critical, warning := 0, 0
	for _, item := range result.Findings {
		switch item.Severity {
		case diagSeverityCritical:
			critical++
		case diagSeverityWarning:
			warning++
		}
	}
	switch {
	case critical > 0:
		overall = diagOverallCritical
	case warning > 0:
		overall = diagOverallWarning
	case len(result.Findings) == 0 && result.Live == nil:
		overall = diagOverallUnknown
	}
	summary := ""
	switch overall {
	case diagOverallHealthy:
		if result.Live != nil && result.Live.Found {
			summary = fmt.Sprintf("工作负载运行正常（%d/%d 副本就绪）", result.Live.ReadyReplicas, result.Live.DesiredReplicas)
		} else {
			summary = "未发现异常"
		}
	case diagOverallWarning:
		summary = fmt.Sprintf("发现 %d 个警告项，需要关注", warning)
	case diagOverallCritical:
		summary = fmt.Sprintf("发现 %d 个严重问题", critical)
		if warning > 0 {
			summary += fmt.Sprintf("、%d 个警告", warning)
		}
	default:
		summary = "信息不足，未发现明确结论"
	}
	return overall, summary
}

// collectDiagnosticLogs 对未就绪/重启 Pod 最多采集 2 个 Pod、2 个容器的日志；失败不阻塞诊断。
func (s *Server) collectDiagnosticLogs(ctx context.Context, cluster deploy.Cluster, deployment model.Deployment, live deploy.WorkloadStatus) []diagnosticLog {
	if len(live.Pods) == 0 {
		return nil
	}
	pods := make([]deploy.PodStatus, 0, len(live.Pods))
	for _, pod := range live.Pods {
		problematic := !pod.Ready || pod.Restarts > 0
		for _, c := range pod.Containers {
			if c.Reason != "" || c.RestartCount > 0 {
				problematic = true
			}
		}
		if problematic {
			pods = append(pods, pod)
		}
	}
	if len(pods) == 0 {
		return nil
	}
	if len(pods) > 2 {
		pods = pods[:2]
	}
	out := []diagnosticLog{}
	for _, pod := range pods {
		containers := pod.Containers
		if len(containers) == 0 {
			out = append(out, diagnosticLog{Pod: pod.Name, Error: "容器尚未创建，暂无日志"})
			continue
		}
		if len(containers) > 2 {
			containers = containers[:2]
		}
		for _, c := range containers {
			previous := c.RestartCount > 0 || c.Reason == "CrashLoopBackOff" || c.Reason == "OOMKilled"
			text, err := cluster.PodLogs(ctx, deployment.Namespace, pod.Name, c.Name, previous, 100)
			if err != nil || strings.TrimSpace(text) == "" {
				// 上一次实例不存在或为空时回退当前实例日志。
				if previous {
					fallback, fallbackErr := cluster.PodLogs(ctx, deployment.Namespace, pod.Name, c.Name, false, 100)
					if fallbackErr == nil && strings.TrimSpace(fallback) != "" {
						text, err, previous = fallback, nil, false
					} else if err == nil {
						err = fallbackErr
					}
				}
			}
			item := diagnosticLog{Pod: pod.Name, Container: c.Name, Previous: previous}
			if err != nil {
				item.Error = err.Error()
			} else {
				item.Text = truncateDiagnosticText(text, 8192)
			}
			out = append(out, item)
		}
	}
	return out
}

func truncateDiagnosticText(text string, max int) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	return text[:max] + "\n…（已截断）"
}

// diagnosticCodes 用于稳定排序展示（严重问题优先）。
func sortDiagnosticFindings(findings []diagnosticFinding) {
	rank := map[string]int{diagSeverityCritical: 0, diagSeverityWarning: 1, diagSeverityInfo: 2}
	sort.SliceStable(findings, func(i, j int) bool { return rank[findings[i].Severity] < rank[findings[j].Severity] })
}
