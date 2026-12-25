// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

// TestDeploymentDiagnostics 校验诊断接口会读取实时状态与问题 Pod 日志并给出根因结论。
func TestDeploymentDiagnostics(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)

	fake.Status = deploy.WorkloadStatus{
		Namespace:           deployment.Namespace,
		AppName:             deployment.AppName,
		Found:               true,
		DesiredReplicas:     1,
		UpdatedReplicas:     1,
		ReadyReplicas:       0,
		UnavailableReplicas: 1,
		Pods: []deploy.PodStatus{{
			Name: deployment.AppName + "-bad", Phase: "Running", Ready: false, Restarts: 3,
			Containers: []deploy.ContainerStatus{{
				Name: "app", Ready: false, RestartCount: 3, Reason: "CrashLoopBackOff", Message: "back-off restarting failed container",
			}},
		}},
		Events: []deploy.Event{{
			Type: "Warning", Reason: "Unhealthy", Message: "Readiness probe failed: connection refused",
			Object: "Pod/" + deployment.AppName + "-bad", Count: 4,
		}},
	}
	fake.PodLogsText = "panic: missing DATABASE_URL\n"

	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/diagnostics", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnostics = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp deploymentDiagnostics
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Overall != diagOverallCritical {
		t.Fatalf("overall = %q summary=%q", resp.Overall, resp.Summary)
	}
	if !hasFindingCode(resp.Findings, "CRASH_LOOP_BACKOFF") {
		t.Fatalf("findings missing crash loop: %+v", resp.Findings)
	}
	if !hasFindingCode(resp.Findings, "PROBE_UNHEALTHY") {
		t.Fatalf("findings missing probe: %+v", resp.Findings)
	}
	if len(resp.Logs) != 1 || resp.Logs[0].Pod != deployment.AppName+"-bad" || !strings.Contains(resp.Logs[0].Text, "missing DATABASE_URL") {
		t.Fatalf("logs = %+v", resp.Logs)
	}
	if len(fake.PodLogCalls) == 0 {
		t.Fatalf("expected pod log calls")
	}
	metricsRec := doRequest(t, h, http.MethodGet, "/metrics", nil, "")
	if metricsRec.Code != http.StatusOK || !strings.Contains(metricsRec.Body.String(), `fast_cicd_deployment_diagnostics_total{overall="CRITICAL"} 1`) {
		t.Fatalf("metrics missing diagnostics counter: code=%d body=%s", metricsRec.Code, metricsRec.Body.String())
	}
}

// TestDeploymentDiagnosticsHealthy 校验健康工作负载返回 HEALTHY 且不采集日志。
func TestDeploymentDiagnosticsHealthy(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)

	fake.Status = deploy.WorkloadStatus{
		Found: true, DesiredReplicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1,
		Pods: []deploy.PodStatus{{Name: deployment.AppName + "-ok", Phase: "Running", Ready: true}},
	}
	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/diagnostics", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnostics = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp deploymentDiagnostics
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Overall != diagOverallHealthy || len(resp.Findings) != 0 || len(resp.Logs) != 0 {
		t.Fatalf("overall=%q findings=%+v logs=%+v", resp.Overall, resp.Findings, resp.Logs)
	}
	if len(fake.PodLogCalls) != 0 {
		t.Fatalf("healthy workload should not fetch logs: %+v", fake.PodLogCalls)
	}
}

// TestBuildDiagnosticFindingsForFailedDeployment 校验失败记录与实时事件能归并为镜像拉取结论。
func TestBuildDiagnosticFindingsForFailedDeployment(t *testing.T) {
	live := deploy.WorkloadStatus{
		Found: true, DesiredReplicas: 1, ReadyReplicas: 0, UnavailableReplicas: 1,
		Pods: []deploy.PodStatus{{
			Name: "demo-0", Phase: "Pending",
			Containers: []deploy.ContainerStatus{{Name: "app", Reason: "ImagePullBackOff", Message: "Back-off pulling image"}},
		}},
		Events: []deploy.Event{{
			Type: "Warning", Reason: "Failed", Message: "Error: ErrImagePull", Object: "Pod/demo-0",
		}},
	}
	findings := buildDiagnosticFindings(deploymentDiagnostics{
		Deployment: model.DeployFailed, ErrorCode: "IMAGE_PULL_BACKOFF", Live: &live,
	})
	if len(findings) == 0 {
		t.Fatal("expected findings")
	}
	var imagePull *diagnosticFinding
	for i := range findings {
		if findings[i].Code == "IMAGE_PULL_BACKOFF" {
			imagePull = &findings[i]
		}
	}
	if imagePull == nil {
		t.Fatalf("findings = %+v", findings)
	}
	if imagePull.Severity != diagSeverityCritical || !strings.Contains(imagePull.Evidence, "demo-0") {
		t.Fatalf("image pull finding = %+v", *imagePull)
	}
	if !hasFindingCode(findings, "REPLICAS_NOT_READY") || !hasFindingCode(findings, "POD_PENDING") {
		t.Fatalf("findings = %+v", findings)
	}
	result := deploymentDiagnostics{Findings: sortableFindings(findings), Live: &live}
	result.Overall, result.Summary = summarizeDiagnostics(result)
	if result.Overall != diagOverallCritical || !strings.Contains(result.Summary, "严重") {
		t.Fatalf("summary = %q %q", result.Overall, result.Summary)
	}
}

func sortableFindings(in []diagnosticFinding) []diagnosticFinding {
	sortDiagnosticFindings(in)
	return in
}
