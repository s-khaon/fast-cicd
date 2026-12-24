// SPDX-License-Identifier: Apache-2.0

package ai

import "encoding/json"

// 模型常见的 Kubernetes 命名与 camelCase 别名。
// 只重命名已知的 AppSpec 结构字段；其余未知字段原样保留，继续由严格反序列化拦截。
var (
	appSpecTopAliases = map[string]string{
		"schemaVersion": "schema_version",
		"configMaps":    "config_maps",
		"volumeMounts":  "volume_mounts",
		"envFrom":       "env_from",
	}
	imageAliases = map[string]string{
		"imagePullPolicy": "image_pull_policy",
	}
	portAliases = map[string]string{
		"containerPort": "container_port",
		"servicePort":   "service_port",
	}
	envAliases = map[string]string{
		"secretRef":       "secret_ref",
		"configMapKeyRef": "config_map_ref",
	}
	volumeAliases = map[string]string{
		"persistentVolumeClaim": "persistent_volume_claim",
	}
	pvcAliases = map[string]string{
		"claimName": "claim_name",
		"readOnly":  "read_only",
	}
	volumeMountAliases = map[string]string{
		"mountPath": "mount_path",
		"subPath":   "sub_path",
		"readOnly":  "read_only",
	}
	ingressAliases = map[string]string{
		"pathType":  "path_type",
		"tlsSecret": "tls_secret",
	}
	strategyAliases = map[string]string{
		"maxSurge":       "max_surge",
		"maxUnavailable": "max_unavailable",
	}
	configMapAliases = map[string]string{
		"mountPath": "mount_path",
	}
	managedSecretAliases = map[string]string{
		"stringData": "string_data",
		"mountPath":  "mount_path",
	}
	envFromAliases = map[string]string{
		"configMapRef": "config_map_ref",
		"secretRef":    "secret_ref",
	}
	probeAliases = map[string]string{
		"initialDelaySeconds": "initial_delay_seconds",
		"periodSeconds":       "period_seconds",
		"timeoutSeconds":      "timeout_seconds",
		"failureThreshold":    "failure_threshold",
	}
)

// normalizeAIAppSpecJSON 把大模型常见的 Kubernetes 探针写法
// （httpGet/http_get 包裹、camelCase 计时字段）归一化为 AppSpec v1 结构。
// 只处理已知别名，不在白名单内的字段保留给后续 DisallowUnknownFields 拒绝。
func normalizeAIAppSpecJSON(content string) string {
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		return content
	}
	renameObjectKeys(root, appSpecTopAliases)

	renameNestedObject(root, "image", imageAliases)
	normalizeArrayObjects(root, "ports", portAliases)
	normalizeArrayObjects(root, "env", envAliases)
	normalizeVolumeObjects(root)
	normalizeArrayObjects(root, "volume_mounts", volumeMountAliases)
	renameNestedObject(root, "ingress", ingressAliases)
	renameNestedObject(root, "strategy", strategyAliases)
	normalizeArrayObjects(root, "config_maps", configMapAliases)
	normalizeArrayObjects(root, "secrets", managedSecretAliases)
	normalizeArrayObjects(root, "env_from", envFromAliases)
	normalizeProbes(root)

	normalized, err := json.Marshal(root)
	if err != nil {
		return content
	}
	return string(normalized)
}

func renameObjectKeys(obj map[string]json.RawMessage, aliases map[string]string) {
	for alias, target := range aliases {
		if value, ok := obj[alias]; ok {
			if _, exists := obj[target]; !exists {
				obj[target] = value
			}
			delete(obj, alias)
		}
	}
}

func renameNestedObject(root map[string]json.RawMessage, field string, aliases map[string]string) {
	raw, ok := root[field]
	if !ok || len(aliases) == 0 {
		return
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	renameObjectKeys(obj, aliases)
	if body, err := json.Marshal(obj); err == nil {
		root[field] = body
	}
}

func normalizeArrayObjects(root map[string]json.RawMessage, field string, aliases map[string]string) {
	raw, ok := root[field]
	if !ok || len(aliases) == 0 {
		return
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	for _, item := range items {
		renameObjectKeys(item, aliases)
	}
	if body, err := json.Marshal(items); err == nil {
		root[field] = body
	}
}

func normalizeVolumeObjects(root map[string]json.RawMessage) {
	raw, ok := root["volumes"]
	if !ok {
		return
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	for _, item := range items {
		renameObjectKeys(item, volumeAliases)
		if pvcRaw, ok := item["persistent_volume_claim"]; ok {
			var pvc map[string]json.RawMessage
			if err := json.Unmarshal(pvcRaw, &pvc); err == nil {
				renameObjectKeys(pvc, pvcAliases)
				if body, err := json.Marshal(pvc); err == nil {
					item["persistent_volume_claim"] = body
				}
			}
		}
	}
	if body, err := json.Marshal(items); err == nil {
		root["volumes"] = body
	}
}

func normalizeProbes(root map[string]json.RawMessage) {
	raw, ok := root["probes"]
	if !ok {
		return
	}
	var probes map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probes); err != nil {
		return
	}
	for _, field := range []string{"readiness", "liveness"} {
		if probeRaw, ok := probes[field]; ok {
			probes[field] = normalizeProbe(probeRaw)
		}
	}
	if body, err := json.Marshal(probes); err == nil {
		root["probes"] = body
	}
}

func normalizeProbe(raw json.RawMessage) json.RawMessage {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return raw
	}
	for _, wrapper := range []string{"httpGet", "http_get"} {
		innerRaw, ok := probe[wrapper]
		if !ok {
			continue
		}
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(innerRaw, &inner); err == nil {
			delete(probe, wrapper)
			for key, value := range inner {
				if _, exists := probe[key]; !exists {
					probe[key] = value
				}
			}
		}
	}
	renameObjectKeys(probe, probeAliases)
	body, err := json.Marshal(probe)
	if err != nil {
		return raw
	}
	return body
}
