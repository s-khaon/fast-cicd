// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// 自升级使用的 in-cluster 身份。
const (
	SelfDispatchUserAgent = "fast-cicd-self-dispatch"
	SelfUpgraderUserAgent = "fast-cicd-self-upgrader"
)

// InClusterClientset 使用 Pod 内挂载的 ServiceAccount token 构造客户端。
// 控制面 Pod 使用 dispatcher SA，升级 Job Pod 使用 upgrader SA；两者都不读 Secret。
// 在 Pod 外调用返回 NOT_IN_CLUSTER，调用方必须显式拒绝而不是回退到本地 kubeconfig。
func InClusterClientset(userAgent string) (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, NewError("NOT_IN_CLUSTER", "仅能在 Kubernetes Pod 内使用 in-cluster 凭据", err.Error())
	}
	cfg.Timeout = 15 * time.Second
	cfg.UserAgent = userAgent
	// 固定 JSON 协商，便于审计与测试断言请求体。
	cfg.ContentType = "application/json"
	cfg.AcceptContentTypes = "application/json"
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, NewError("API_UNREACHABLE", "无法初始化 in-cluster Kubernetes 客户端", err.Error())
	}
	return cs, nil
}
