// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// AppSpec 状态（与方案 2.1 状态机一致）。
const (
	StatusDraft          = "DRAFT"
	StatusNeedsInput     = "NEEDS_INPUT"
	StatusPendingConfirm = "PENDING_CONFIRM"
	StatusConfirmed      = "CONFIRMED"
	StatusSuperseded     = "SUPERSEDED"
)

// Issue 是一条语义校验结论。
type Issue struct {
	Field    string `json:"field"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

// ValidationInput 是一次语义校验的全部输入。
type ValidationInput struct {
	Spec           AppSpec
	Evidence       Evidence
	AllowedDigests []string
	ExistingHosts  []string
	Quota          map[string]string
	RawJSON        json.RawMessage
}

// ValidationResult 是校验结果；Status 直接写入 deployment_spec。
type ValidationResult struct {
	Status   string  `json:"status"`
	Issues   []Issue `json:"issues"`
	FillRate float64 `json:"fill_rate"`
}

// Blocking 表示是否阻断确认。
func (r ValidationResult) Blocking() bool {
	return r.Status == StatusNeedsInput
}

var (
	digestPattern  = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	dnsNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	volumeNameRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// Validate 执行 Schema 校验 + 语义校验 + 置信度闸门。
func Validate(in ValidationInput) ValidationResult {
	issues := []Issue{}
	add := func(field, code, message, severity string) {
		issues = append(issues, Issue{Field: field, Code: code, Message: message, Severity: severity})
	}

	// 1. 结构校验。
	for _, problem := range SchemaIssues(in.Spec) {
		add(problem.Field, problem.Code, problem.Message, SeverityError)
	}

	// 2. 必填字段必须有值且置信度达标。
	requiredPaths := append([]string{}, RequiredFields()...)
	if in.Spec.Ingress.Enabled {
		requiredPaths = append(requiredPaths, "ingress.host", "ingress.path")
	}
	for path := range in.Evidence.Fields {
		if in.Evidence.Fields[path].Required && !containsString(requiredPaths, path) {
			requiredPaths = append(requiredPaths, path)
		}
	}
	sort.Strings(requiredPaths)
	flat := FlattenSpec(in.Spec)
	for _, path := range requiredPaths {
		value := strings.TrimSpace(flat[path])
		// 环境变量已改为 secretRef 引用时，明文 value 为空是合法状态。
		if value == "" && strings.HasPrefix(path, "env[") && strings.HasSuffix(path, "].value") {
			indexText := strings.TrimSuffix(strings.TrimPrefix(path, "env["), "].value")
			if idx, err := strconv.Atoi(indexText); err == nil && idx >= 0 && idx < len(in.Spec.Env) {
				if in.Spec.Env[idx].SecretRef != nil {
					value = "secretRef:" + in.Spec.Env[idx].SecretRef.Name
				} else if in.Spec.Env[idx].ConfigMapRef != nil {
					value = "configMapRef:" + in.Spec.Env[idx].ConfigMapRef.Name
				}
			}
		}
		meta, hasMeta := in.Evidence.Get(path)
		if value == "" {
			add(path, "REQUIRED_EMPTY", "必填字段为空，请补全后确认", SeverityNeedsInput)
			continue
		}
		if !hasMeta {
			add(path, "NO_EVIDENCE", "缺少字段来源，需用户确认", SeverityNeedsInput)
			continue
		}
		if meta.Origin != OriginUser && meta.Confidence < MinConfidence {
			add(path, "LOW_CONFIDENCE", fmt.Sprintf("置信度 %.2f 低于阈值 %.2f，需用户确认", meta.Confidence, MinConfidence), SeverityNeedsInput)
		}
	}

	// 3. 镜像必须是已推送的 digest。
	if in.Spec.Image.Digest != "" && !digestPattern.MatchString(in.Spec.Image.Digest) {
		add("image.digest", "IMAGE_INVALID_DIGEST", "镜像必须使用 sha256:<64 位十六进制> 的 digest 引用", SeverityError)
	}
	if len(in.AllowedDigests) > 0 {
		found := false
		for _, d := range in.AllowedDigests {
			if strings.EqualFold(d, in.Spec.Image.Digest) {
				found = true
				break
			}
		}
		if !found {
			add("image.digest", "IMAGE_NOT_PUSHED", "镜像 digest 不属于当前项目已推送的产物", SeverityError)
		}
	}

	// 4. 端口必须 ⊆ Dockerfile EXPOSE。
	containerPorts := map[int]bool{}
	for i, p := range in.Spec.Ports {
		containerPorts[p.ContainerPort] = true
		if len(in.Evidence.Facts.ExposedPorts) > 0 && !containsInt(in.Evidence.Facts.ExposedPorts, p.ContainerPort) {
			add(fmt.Sprintf("ports[%d].container_port", i), "PORT_NOT_EXPOSED",
				fmt.Sprintf("端口 %d 不在 Dockerfile EXPOSE 中", p.ContainerPort), SeverityError)
		}
	}
	for name, probe := range map[string]*Probe{"readiness": in.Spec.Probes.Readiness, "liveness": in.Spec.Probes.Liveness} {
		if probe == nil || probe.Port == 0 {
			continue
		}
		if !containerPorts[probe.Port] {
			add("probes."+name+".port", "PROBE_PORT_NOT_IN_CONTAINER",
				fmt.Sprintf("%s 探针端口 %d 不在容器端口内", name, probe.Port), SeverityError)
		}
	}

	// 5. Ingress host 合法且不与同 namespace 已有 Ingress 冲突。
	if in.Spec.Ingress.Enabled {
		host := strings.TrimSpace(in.Spec.Ingress.Host)
		if host != "" {
			if len(host) > 253 || !dnsNamePattern.MatchString(host) || !strings.Contains(host, ".") {
				add("ingress.host", "HOST_INVALID", "Ingress host 不是合法 DNS 名称", SeverityError)
			}
			for _, existing := range in.ExistingHosts {
				if strings.EqualFold(strings.TrimSpace(existing), host) {
					add("ingress.host", "HOST_CONFLICT", "host 已被同 namespace 的其他应用占用", SeverityError)
					break
				}
			}
		}
		if in.Spec.Ingress.Path != "" && !strings.HasPrefix(in.Spec.Ingress.Path, "/") {
			add("ingress.path", "PATH_INVALID", "Ingress path 必须以 / 开头", SeverityError)
		}
		if in.Spec.Ingress.TLSSecret != "" && !volumeNameRe.MatchString(in.Spec.Ingress.TLSSecret) {
			add("ingress.tls_secret", "TLS_SECRET_INVALID", "TLS Secret 名称必须是合法 DNS label", SeverityError)
		}
	}

	// 6. 资源不得超过 namespace ResourceQuota。
	checkQuota(&issues, "resources.requests.cpu", in.Spec.Resources.Requests.CPU, quotaValue(in.Quota, "requests.cpu", "cpu"), true)
	checkQuota(&issues, "resources.requests.memory", in.Spec.Resources.Requests.Memory, quotaValue(in.Quota, "requests.memory", "memory"), false)
	checkQuota(&issues, "resources.limits.cpu", in.Spec.Resources.Limits.CPU, quotaValue(in.Quota, "limits.cpu"), true)
	checkQuota(&issues, "resources.limits.memory", in.Spec.Resources.Limits.Memory, quotaValue(in.Quota, "limits.memory"), false)

	// 7. 危险字段拦截：直接扫描原始 JSON，防止绕过结构化字段注入。
	raw := in.RawJSON
	if len(raw) == 0 {
		raw, _ = json.Marshal(in.Spec)
	}
	for _, problem := range scanForbidden(raw) {
		add(problem.Field, problem.Code, problem.Message, SeverityError)
	}
	for _, problem := range scanVolumePolicy(raw) {
		add(problem.Field, problem.Code, problem.Message, SeverityError)
	}

	// 8. 环境变量：明文、secretRef、configMapRef 三选一，且引用字段必须完整合法。
	for i, env := range in.Spec.Env {
		field := fmt.Sprintf("env[%d]", i)
		refs := 0
		if env.SecretRef != nil {
			refs++
		}
		if env.ConfigMapRef != nil {
			refs++
		}
		if env.Value != "" && refs > 0 {
			add(field, "ENV_AMBIGUOUS", "环境变量不能同时设置 value 与 secret_ref / config_map_ref", SeverityError)
		}
		if refs > 1 {
			add(field, "ENV_AMBIGUOUS", "secret_ref 与 config_map_ref 只能二选一", SeverityError)
		}
		if env.SecretRef != nil {
			if env.SecretRef.Name == "" || env.SecretRef.Key == "" {
				add(field, "ENV_SECRET_INCOMPLETE", "secret_ref 必须包含 name 与 key", SeverityError)
			} else if !volumeNameRe.MatchString(env.SecretRef.Name) {
				add(field, "ENV_SECRET_NAME_INVALID", "secret_ref.name 必须是合法 DNS label", SeverityError)
			}
		}
		if env.ConfigMapRef != nil {
			if env.ConfigMapRef.Name == "" || env.ConfigMapRef.Key == "" {
				add(field, "ENV_CONFIGMAP_INCOMPLETE", "config_map_ref 必须包含 name 与 key", SeverityError)
			} else if !volumeNameRe.MatchString(env.ConfigMapRef.Name) {
				add(field, "ENV_CONFIGMAP_NAME_INVALID", "config_map_ref.name 必须是合法 DNS label", SeverityError)
			}
		}
		if !envNamePattern.MatchString(env.Name) {
			add(field, "ENV_NAME_INVALID", "环境变量名非法", SeverityError)
		}
		// Kubernetes 不会展开 ${VAR}，写进 Pod 会变成字面量并破坏运行时（例如 PATH）。
		if strings.Contains(env.Value, "${") {
			add(field+".value", "ENV_VALUE_NOT_EXPANDED",
				"环境变量值不支持 ${VAR} 展开，请填写具体值或留空", SeverityError)
		}
	}

	// 9. strategy 只允许 RollingUpdate / Recreate。
	switch in.Spec.Strategy.Type {
	case "", "RollingUpdate", "Recreate":
	default:
		add("strategy.type", "STRATEGY_INVALID", "strategy.type 只能是 RollingUpdate 或 Recreate", SeverityError)
	}

	status := StatusPendingConfirm
	for _, issue := range issues {
		if issue.Severity == SeverityError || issue.Severity == SeverityNeedsInput {
			status = StatusNeedsInput
			break
		}
	}
	sortIssues(issues)
	return ValidationResult{Status: status, Issues: issues, FillRate: FillRate(in.Spec, in.Evidence)}
}

func checkQuota(issues *[]Issue, field, request, quota string, cpu bool) {
	if strings.TrimSpace(request) == "" || strings.TrimSpace(quota) == "" {
		return
	}
	got, ok := parseQuantity(request, cpu)
	if !ok {
		*issues = append(*issues, Issue{Field: field, Code: "QUANTITY_INVALID", Message: "资源值不是合法 quantity", Severity: SeverityError})
		return
	}
	limit, ok := parseQuantity(quota, cpu)
	if !ok {
		return
	}
	if got > limit {
		*issues = append(*issues, Issue{Field: field, Code: "QUOTA_EXCEEDED", Message: "资源请求超过 namespace ResourceQuota", Severity: SeverityError})
	}
}

func quotaValue(quota map[string]string, keys ...string) string {
	if quota == nil {
		return ""
	}
	for _, key := range keys {
		if v, ok := quota[key]; ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ParseQuantity 解析 CPU（m 后缀）或内存 quantity，供部署预检复用。
func ParseQuantity(value string, cpu bool) (float64, bool) {
	return parseQuantity(value, cpu)
}

// parseQuantity 解析 CPU（m 后缀）与内存（Ki/Mi/Gi 等）为可比较数值。
func parseQuantity(value string, cpu bool) (float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	units := map[string]float64{}
	if cpu {
		units = map[string]float64{"m": 0.001, "": 1}
	} else {
		units = map[string]float64{
			"": 1, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12,
			"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40,
		}
	}
	for suffix, scale := range units {
		if suffix != "" && !strings.HasSuffix(value, suffix) {
			continue
		}
		number := strings.TrimSuffix(value, suffix)
		if suffix == "" && strings.HasSuffix(value, "m") {
			continue
		}
		n, err := strconv.ParseFloat(number, 64)
		if err != nil {
			continue
		}
		return n * scale, true
	}
	return 0, false
}

// ForbiddenIssues 对外暴露危险字段扫描，供 API 在反序列化前拦截。
func ForbiddenIssues(raw json.RawMessage) []Issue {
	return scanForbidden(raw)
}

// scanForbidden 递归扫描原始 JSON 中的危险字段。
func scanForbidden(raw json.RawMessage) []Issue {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return []Issue{{Field: "", Code: "INVALID_JSON", Message: "AppSpec 不是合法 JSON", Severity: SeverityError}}
	}
	issues := []Issue{}
	var walk func(prefix string, value any)
	walk = func(prefix string, value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, child := range v {
				field := key
				if prefix != "" {
					field = prefix + "." + key
				}
				lower := strings.ToLower(key)
				switch lower {
				case "hostpath", "hostnetwork", "hostpid", "hostipc", "hostport":
					issues = append(issues, Issue{Field: field, Code: "FORBIDDEN_FIELD", Message: "禁止使用 " + key + " 字段", Severity: SeverityError})
				case "privileged":
					if b, ok := child.(bool); !ok || b {
						issues = append(issues, Issue{Field: field, Code: "FORBIDDEN_FIELD", Message: "禁止 privileged 容器", Severity: SeverityError})
					}
				case "runasuser":
					if n, ok := toFloat(child); ok && n == 0 {
						issues = append(issues, Issue{Field: field, Code: "FORBIDDEN_FIELD", Message: "禁止以 root（runAsUser: 0）运行", Severity: SeverityError})
					}
				}
				if s, ok := child.(string); ok && strings.Contains(s, "/var/run/docker.sock") {
					issues = append(issues, Issue{Field: field, Code: "FORBIDDEN_FIELD", Message: "禁止挂载宿主 Docker socket", Severity: SeverityError})
				}
				walk(field, child)
			}
		case []any:
			for i, child := range v {
				walk(fmt.Sprintf("%s[%d]", prefix, i), child)
			}
		}
	}
	walk("", root)
	return issues
}

// scanVolumePolicy 扫描原始 JSON：volumes 只允许 PVC 或 host_path 来源，挂载不能直接写 claim_name。
// 这些字段不在结构体中，用原始 JSON 拦截可给出明确错误码，而不是笼统的反序列化失败。
func scanVolumePolicy(raw json.RawMessage) []Issue {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil
	}
	issues := []Issue{}
	if body, ok := root["volumes"]; ok {
		var volumes []map[string]json.RawMessage
		if err := json.Unmarshal(body, &volumes); err == nil {
			for i, volume := range volumes {
				for key := range volume {
					if key == "name" || key == "persistent_volume_claim" || key == "host_path" {
						continue
					}
					issues = append(issues, Issue{
						Field:    fmt.Sprintf("volumes[%d].%s", i, key),
						Code:     CodeVolumeInvalid,
						Message:  "volumes 只支持 persistent_volume_claim 或 host_path 来源（不做 NFS/emptyDir/secret/configMap）",
						Severity: SeverityError,
					})
				}
				if pvc, ok := volume["persistent_volume_claim"]; ok {
					var source map[string]json.RawMessage
					if err := json.Unmarshal(pvc, &source); err == nil {
						for key := range source {
							if key == "claim_name" || key == "read_only" {
								continue
							}
							issues = append(issues, Issue{
								Field:    fmt.Sprintf("volumes[%d].persistent_volume_claim.%s", i, key),
								Code:     CodeVolumeInvalid,
								Message:  "persistent_volume_claim 只支持 claim_name 与 read_only",
								Severity: SeverityError,
							})
						}
					}
				}
				if hp, ok := volume["host_path"]; ok {
					var source map[string]json.RawMessage
					if err := json.Unmarshal(hp, &source); err == nil {
						for key := range source {
							if key == "path" || key == "type" {
								continue
							}
							issues = append(issues, Issue{
								Field:    fmt.Sprintf("volumes[%d].host_path.%s", i, key),
								Code:     CodeVolumeInvalid,
								Message:  "host_path 只支持 path 与 type",
								Severity: SeverityError,
							})
						}
					}
				}
			}
		}
	}
	if body, ok := root["volume_mounts"]; ok {
		var mounts []map[string]json.RawMessage
		if err := json.Unmarshal(body, &mounts); err == nil {
			for i, mount := range mounts {
				if _, ok := mount["claim_name"]; ok {
					issues = append(issues, Issue{
						Field:    fmt.Sprintf("volume_mounts[%d].claim_name", i),
						Code:     CodeVolumeMountInvalid,
						Message:  "挂载只能通过 name 引用本 AppSpec 的存储卷，不能直接写 claimName",
						Severity: SeverityError,
					})
				}
			}
		}
	}
	return issues
}

func toFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(v, 64)
		return n, err == nil
	}
	return 0, false
}

func sortIssues(issues []Issue) {
	rank := map[string]int{SeverityError: 0, SeverityNeedsInput: 1, SeverityWarning: 2}
	sort.SliceStable(issues, func(i, j int) bool {
		if rank[issues[i].Severity] != rank[issues[j].Severity] {
			return rank[issues[i].Severity] < rank[issues[j].Severity]
		}
		if issues[i].Field != issues[j].Field {
			return issues[i].Field < issues[j].Field
		}
		return issues[i].Code < issues[j].Code
	})
}

func containsInt(values []int, target int) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
