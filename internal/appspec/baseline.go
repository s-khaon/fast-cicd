// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Baseline 是纯规则生成的 AppSpec 与证据（不调用任何 AI）。
type Baseline struct {
	Spec     AppSpec
	Evidence Evidence
}

// BuildBaseline 根据证据生成 AppSpec。规则优先复用仓库已有清单，
// 其次使用 Dockerfile 事实，最后才使用保守默认值（低置信度）。
func BuildBaseline(f Facts) Baseline {
	ev := NewEvidence()
	ev.Facts = f
	spec := AppSpec{SchemaVersion: SchemaVersion}
	spec.App.Name = sanitizeName(f.AppName)
	ev.Set("app.name", FieldMeta{Source: "rule:project-name", Confidence: 1, Required: true, Origin: OriginRule})

	spec.Image.Repository = strings.TrimSpace(f.ImageRepository)
	spec.Image.Digest = strings.TrimSpace(f.ImageDigest)
	// 平台部署固定 digest；Always 强制每次从镜像仓库校验拉取，避免单节点本地缓存掩盖
	// 未推送/凭证缺失，多节点环境下行为也一致。需要离线缓存时可在向导中改为 IfNotPresent。
	spec.Image.ImagePullPolicy = "Always"
	imageSource := "image_artifact:" + f.ImageArtifactID
	if f.ImageArtifactID == "" {
		imageSource = "build:digest"
	}
	ev.Set("image.repository", FieldMeta{Source: imageSource, Confidence: 1, Required: true, Origin: OriginImageRecord})
	ev.Set("image.digest", FieldMeta{Source: imageSource, Confidence: 1, Required: true, Origin: OriginImageRecord})
	ev.Set("image.image_pull_policy", FieldMeta{Source: "rule:pull-policy", Confidence: 0.9, Origin: OriginRule})

	// replicas
	if f.ManifestReplicas > 0 {
		spec.Replicas = f.ManifestReplicas
		ev.Set("replicas", FieldMeta{Source: f.ManifestSource, Confidence: 1, Required: true, Origin: OriginManifest})
	} else {
		spec.Replicas = 1
		ev.Set("replicas", FieldMeta{Source: "rule:default-replicas", Confidence: 0.7, Required: true, Origin: OriginDefault})
	}

	// ports：已有清单 > Dockerfile EXPOSE > 类型默认（低置信度）。
	ports, portSource, portConfidence, origin := derivePorts(f)
	spec.Ports = ports
	for i := range ports {
		meta := FieldMeta{Source: portSource, Confidence: portConfidence, Required: i == 0, Origin: origin}
		ev.Set(fmt.Sprintf("ports[%d].container_port", i), meta)
		ev.Set(fmt.Sprintf("ports[%d].service_port", i), meta)
		ev.Set(fmt.Sprintf("ports[%d].name", i), FieldMeta{Source: portSource, Confidence: portConfidence, Origin: origin})
	}

	// env：敏感值不落库、不显示示例值，只保留字段名并要求用户确认。
	spec.Env = deriveEnv(f, ev)

	// resources
	if f.ManifestResources != nil {
		spec.Resources = *f.ManifestResources
		ev.Set("resources.requests.cpu", FieldMeta{Source: f.ManifestResourcesSrc, Confidence: 1, Required: true, Origin: OriginManifest})
		ev.Set("resources.requests.memory", FieldMeta{Source: f.ManifestResourcesSrc, Confidence: 1, Required: true, Origin: OriginManifest})
		ev.Set("resources.limits.cpu", FieldMeta{Source: f.ManifestResourcesSrc, Confidence: 1, Origin: OriginManifest})
		ev.Set("resources.limits.memory", FieldMeta{Source: f.ManifestResourcesSrc, Confidence: 1, Origin: OriginManifest})
	} else {
		spec.Resources = Resources{
			Requests: ResourceList{CPU: "100m", Memory: "128Mi"},
			Limits:   ResourceList{CPU: "500m", Memory: "512Mi"},
		}
		ev.Set("resources.requests.cpu", FieldMeta{Source: "rule:resource-default", Confidence: 0.6, Required: true, Origin: OriginDefault})
		ev.Set("resources.requests.memory", FieldMeta{Source: "rule:resource-default", Confidence: 0.6, Required: true, Origin: OriginDefault})
		ev.Set("resources.limits.cpu", FieldMeta{Source: "rule:resource-default", Confidence: 0.6, Origin: OriginDefault})
		ev.Set("resources.limits.memory", FieldMeta{Source: "rule:resource-default", Confidence: 0.6, Origin: OriginDefault})
	}

	// probes
	firstPort := 8080
	if len(spec.Ports) > 0 {
		firstPort = spec.Ports[0].ContainerPort
	}
	if f.ManifestProbes != nil {
		spec.Probes = *f.ManifestProbes
		if spec.Probes.Readiness != nil {
			ev.Set("probes.readiness.path", FieldMeta{Source: f.ManifestProbesSrc, Confidence: 1, Required: true, Origin: OriginManifest})
			ev.Set("probes.readiness.port", FieldMeta{Source: f.ManifestProbesSrc, Confidence: 1, Required: true, Origin: OriginManifest})
		}
		if spec.Probes.Liveness != nil {
			ev.Set("probes.liveness.path", FieldMeta{Source: f.ManifestProbesSrc, Confidence: 1, Origin: OriginManifest})
			ev.Set("probes.liveness.port", FieldMeta{Source: f.ManifestProbesSrc, Confidence: 1, Origin: OriginManifest})
		}
	}
	if spec.Probes.Readiness == nil {
		probe := &Probe{Path: f.HealthPath, Port: firstPort, InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3}
		spec.Probes.Readiness = probe
		copied := *probe
		copied.InitialDelaySeconds = 15
		spec.Probes.Liveness = &copied
		ev.Set("probes.readiness.path", FieldMeta{Source: firstNonEmpty(f.HealthPathSource, "rule:probe"), Confidence: 0.6, Required: true, Origin: OriginRule})
		ev.Set("probes.readiness.port", FieldMeta{Source: "rule:probe-port", Confidence: 0.6, Required: true, Origin: OriginRule})
		ev.Set("probes.liveness.path", FieldMeta{Source: firstNonEmpty(f.HealthPathSource, "rule:probe"), Confidence: 0.6, Origin: OriginRule})
		ev.Set("probes.liveness.port", FieldMeta{Source: "rule:probe-port", Confidence: 0.6, Origin: OriginRule})
	}

	// ingress
	if f.ManifestIngress != nil {
		spec.Ingress = *f.ManifestIngress
		ev.Set("ingress.enabled", FieldMeta{Source: f.ManifestIngressSrc, Confidence: 1, Origin: OriginManifest})
		ev.Set("ingress.host", FieldMeta{Source: f.ManifestIngressSrc, Confidence: 1, Required: true, Origin: OriginManifest})
		ev.Set("ingress.path", FieldMeta{Source: f.ManifestIngressSrc, Confidence: 1, Required: true, Origin: OriginManifest})
		ev.Set("ingress.tls", FieldMeta{Source: f.ManifestIngressSrc, Confidence: 1, Origin: OriginManifest})
	} else if f.BaseDomain != "" {
		spec.Ingress = Ingress{
			Enabled:  true,
			Host:     sanitizeName(f.AppName) + "." + strings.TrimSpace(f.BaseDomain),
			Path:     "/",
			PathType: "Prefix",
			TLS:      true,
		}
		ev.Set("ingress.enabled", FieldMeta{Source: "rule:base-domain", Confidence: 0.8, Origin: OriginRule})
		ev.Set("ingress.host", FieldMeta{Source: "rule:base-domain", Confidence: 0.55, Required: true, Origin: OriginRule, Note: "host 由规则拼接，需用户确认"})
		ev.Set("ingress.path", FieldMeta{Source: "rule:default-path", Confidence: 0.9, Required: true, Origin: OriginRule})
		ev.Set("ingress.tls", FieldMeta{Source: "rule:default-tls", Confidence: 0.8, Origin: OriginRule})
	} else {
		spec.Ingress = Ingress{Enabled: false}
		ev.Set("ingress.enabled", FieldMeta{Source: "rule:no-base-domain", Confidence: 0.9, Origin: OriginRule})
	}

	// strategy
	if f.ManifestStrategy != nil {
		spec.Strategy = *f.ManifestStrategy
		ev.Set("strategy.type", FieldMeta{Source: f.ManifestStrategySrc, Confidence: 1, Origin: OriginManifest})
	} else {
		spec.Strategy = Strategy{Type: "RollingUpdate", MaxSurge: "25%", MaxUnavailable: "25%"}
		ev.Set("strategy.type", FieldMeta{Source: "rule:default-strategy", Confidence: 0.9, Origin: OriginRule})
	}

	ev.FillRate = FillRate(spec, ev)
	return Baseline{Spec: spec, Evidence: ev}
}

