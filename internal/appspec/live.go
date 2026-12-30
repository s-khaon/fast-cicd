// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"fmt"
	"time"
)

// LiveState 是目标集群里当前已部署资源的只读快照。
// 重新部署时以它为最高优先级证据继承线上配置（访问地址、副本、端口、环境变量、探针等），
// 避免用户重复填写已经在线生效的内容。
type LiveState struct {
	Found           bool
	Namespace       string
	AppName         string
	ResourceKinds   []string
	Image           string
	ImageRepository string
	ImageDigest     string
	ImagePullPolicy string
	Replicas        int
	Ports           []Port
	Env             []EnvVar
	EnvFrom         []EnvFromSource
	Resources       *Resources
	Probes          *Probes
	Ingress         *Ingress
	Strategy        *Strategy
	Volumes         []Volume
	VolumeMounts    []VolumeMount
	ConfigMaps      []ConfigMap
	Secrets         []ManagedSecret
	Warnings        []string
	FetchedAt       time.Time
}

// BuildBaselineWithLive 在规则基线之上叠加集群当前部署。
// 优先级：集群线上配置 > 仓库清单 > Dockerfile > 默认值；镜像 digest 仍以本次构建产物为准。
func BuildBaselineWithLive(f Facts, live *LiveState) Baseline {
	base := BuildBaseline(f)
	if live == nil {
		return base
	}
	ev := &base.Evidence
	syncInfo := &ClusterSync{
		Found:     live.Found,
		Namespace: live.Namespace,
		AppName:   live.AppName,
		Resources: append([]string{}, live.ResourceKinds...),
		Warnings:  append([]string{}, live.Warnings...),
	}
	if !live.FetchedAt.IsZero() {
		syncInfo.FetchedAt = live.FetchedAt.UTC().Format(time.RFC3339)
	}
	ev.ClusterSync = syncInfo
	if !live.Found {
		return base
	}

	spec := &base.Spec
	source := "cluster:" + live.Namespace + "/" + live.AppName + "/deployment"
	synced := 0
	mark := func(path string, required bool, note string) {
		ev.Set(path, FieldMeta{Source: source, Confidence: 1, Required: required, Origin: OriginCluster, Note: note})
		synced++
	}

	if live.ImagePullPolicy != "" {
		spec.Image.ImagePullPolicy = live.ImagePullPolicy
		mark("image.image_pull_policy", false, "来自集群当前 Deployment")
	}
	if live.ImageDigest != "" && f.ImageDigest != "" && !equalFold(live.ImageDigest, f.ImageDigest) {
		syncInfo.Warnings = append(syncInfo.Warnings, "线上当前镜像 digest 与本次构建不同，部署将使用本次构建产物 digest")
	}
	if live.Replicas > 0 {
		spec.Replicas = live.Replicas
		mark("replicas", true, "来自集群当前 Deployment")
	}

	if len(live.Ports) > 0 {
		spec.Ports = clonePorts(live.Ports)
		clearEvidencePrefix(ev, "ports[")
		for i, port := range spec.Ports {
			note := "来自集群当前 Deployment/Service"
			mark(fmt.Sprintf("ports[%d].container_port", i), i == 0, note)
			mark(fmt.Sprintf("ports[%d].service_port", i), i == 0, note)
			mark(fmt.Sprintf("ports[%d].name", i), false, note)
			if port.Protocol != "" {
				mark(fmt.Sprintf("ports[%d].protocol", i), false, note)
			}
		}
	}

	// env：以线上 Deployment 为准，同时保留仓库新增、线上尚未配置的变量名（按规则证据）。
	oldEnv := spec.Env
	oldEnvMeta := map[string]FieldMeta{}
	for i := range oldEnv {
		if meta, ok := ev.Get(fmt.Sprintf("env[%d].value", i)); ok {
			oldEnvMeta[oldEnv[i].Name] = meta
		}
	}
	if len(live.Env) > 0 || len(oldEnv) > 0 {
		clearEvidencePrefix(ev, "env[")
		merged := make([]EnvVar, 0, len(live.Env)+len(oldEnv))
		seen := map[string]bool{}
		liveNames := map[string]bool{}
		for _, env := range live.Env {
			if env.Name == "" || seen[env.Name] {
				continue
			}
			merged = append(merged, cloneEnvVar(env))
			seen[env.Name] = true
			liveNames[env.Name] = true
		}
		// 线上使用 envFrom 整组注入时，不再把仓库 .env.example 的键写成显式 env：
		// 显式 env（即使是空值）会覆盖 envFrom 注入结果，导致线上配置失效。
		skipped := []string{}
		if len(live.EnvFrom) > 0 {
			for _, env := range oldEnv {
				if env.Name != "" && !seen[env.Name] {
					skipped = append(skipped, env.Name)
				}
			}
			if len(skipped) > 0 {
				syncInfo.Warnings = append(syncInfo.Warnings, "线上使用 envFrom 整组注入，仓库 .env.example 中的变量未写入显式 env（请在 ConfigMap/Secret 中维护）："+joinNames(skipped))
			}
		} else {
			for _, env := range oldEnv {
				if env.Name == "" || seen[env.Name] {
					continue
				}
				merged = append(merged, cloneEnvVar(env))
				seen[env.Name] = true
			}
		}
		spec.Env = merged
		for i, env := range spec.Env {
			path := fmt.Sprintf("env[%d].value", i)
			if liveNames[env.Name] {
				required := isSensitiveKey(env.Name)
				note := "来自集群当前 Deployment"
				if env.SecretRef != nil {
					required = true
					note = "来自集群当前 Deployment（Secret 引用）"
				}
				mark(path, required, note)
			} else if meta, ok := oldEnvMeta[env.Name]; ok {
				ev.Set(path, meta)
			}
		}
	}
	if len(live.EnvFrom) > 0 {
		spec.EnvFrom = cloneEnvFrom(live.EnvFrom)
	}
	if len(live.ConfigMaps) > 0 {
		spec.ConfigMaps = cloneConfigMaps(live.ConfigMaps)
	}
	if len(live.Secrets) > 0 {
		spec.Secrets = cloneSecrets(live.Secrets)
	}

	if live.Resources != nil && hasAnyResource(*live.Resources) {
		spec.Resources = *live.Resources
		clearEvidencePrefix(ev, "resources.")
		mark("resources.requests.cpu", true, "来自集群当前 Deployment")
		mark("resources.requests.memory", true, "来自集群当前 Deployment")
		mark("resources.limits.cpu", false, "来自集群当前 Deployment")
		mark("resources.limits.memory", false, "来自集群当前 Deployment")
	}

	if live.Probes != nil && (live.Probes.Readiness != nil || live.Probes.Liveness != nil) {
		oldProbes := spec.Probes
		oldReadinessPath, _ := ev.Get("probes.readiness.path")
		oldReadinessPort, _ := ev.Get("probes.readiness.port")
		next := Probes{}
		if live.Probes.Readiness != nil {
			p := *live.Probes.Readiness
			next.Readiness = &p
		} else if oldProbes.Readiness != nil {
			p := *oldProbes.Readiness
			next.Readiness = &p
		}
		if live.Probes.Liveness != nil {
			p := *live.Probes.Liveness
			next.Liveness = &p
		}
		spec.Probes = next
		clearEvidencePrefix(ev, "probes.")
		if next.Readiness != nil {
			if live.Probes.Readiness != nil {
				mark("probes.readiness.path", true, "来自集群当前 Deployment")
				mark("probes.readiness.port", true, "来自集群当前 Deployment")
			} else {
				if oldReadinessPath.Source != "" {
					ev.Set("probes.readiness.path", oldReadinessPath)
				}
				if oldReadinessPort.Source != "" {
					ev.Set("probes.readiness.port", oldReadinessPort)
				}
			}
		}
		if next.Liveness != nil && live.Probes.Liveness != nil {
			mark("probes.liveness.path", false, "来自集群当前 Deployment")
			mark("probes.liveness.port", false, "来自集群当前 Deployment")
		}
	}

	if live.Ingress != nil {
		spec.Ingress = *live.Ingress
		clearEvidencePrefix(ev, "ingress.")
		mark("ingress.enabled", false, "来自集群当前 Ingress")
		if spec.Ingress.Enabled {
			mark("ingress.host", true, "来自集群当前 Ingress")
			mark("ingress.path", true, "来自集群当前 Ingress")
			mark("ingress.tls", false, "来自集群当前 Ingress")
			if spec.Ingress.PathType != "" {
				mark("ingress.path_type", false, "来自集群当前 Ingress")
			}
		}
	}

	if live.Strategy != nil && live.Strategy.Type != "" {
		spec.Strategy = *live.Strategy
		mark("strategy.type", false, "来自集群当前 Deployment")
	}

	if len(live.Volumes) > 0 || len(live.VolumeMounts) > 0 {
		spec.Volumes = cloneVolumes(live.Volumes)
		spec.VolumeMounts = cloneMounts(live.VolumeMounts)
	}

	syncInfo.SyncedFields = synced
	ev.FillRate = FillRate(*spec, *ev)
	return base
}

