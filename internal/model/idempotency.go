// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// BuildKeyInput 是构建幂等键的全部输入。
// 同一 commit 但构建参数、镜像仓库或仓库凭证不同，都必须生成新的构建与新的镜像 digest。
type BuildKeyInput struct {
	SpaceID              string   `json:"space_id"`
	ProjectID            string   `json:"project_id"`
	CommitSHA            string   `json:"commit_sha"`
	Ref                  string   `json:"ref"`
	DockerfilePath       string   `json:"dockerfile_path"`
	ImageRegistry        string   `json:"image_registry"`
	ImageRepository      string   `json:"image_repository"`
	RegistryCredentialID string   `json:"registry_credential_id"`
	BuildArgsHash        string   `json:"build_args_hash"`
	SecretIDs            []string `json:"secret_ids"`
	// Tags 仅在自定义镜像 tag 时写入，保持默认构建的幂等键与历史一致。
	Tags []string `json:"tags,omitempty"`
	// Targets 仅在多 Dockerfile 构建时写入，保持单目标幂等键与历史一致。
	Targets []string `json:"targets,omitempty"`
}

// BuildArgsHash 返回 build_args 的稳定 hash（键排序由 encoding/json 保证）。
func BuildArgsHash(args map[string]string) string {
	if len(args) == 0 {
		return ""
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// BuildIdempotencyKey 计算构建幂等键；输入相同才复用已有构建。
func BuildIdempotencyKey(in BuildKeyInput) string {
	secretIDs := append([]string(nil), in.SecretIDs...)
	sort.Strings(secretIDs)
	in.SecretIDs = secretIDs
	canonical, err := json.Marshal(in)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}