func derivePorts(f Facts) ([]Port, string, float64, string) {
	if len(f.ManifestPorts) > 0 {
		src := f.ManifestSource
		if s, ok := f.ManifestPortSources[strconv.Itoa(f.ManifestPorts[0])]; ok && s != "" {
			src = s
		}
		return portsFromInts(f.ManifestPorts), src, 1, OriginManifest
	}
	if len(f.ExposedPorts) > 0 {
		src := f.DockerfilePath
		if s, ok := f.ExposedPortSources[strconv.Itoa(f.ExposedPorts[0])]; ok && s != "" {
			src = s
		}
		return portsFromInts(f.ExposedPorts), src, 0.95, OriginDockerfile
	}
	defaults := map[string][]int{
		"node":   {3000},
		"python": {8000},
		"go":     {8080},
		"java":   {8080},
		"static": {80},
	}
	ports := defaults[f.DetectedType]
	if len(ports) == 0 {
		ports = []int{8080}
	}
	return portsFromInts(ports), "rule:port-default", 0.5, OriginDefault
}

func portsFromInts(ports []int) []Port {
	out := make([]Port, 0, len(ports))
	for i, port := range ports {
		name := "http"
		if i > 0 {
			name = "http-" + strconv.Itoa(port)
		}
		out = append(out, Port{Name: name, ContainerPort: port, ServicePort: port, Protocol: "TCP"})
	}
	return out
}