func joinNames(names []string) string {
	out := ""
	for i, name := range names {
		if i > 0 {
			out += "、"
		}
		out += name
		if i >= 9 && len(names) > 10 {
			out += " 等 " + fmt.Sprintf("%d", len(names)) + " 个"
			break
		}
	}
	return out
}

func clearEvidencePrefix(ev *Evidence, prefix string) {
	for key := range ev.Fields {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			delete(ev.Fields, key)
		}
	}
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func hasAnyResource(res Resources) bool {
	return res.Requests.CPU != "" || res.Requests.Memory != "" ||
		res.Limits.CPU != "" || res.Limits.Memory != ""
}

func clonePorts(in []Port) []Port {
	out := make([]Port, len(in))
	copy(out, in)
	return out
}

func cloneEnvVar(in EnvVar) EnvVar {
	out := in
	if in.SecretRef != nil {
		ref := *in.SecretRef
		out.SecretRef = &ref
	}
	if in.ConfigMapRef != nil {
		ref := *in.ConfigMapRef
		out.ConfigMapRef = &ref
	}
	return out
}

func cloneEnvFrom(in []EnvFromSource) []EnvFromSource {
	out := make([]EnvFromSource, len(in))
	copy(out, in)
	return out
}

func cloneConfigMaps(in []ConfigMap) []ConfigMap {
	out := make([]ConfigMap, len(in))
	for i, item := range in {
		out[i] = item
		if len(item.Data) > 0 {
			data := make(map[string]string, len(item.Data))
			for key, value := range item.Data {
				data[key] = value
			}
			out[i].Data = data
		}
	}
	return out
}

func cloneSecrets(in []ManagedSecret) []ManagedSecret {
	out := make([]ManagedSecret, len(in))
	for i, item := range in {
		out[i] = item
		if len(item.StringData) > 0 {
			data := make(map[string]string, len(item.StringData))
			for key, value := range item.StringData {
				data[key] = value
			}
			out[i].StringData = data
		}
	}
	return out
}

func cloneVolumes(in []Volume) []Volume {
	out := make([]Volume, len(in))
	for i, item := range in {
		out[i] = item
		if item.PersistentVolumeClaim != nil {
			pvc := *item.PersistentVolumeClaim
			out[i].PersistentVolumeClaim = &pvc
		}
		if item.HostPath != nil {
			hp := *item.HostPath
			out[i].HostPath = &hp
		}
	}
	return out
}

func cloneMounts(in []VolumeMount) []VolumeMount {
	out := make([]VolumeMount, len(in))
	copy(out, in)
	return out
}
