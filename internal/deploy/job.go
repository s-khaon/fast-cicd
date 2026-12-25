// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	dataTaskJobContainerName = "task"
	dataTaskJobLogLimit      = 64 << 10
)

// jobPollInterval 可在测试中调小以加速轮询。
var jobPollInterval = 2 * time.Second

// buildDataTaskJob 构建一次性数据任务 Job：禁止重试、超时终止、执行 /bin/sh -c 命令。
func buildDataTaskJob(namespace string, in JobInput, timeout time.Duration) (*batchv1.Job, error) {
	name := strings.TrimSpace(in.Name)
	image := strings.TrimSpace(in.Image)
	command := strings.TrimSpace(in.Command)
	if name == "" || image == "" || command == "" {
		return nil, NewError(ErrJobCreateFailed, "任务 Job 参数不完整：name/image/command 均为必填")
	}
	backoff := int32(0)
	deadline := int64(timeout.Seconds())
	if deadline < 1 {
		deadline = 1
	}
	labels := map[string]string{
		"app.kubernetes.io/managed-by": "fast-cicd",
		"fast-cicd/job":                name,
	}
	container := corev1.Container{
		Name:    dataTaskJobContainerName,
		Image:   image,
		Command: []string{"/bin/sh", "-c", command},
	}
	if in.SecretName != "" {
		container.EnvFrom = []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: in.SecretName},
			},
		}}
	}
	var pullSecrets []corev1.LocalObjectReference
	if in.ImagePullSecrets != "" {
		pullSecrets = []corev1.LocalObjectReference{{Name: in.ImagePullSecrets}}
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy:    corev1.RestartPolicyNever,
					Containers:       []corev1.Container{container},
					ImagePullSecrets: pullSecrets,
				},
			},
		},
	}, nil
}

func jobTerminal(job *batchv1.Job) (bool, string, string) {
	for _, cond := range job.Status.Conditions {
		switch cond.Type {
		case batchv1.JobComplete:
			if cond.Status == corev1.ConditionTrue {
				return true, JobStatusSucceeded, ""
			}
		case batchv1.JobFailed:
			if cond.Status == corev1.ConditionTrue {
				msg := cond.Message
				if msg == "" {
					msg = cond.Reason
				}
				if cond.Reason == "DeadlineExceeded" {
					if msg == "" {
						msg = "任务执行超时"
					}
					return true, JobStatusTimedOut, msg
				}
				if msg == "" {
					msg = "任务执行失败"
				}
				return true, JobStatusFailed, msg
			}
		}
	}
	return false, "", ""
}

// RunJob 在目标 namespace 创建一次性 Job，轮询直到完成/失败/超时，收集 Pod 日志后删除 Job。
// 集群权限不足或创建失败返回错误；正常进入终态时通过 JobResult.Status 表示结果。
func (c *KubeCluster) RunJob(ctx context.Context, namespace string, in JobInput) (JobResult, error) {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	job, err := buildDataTaskJob(namespace, in, timeout)
	if err != nil {
		return JobResult{}, err
	}
	if _, err := c.cs.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		switch {
		case apierrors.IsForbidden(err):
			return JobResult{}, NewError(ErrRBACDenied, "无权在 namespace "+namespace+" 创建数据任务 Job",
				"请在 target SA 的 Role 增加 batch/jobs 的 create/get/delete 与 pods 的 list/get 权限")
		case apierrors.IsAlreadyExists(err):
			return JobResult{}, NewError(ErrJobCreateFailed, "同名数据任务 Job 已存在: "+job.Name)
		case isTimeoutError(err):
			return JobResult{}, NewError(ErrPreflight, "创建任务 Job 超时，请检查目标集群网络连通性")
		default:
			return JobResult{}, NewError(ErrJobCreateFailed, "创建任务 Job 失败: "+err.Error())
		}
	}

	res := JobResult{JobName: job.Name}
	deadline := time.Now().Add(timeout + 30*time.Second)
	ticker := time.NewTicker(jobPollInterval)
	defer ticker.Stop()
loop:
	for {
		cur, getErr := c.cs.BatchV1().Jobs(namespace).Get(ctx, job.Name, metav1.GetOptions{})
		switch {
		case getErr == nil:
			if done, status, message := jobTerminal(cur); done {
				res.Status = status
				res.Message = message
				break loop
			}
		case apierrors.IsNotFound(getErr):
			res.Status = JobStatusFailed
			res.Message = "任务 Job 已被删除"
			break loop
		case apierrors.IsForbidden(getErr):
			res.Status = JobStatusFailed
			res.Message = "无权读取数据任务 Job 状态"
			break loop
		}
		select {
		case <-ctx.Done():
			res.Status = JobStatusTimedOut
			res.Message = "任务执行超时"
			break loop
		case <-ticker.C:
		}
		if time.Now().After(deadline) {
			res.Status = JobStatusTimedOut
			res.Message = "任务执行超时"
			break
		}
	}

	logCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res.Logs = c.collectJobLogs(logCtx, namespace, job.Name)
	propagation := metav1.DeletePropagationBackground
	_ = c.cs.BatchV1().Jobs(namespace).Delete(logCtx, job.Name, metav1.DeleteOptions{PropagationPolicy: &propagation})
	return res, nil
}

func (c *KubeCluster) collectJobLogs(ctx context.Context, namespace, jobName string) string {
	pods, err := c.cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + jobName})
	if err != nil {
		return ""
	}
	var buf strings.Builder
	for _, pod := range pods.Items {
		containers := make([]string, 0, len(pod.Spec.Containers))
		for _, ct := range pod.Spec.Containers {
			containers = append(containers, ct.Name)
		}
		if len(containers) == 0 {
			containers = []string{dataTaskJobContainerName}
		}
		for _, ct := range containers {
			text := strings.TrimRight(c.podLog(ctx, namespace, pod.Name, ct, false, 500), "\n")
			if text == "" {
				continue
			}
			fmt.Fprintf(&buf, "== pod/%s container/%s ==\n%s\n", pod.Name, ct, text)
			if buf.Len() >= dataTaskJobLogLimit {
				return buf.String()
			}
		}
	}
	return buf.String()
}