// reservedRuntimeEnv 由镜像或容器运行时提供，写进 Pod 会覆盖镜像默认值：
// 例如 PATH=/opt/venv/bin:${PATH} 里的 ${PATH} 不会被 Kubernetes 展开，容器会找不到 sh。
var reservedRuntimeEnv = map[string]bool{
	"PATH": true, "HOME": true, "HOSTNAME": true, "PWD": true, "SHELL": true, "USER": true, "TMPDIR": true,
}

func deriveEnv(f Facts, ev Evidence) []EnvVar {
	merged := map[string]FieldMeta{}
	values := map[string]string{}
	add := func(key, value, source string, confidence float64, origin string) {
		if key == "" || reservedRuntimeEnv[strings.ToUpper(key)] {
			return
		}
		if _, exists := merged[key]; exists {
			return
		}
		values[key] = value
		merged[key] = FieldMeta{Source: source, Confidence: confidence, Origin: origin}
	}
	for key, value := range f.ManifestEnv {
		add(key, value, firstNonEmpty(f.ManifestEnvSources[key], f.ManifestSource), 1, OriginManifest)
	}
	for key, value := range f.DockerfileEnv {
		add(key, value, firstNonEmpty(f.DockerfileEnvSources[key], f.DockerfilePath), 0.95, OriginDockerfile)
	}
	for key, value := range f.EnvExample {
		add(key, value, f.EnvExampleSources[key], 0.6, OriginEnvExample)
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]EnvVar, 0, len(keys))
	for _, key := range keys {
		value := values[key]
		meta := merged[key]
		if isSensitiveKey(key) || isPlaceholderValue(value) {
			// 敏感值绝不从示例文件回填；留空并要求用户确认。
			out = append(out, EnvVar{Name: key})
			meta.Confidence = 0.3
			meta.Required = true
			meta.Note = "疑似敏感值：请以 secret_ref 引用 Secret，或由用户确认明文"
			meta.Origin = OriginRule
		} else {
			out = append(out, EnvVar{Name: key, Value: value})
		}
		ev.Set(fmt.Sprintf("env[%d].value", len(out)-1), meta)
	}
	return out
}

func isSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, token := range []string{"PASSWORD", "PASSWD", "SECRET", "TOKEN", "API_KEY", "APIKEY", "PRIVATE_KEY", "ACCESS_KEY", "CREDENTIAL"} {
		if strings.Contains(upper, token) {
			return true
		}
	}
	return false
}

func isPlaceholderValue(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	if lower == "" {
		return true
	}
	for _, token := range []string{"changeme", "change-me", "your-", "<", "xxx", "todo", "example", "placeholder"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// sanitizeName 生成合法 DNS label（≤63）。
func sanitizeName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range lower {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "app"
	}
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// FlattenSpec 把 AppSpec 展开成「字段路径 -> 标量字符串」，用于证据与用户改动追踪。
func FlattenSpec(spec AppSpec) map[string]string {
	body, err := json.Marshal(spec)
	if err != nil {
		return map[string]string{}
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return map[string]string{}
	}
	out := map[string]string{}
	flattenValue("", root, out)
	return out
}

func flattenValue(prefix string, value any, out map[string]string) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			flattenValue(path, child, out)
		}
	case []any:
		for i, child := range v {
			flattenValue(fmt.Sprintf("%s[%d]", prefix, i), child, out)
		}
	case nil:
		out[prefix] = ""
	case string:
		out[prefix] = v
	case float64:
		out[prefix] = strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		out[prefix] = strconv.FormatBool(v)
	default:
		out[prefix] = fmt.Sprint(v)
	}
}

