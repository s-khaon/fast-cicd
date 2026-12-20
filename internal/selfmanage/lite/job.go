// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// Job 内使用的环境变量。
	EnvUpgradeID  = "FAST_CICD_LITE_UPGRADE_ID"
	EnvNamespace  = "FAST_CICD_LITE_NAMESPACE"
	EnvDeployment = "FAST_CICD_LITE_DEPLOYMENT"
	EnvPlan       = "FAST_CICD_LITE_PLAN"

	// UpgraderServiceAccountSuffix 与 Helm 中 upgrader SA 命名保持一致。
	UpgraderServiceAccountSuffix = "-self-upgrader"

	jobMinActiveDeadline = int64(1800)
	jobMaxActiveDeadline = int64(3600)
	jobTTLAfterFinish    = int32(86400)
	jobBackoffLimit      = int32(2)
	maxPlanEnvBytes      = 32 * 1024

	// LockTTL 必须覆盖 Job 最长 activeDeadline（60m）并留出回滚余量。
	LockTTL = 75 * time.Minute
)

// BuildJob 构造只读部署、只 patch 两个 image 的升级 Job。
// pullSecrets 从当前 Deployment 复制，作为 upgrader SA 之外的私有仓库拉取双保险。
func BuildJob(upgraderImage string, plan Plan, pullSecrets []corev1.LocalObjectReference) (*batchv1.Job, error) {
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if upgraderImage == "" {
		return nil, errors.New("upgrader 镜像不能为空")
	}
	raw, err := plan.Marshal()
	if err != nil {
		return nil, fmt.Errorf("序列化计划: %w", err)
	}
	if len(raw) > maxPlanEnvBytes {
		return nil, fmt.Errorf("计划 JSON 超过 %d 字节", maxPlanEnvBytes)
	}

	name := JobName(plan.PlanHash)
	labels := map[string]string{
		JobComponentLabel: JobComponentValue,
	}
	annotations := map[string]string{
		AnnotationUpgradeID: plan.UpgradeID.String(),
		AnnotationPlanHash:  plan.PlanHash,
	}

	automount := true
	allowEscalation := false
	readOnlyRoot := true

	deadline := JobActiveDeadline(plan)
	ttl := jobTTLAfterFinish
	backoff := jobBackoffLimit

	return &batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   plan.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					ServiceAccountName:           plan.Deployment + UpgraderServiceAccountSuffix,
					ImagePullSecrets:             pullSecrets,
					AutomountServiceAccountToken: &automount,
					RestartPolicy:                corev1.RestartPolicyNever,
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   boolPtr(true),
						RunAsUser:      int64Ptr(65532),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{
						{
							Name:    "upgrader",
							Image:   upgraderImage,
							Command: []string{"/fast-cicd", "self-upgrade", "image"},
							Env: []corev1.EnvVar{
								{Name: EnvUpgradeID, Value: plan.UpgradeID.String()},
								{Name: EnvNamespace, Value: plan.Namespace},
								{Name: EnvDeployment, Value: plan.Deployment},
								{Name: EnvPlan, Value: string(raw)},
							},
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("50m"),
									corev1.ResourceMemory: resource.MustParse("64Mi"),
								},
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("300m"),
									corev1.ResourceMemory: resource.MustParse("128Mi"),
								},
							},
							SecurityContext: &corev1.SecurityContext{
								AllowPrivilegeEscalation: &allowEscalation,
								ReadOnlyRootFilesystem:   &readOnlyRoot,
								Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
							},
							VolumeMounts: []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
						},
					},
					Volumes: []corev1.Volume{{
						Name:         "tmp",
						VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
					}},
				},
			},
		},
	}, nil
}

// JobActiveDeadline 返回 Job 的 activeDeadlineSeconds：timeout + 5m，限制在 30m–60m。
func JobActiveDeadline(plan Plan) int64 {
	seconds := int64((PlanTimeoutOrDefault(plan) + 5*time.Minute).Seconds())
	if seconds < jobMinActiveDeadline {
		return jobMinActiveDeadline
	}
	if seconds > jobMaxActiveDeadline {
		return jobMaxActiveDeadline
	}
	return seconds
}

// JobReadyzURL 返回控制面 Service 的就绪检查地址；默认 Service 与 Deployment 同名、80 端口。
func JobReadyzURL(namespace, deployment string) string {
	return fmt.Sprintf("http://%s.%s.svc/readyz", deployment, namespace)
}

// PlanReadyzURL 优先使用计划中的 readyz_url，兼容旧计划的默认 80 端口。
func PlanReadyzURL(plan Plan) string {
	if plan.ReadyZURL != "" {
		return plan.ReadyZURL
	}
	return JobReadyzURL(plan.Namespace, plan.Deployment)
}

// PlanTimeoutOrDefault 返回计划的 rollout 超时。
func PlanTimeoutOrDefault(plan Plan) time.Duration {
	if d := plan.TimeoutDuration(); d > 0 {
		return d
	}
	return 20 * time.Minute
}

func boolPtr(v bool) *bool    { return &v }
func int64Ptr(v int64) *int64 { return &v }
