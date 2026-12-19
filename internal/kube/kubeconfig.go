// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"encoding/json"
	"os"
	"strings"
)

// LoadKubeconfigFile 读取本地 kubeconfig，仅用于显式的本地 deploy-check。
// 内容不会被持久化或输出；服务端的 target 仍使用加密存储的凭证。
func LoadKubeconfigFile(path string) (AuthPayload, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return AuthPayload{}, NewError("KUBECONFIG_REQUIRED", "未提供 kubeconfig 路径")
	}
	info, err := os.Stat(path)
	if err != nil {
		return AuthPayload{}, NewError("KUBECONFIG_READ_ERROR", "无法读取 kubeconfig")
	}
	if info.Size() > 1<<20 {
		return AuthPayload{}, NewError("KUBECONFIG_TOO_LARGE", "kubeconfig 超过 1MiB")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return AuthPayload{}, NewError("KUBECONFIG_READ_ERROR", "无法读取 kubeconfig")
	}
	payload := AuthPayload{AuthType: AuthKubeconfig, Kubeconfig: string(body)}
	bodyJSON, err := json.Marshal(payload)
	if err != nil {
		return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "kubeconfig 序列化失败")
	}
	if _, err := ParseAuthPayload(bodyJSON); err != nil {
		return AuthPayload{}, err
	}
	return payload, nil
}