func fieldValue(spec AppSpec, path string) (string, bool) {
	v, ok := FlattenSpec(spec)[path]
	return v, ok
}

// MarkUserEdits 把 PATCH 中改动或新增的字段标记为 user/1.0，避免低置信度阻塞确认。
func MarkUserEdits(oldSpec, newSpec AppSpec, ev *Evidence) {
	oldFlat := FlattenSpec(oldSpec)
	newFlat := FlattenSpec(newSpec)
	// 删除已不存在的字段证据（例如清空 env、改用 env_from），避免旧必填项继续参与校验。
	for path := range ev.Fields {
		if _, ok := newFlat[path]; !ok {
			delete(ev.Fields, path)
		}
	}
	for path, newValue := range newFlat {
		oldValue, existed := oldFlat[path]
		if existed && oldValue == newValue {
			continue
		}
		meta, _ := ev.Get(path)
		meta.Source = "user"
		meta.Confidence = 1
		meta.Origin = OriginUser
		meta.Note = ""
		if !meta.Required {
			// 只有既有的必填集合才保持 required，避免用户在数组末尾新增字段造成误判。
			meta.Required = false
		}
		ev.Set(path, meta)
	}
	// 把明文值改成 secretRef 也视为对 env value 的显式确认。
	for i, env := range newSpec.Env {
		if env.SecretRef == nil {
			continue
		}
		path := fmt.Sprintf("env[%d].value", i)
		meta, _ := ev.Get(path)
		meta.Source = "user"
		meta.Confidence = 1
		meta.Origin = OriginUser
		meta.Required = true
		meta.Note = ""
		ev.Set(path, meta)
	}
	ev.FillRate = FillRate(newSpec, *ev)
}

// MergeAIFields 只填充规则未给出可靠值的字段；AI 永远不会覆盖高置信度规则/清单结果。
// 返回被采纳的字段路径，便于控制台灰标。
func MergeAIFields(spec *AppSpec, ev *Evidence, patch AppSpec, provider, model string, confidence float64) []string {
	if confidence <= 0 || confidence > 0.8 {
		confidence = 0.6
	}
	source := "ai:" + provider
	if strings.TrimSpace(model) != "" {
		source += "/" + strings.TrimSpace(model)
	}
	adopted := []string{}
	adoptedSet := map[string]bool{}
	mark := func(path string, required bool, note string) {
		if adoptedSet[path] {
			return
		}
		adoptedSet[path] = true
		adopted = append(adopted, path)
		ev.Set(path, FieldMeta{Source: source, Confidence: confidence, Required: required, Origin: OriginAI, Note: note})
	}
	// 仅当规则没有把握（字段缺失或置信度低于阈值）时才采纳 AI 值。
	if patch.Replicas > 0 && spec.Replicas <= 1 {
		if meta, ok := ev.Get("replicas"); !ok || meta.Confidence < MinConfidence {
			spec.Replicas = patch.Replicas
			mark("replicas", true, "AI 建议值，需人工确认")
		}
	}

	portsMeta, hasPortsMeta := ev.Get("ports[0].container_port")
	if (len(spec.Ports) == 0 || (hasPortsMeta && portsMeta.Confidence < MinConfidence)) && len(patch.Ports) > 0 {
		spec.Ports = patch.Ports
		for i := range spec.Ports {
			mark(fmt.Sprintf("ports[%d].container_port", i), i == 0, "AI 建议端口，需人工确认")
			mark(fmt.Sprintf("ports[%d].service_port", i), i == 0, "")
		}
	}

	if !spec.Ingress.Enabled && patch.Ingress.Enabled {
		spec.Ingress = patch.Ingress
		mark("ingress.enabled", false, "")
		mark("ingress.host", true, "AI 建议 host，需人工确认")
		mark("ingress.path", true, "")
	}

	if spec.Probes.Readiness == nil && patch.Probes.Readiness != nil {
		spec.Probes.Readiness = patch.Probes.Readiness
		mark("probes.readiness.path", true, "AI 建议探针，需人工确认")
		mark("probes.readiness.port", true, "")
	}
	ev.FillRate = FillRate(*spec, *ev)
	return adopted
}
