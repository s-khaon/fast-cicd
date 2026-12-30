// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"fmt"
	"regexp"
	"strings"
)

// SchemaProblem 是结构校验问题。
type SchemaProblem struct {
	Field   string
	Code    string
	Message string
}

// SchemaJSON 是随平台发布的 AppSpec JSON Schema（draft-07），
// 前端与外部集成方可用它做同构校验。任何时刻都必须与 AppSpec 结构一致。
const SchemaJSON = `{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "$id": "https://fast-cicd.dev/schema/appspec-v1.json",
  "title": "fast-cicd AppSpec",
  "type": "object",
  "additionalProperties": false,
  "required": ["schema_version", "app", "image", "replicas", "ports", "resources", "probes", "ingress", "strategy"],
  "properties": {
    "schema_version": {"type": "string", "enum": ["v1"]},
    "app": {
      "type": "object",
      "additionalProperties": false,
      "required": ["name"],
      "properties": {"name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"}}
    },
    "image": {
      "type": "object",
      "additionalProperties": false,
      "required": ["repository", "digest"],
      "properties": {
        "repository": {"type": "string", "pattern": "^[a-z0-9][a-z0-9._/-]{1,180}$"},
        "digest": {"type": "string", "pattern": "^sha256:[a-f0-9]{64}$"},
        "image_pull_policy": {"type": "string", "enum": ["IfNotPresent", "Always", "Never"]}
      }
    },
    "replicas": {"type": "integer", "minimum": 1, "maximum": 50},
    "ports": {
      "type": "array", "minItems": 1, "maxItems": 10,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name", "container_port", "service_port"],
        "properties": {
          "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "container_port": {"type": "integer", "minimum": 1, "maximum": 65535},
          "service_port": {"type": "integer", "minimum": 1, "maximum": 65535},
          "protocol": {"type": "string", "enum": ["TCP", "UDP"]}
        }
      }
    },
    "env": {
      "type": "array", "maxItems": 100,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "pattern": "^[A-Za-z_][A-Za-z0-9_]{0,127}$"},
          "value": {"type": "string"},
          "secret_ref": {
            "type": "object",
            "additionalProperties": false,
            "required": ["name", "key"],
            "properties": {
              "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
              "key": {"type": "string", "minLength": 1, "maxLength": 253}
            }
          }
        }
      }
    },
    "volumes": {
      "type": "array", "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name"],
        "oneOf": [
          {"required": ["persistent_volume_claim"]},
          {"required": ["host_path"]}
        ],
        "properties": {
          "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "persistent_volume_claim": {
            "type": "object",
            "additionalProperties": false,
            "required": ["claim_name"],
            "properties": {
              "claim_name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
              "read_only": {"type": "boolean"}
            }
          },
          "host_path": {
            "type": "object",
            "additionalProperties": false,
            "required": ["path"],
            "properties": {
              "path": {"type": "string", "pattern": "^/"},
              "type": {"type": "string", "enum": ["", "DirectoryOrCreate", "Directory", "FileOrCreate", "File"]}
            }
          }
        }
      }
    },
    "volume_mounts": {
      "type": "array", "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name", "mount_path"],
        "properties": {
          "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "mount_path": {"type": "string", "pattern": "^/"},
          "sub_path": {"type": "string"},
          "read_only": {"type": "boolean"}
        }
      }
    },
    "resources": {
      "type": "object",
      "additionalProperties": false,
      "required": ["requests", "limits"],
      "properties": {
        "requests": {"$ref": "#/definitions/resourceList"},
        "limits": {"$ref": "#/definitions/resourceList"}
      }
    },
    "probes": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "readiness": {"$ref": "#/definitions/probe"},
        "liveness": {"$ref": "#/definitions/probe"}
      }
    },
    "ingress": {
      "type": "object",
      "additionalProperties": false,
      "required": ["enabled", "tls"],
      "properties": {
        "enabled": {"type": "boolean"},
        "host": {"type": "string", "maxLength": 253},
        "path": {"type": "string", "pattern": "^/"},
        "path_type": {"type": "string", "enum": ["Prefix", "Exact", "ImplementationSpecific"]},
        "tls": {"type": "boolean"},
        "tls_secret": {"type": "string"}
      }
    },
    "strategy": {
      "type": "object",
      "additionalProperties": false,
      "required": ["type"],
      "properties": {
        "type": {"type": "string", "enum": ["RollingUpdate", "Recreate"]},
        "max_surge": {"type": "string"},
        "max_unavailable": {"type": "string"}
      }
    },
    "config_maps": {
      "type": "array", "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "data": {"type": "object", "additionalProperties": {"type": "string"}},
          "mount_path": {"type": "string", "pattern": "^/"}
        }
      }
    },
    "secrets": {
      "type": "array", "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["name"],
        "properties": {
          "name": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "string_data": {"type": "object", "additionalProperties": {"type": "string"}},
          "mount_path": {"type": "string", "pattern": "^/"}
        }
      }
    },
    "env_from": {
      "type": "array", "maxItems": 20,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "config_map_ref": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "secret_ref": {"type": "string", "pattern": "^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"},
          "prefix": {"type": "string", "pattern": "^[A-Za-z_][A-Za-z0-9_]{0,127}$"}
        }
      }
    }
  },
  "definitions": {
    "resourceList": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "cpu": {"type": "string", "pattern": "^[0-9]+(\\.[0-9]+)?(m)?$"},
        "memory": {"type": "string", "pattern": "^[0-9]+(\\.[0-9]+)?(Ki|Mi|Gi|Ti|k|M|G|T)?$"}
      }
    },
    "probe": {
      "type": "object",
      "additionalProperties": false,
      "required": ["path", "port"],
      "properties": {
        "path": {"type": "string", "pattern": "^/"},
        "port": {"type": "integer", "minimum": 1, "maximum": 65535},
        "initial_delay_seconds": {"type": "integer", "minimum": 0, "maximum": 600},
        "period_seconds": {"type": "integer", "minimum": 1, "maximum": 300},
        "timeout_seconds": {"type": "integer", "minimum": 1, "maximum": 60},
        "failure_threshold": {"type": "integer", "minimum": 1, "maximum": 20}
      }
    }
  }
}`

var (
	repoPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{1,180}$`)
	labelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	cpuPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(m)?$`)
	memPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(Ki|Mi|Gi|Ti|k|M|G|T)?$`)
)

// SchemaIssues 做与 SchemaJSON 等价的结构校验（手写实现，避免额外依赖）。
func SchemaIssues(spec AppSpec) []SchemaProblem {
	problems := []SchemaProblem{}
	add := func(field, code, message string) {
		problems = append(problems, SchemaProblem{Field: field, Code: code, Message: message})
	}
	if spec.SchemaVersion != SchemaVersion {
		add("schema_version", "SCHEMA_VERSION", "schema_version 必须为 v1")
	}
	if !labelPattern.MatchString(spec.App.Name) {
		add("app.name", "APP_NAME_INVALID", "应用名必须是合法 DNS label")
	}
	if !repoPattern.MatchString(spec.Image.Repository) || strings.Contains(spec.Image.Repository, "..") {
		add("image.repository", "IMAGE_REPOSITORY_INVALID", "镜像仓库地址非法")
	}
	switch spec.Image.ImagePullPolicy {
	case "", "IfNotPresent", "Always", "Never":
	default:
		add("image.image_pull_policy", "IMAGE_PULL_POLICY_INVALID", "image_pull_policy 取值非法")
	}
	if spec.Replicas < 1 || spec.Replicas > 50 {
		add("replicas", "REPLICAS_RANGE", "replicas 必须在 1 到 50 之间")
	}
	if len(spec.Ports) == 0 {
		add("ports", "PORTS_REQUIRED", "至少需要一个容器端口")
	}
	if len(spec.Ports) > 10 {
		add("ports", "PORTS_LIMIT", "端口数量不能超过 10")
	}
	seenPortName := map[string]bool{}
	for i, p := range spec.Ports {
		field := fmt.Sprintf("ports[%d]", i)
		if !labelPattern.MatchString(p.Name) {
			add(field+".name", "PORT_NAME_INVALID", "端口名必须是合法 DNS label")
		}
		if seenPortName[p.Name] {
			add(field+".name", "PORT_NAME_DUPLICATE", "端口名重复")
		}
		seenPortName[p.Name] = true
		if p.ContainerPort < 1 || p.ContainerPort > 65535 {
			add(field+".container_port", "CONTAINER_PORT_RANGE", "container_port 必须在 1 到 65535 之间")
		}
		if p.ServicePort < 1 || p.ServicePort > 65535 {
			add(field+".service_port", "SERVICE_PORT_RANGE", "service_port 必须在 1 到 65535 之间")
		}
		switch p.Protocol {
		case "", "TCP", "UDP":
		default:
			add(field+".protocol", "PROTOCOL_INVALID", "protocol 只能是 TCP 或 UDP")
		}
	}
	if len(spec.Env) > 100 {
		add("env", "ENV_LIMIT", "环境变量数量不能超过 100")
	}
	for i, env := range spec.Env {
		if !envNamePattern.MatchString(env.Name) {
			add(fmt.Sprintf("env[%d].name", i), "ENV_NAME_INVALID", "环境变量名非法")
		}
	}
	if len(spec.EnvFrom) > 20 {
		add("env_from", "ENV_FROM_LIMIT", "env_from 数量不能超过 20")
	}
	for i, item := range spec.EnvFrom {
		field := fmt.Sprintf("env_from[%d]", i)
		refs := 0
		if item.ConfigMapRef != "" {
			refs++
			if !labelPattern.MatchString(item.ConfigMapRef) {
				add(field+".config_map_ref", "ENV_FROM_NAME_INVALID", "config_map_ref 必须是合法 DNS label")
			}
		}
		if item.SecretRef != "" {
			refs++
			if !labelPattern.MatchString(item.SecretRef) {
				add(field+".secret_ref", "ENV_FROM_NAME_INVALID", "secret_ref 必须是合法 DNS label")
			}
		}
		if refs != 1 {
			add(field, "ENV_FROM_REF_INVALID", "config_map_ref 与 secret_ref 必须二选一")
		}
		if item.Prefix != "" && !envNamePattern.MatchString(item.Prefix) {
			add(field+".prefix", "ENV_FROM_PREFIX_INVALID", "prefix 必须以字母或下划线开头，且只包含字母、数字、下划线")
		}
	}
	for _, problem := range volumeSchemaIssues(spec) {
		add(problem.Field, problem.Code, problem.Message)
	}
	if spec.Resources.Requests.CPU != "" && !cpuPattern.MatchString(spec.Resources.Requests.CPU) {
		add("resources.requests.cpu", "QUANTITY_INVALID", "CPU 请求格式非法")
	}
	if spec.Resources.Requests.Memory != "" && !memPattern.MatchString(spec.Resources.Requests.Memory) {
		add("resources.requests.memory", "QUANTITY_INVALID", "内存请求格式非法")
	}
	if spec.Resources.Limits.CPU != "" && !cpuPattern.MatchString(spec.Resources.Limits.CPU) {
		add("resources.limits.cpu", "QUANTITY_INVALID", "CPU 上限格式非法")
	}
	if spec.Resources.Limits.Memory != "" && !memPattern.MatchString(spec.Resources.Limits.Memory) {
		add("resources.limits.memory", "QUANTITY_INVALID", "内存上限格式非法")
	}
	checkProbe := func(field string, probe *Probe) {
		if probe == nil {
			return
		}
		if !strings.HasPrefix(probe.Path, "/") {
			add(field+".path", "PROBE_PATH_INVALID", "探针路径必须以 / 开头")
		}
		if probe.Port < 1 || probe.Port > 65535 {
			add(field+".port", "PROBE_PORT_RANGE", "探针端口必须在 1 到 65535 之间")
		}
	}
	checkProbe("probes.readiness", spec.Probes.Readiness)
	checkProbe("probes.liveness", spec.Probes.Liveness)
	if spec.Ingress.Enabled {
		if strings.TrimSpace(spec.Ingress.Path) == "" {
			add("ingress.path", "INGRESS_PATH_REQUIRED", "启用 Ingress 时 path 不能为空")
		}
		switch spec.Ingress.PathType {
		case "", "Prefix", "Exact", "ImplementationSpecific":
		default:
			add("ingress.path_type", "INGRESS_PATH_TYPE_INVALID", "path_type 取值非法")
		}
	}
	switch spec.Strategy.Type {
	case "", "RollingUpdate", "Recreate":
	default:
		add("strategy.type", "STRATEGY_INVALID", "strategy.type 只能是 RollingUpdate 或 Recreate")
	}
	for _, problem := range managedObjectIssues(spec) {
		add(problem.Field, problem.Code, problem.Message)
	}
	return problems
}

// 错误码：平台管理的 ConfigMap / Secret 分别使用 CONFIGMAP_INVALID / SECRET_INVALID。
const (
	CodeConfigMapInvalid = "CONFIGMAP_INVALID"
	CodeSecretInvalid    = "SECRET_INVALID"
)

// 平台管理的配置对象限额：单对象键数、单对象总量与总键数。
const (
	maxManagedObjectEntries = 50
	maxManagedObjectBytes   = 900 << 10
	maxManagedObjectKeys    = 512
)

var configKeyPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$`)

// managedObjectIssues 校验 config_maps / secrets：命名归属、键名、体积与挂载路径安全。
// 名称必须以「应用名-」开头或等于应用名，保证同 namespace 内不会覆盖他人对象。
func managedObjectIssues(spec AppSpec) []SchemaProblem {
	problems := []SchemaProblem{}
	add := func(field, code, message string) {
		problems = append(problems, SchemaProblem{Field: field, Code: code, Message: message})
	}
	if len(spec.ConfigMaps) > 20 {
		add("config_maps", CodeConfigMapInvalid, "ConfigMap 数量不能超过 20")
	}
	if len(spec.Secrets) > 20 {
		add("secrets", CodeSecretInvalid, "Secret 数量不能超过 20")
	}
	appName := spec.App.Name
	mountPaths := map[string]bool{}
	for _, mount := range spec.VolumeMounts {
		mountPaths[mount.MountPath] = true
	}
	totalKeys := 0
	checkName := func(field, name, code string) {
		switch {
		case !labelPattern.MatchString(name):
			add(field+".name", code, "名称必须是合法 DNS label（小写字母、数字与 -，≤63）")
		case appName != "" && name != appName && !strings.HasPrefix(name, appName+"-"):
			add(field+".name", code, "名称必须等于应用名或以「"+appName+"-」开头，避免与同 namespace 其他应用冲突")
		}
	}
	checkEntry := func(field, key string, code string) {
		if !configKeyPattern.MatchString(key) {
			add(field, code, "键名必须由字母、数字、点、下划线或 - 组成，且以字母或数字开头结尾")
		}
	}
	checkMount := func(field, path, code string) {
		switch {
		case !strings.HasPrefix(path, "/"):
			add(field+".mount_path", code, "mount_path 必须是绝对路径")
		case forbiddenMountPath(path):
			add(field+".mount_path", code, "禁止挂载到 "+path)
		case containsDotDot(path):
			add(field+".mount_path", code, "mount_path 不得包含 ..")
		case mountPaths[path]:
			add(field+".mount_path", code, "mount_path 与已有挂载重复")
		default:
			mountPaths[path] = true
		}
	}

	seen := map[string]bool{}
	for i, cm := range spec.ConfigMaps {
		field := fmt.Sprintf("config_maps[%d]", i)
		checkName(field, cm.Name, CodeConfigMapInvalid)
		if seen[cm.Name] {
			add(field+".name", CodeConfigMapInvalid, "ConfigMap 名称重复")
		}
		seen[cm.Name] = true
		if len(cm.Data) > maxManagedObjectEntries {
			add(field+".data", CodeConfigMapInvalid, "单个 ConfigMap 的键不能超过 50 个")
		}
		totalKeys += len(cm.Data)
		size := 0
		for key, value := range cm.Data {
			checkEntry(field+".data."+key, key, CodeConfigMapInvalid)
			size += len(key) + len(value)
		}
		if size > maxManagedObjectBytes {
			add(field+".data", CodeConfigMapInvalid, "单个 ConfigMap 内容超过 900KiB")
		}
		if cm.MountPath != "" {
			checkMount(field, cm.MountPath, CodeConfigMapInvalid)
		}
	}

	seenSecret := map[string]bool{}
	for i, secret := range spec.Secrets {
		field := fmt.Sprintf("secrets[%d]", i)
		checkName(field, secret.Name, CodeSecretInvalid)
		if seenSecret[secret.Name] {
			add(field+".name", CodeSecretInvalid, "Secret 名称重复")
		}
		seenSecret[secret.Name] = true
		if len(secret.StringData) > maxManagedObjectEntries {
			add(field+".string_data", CodeSecretInvalid, "单个 Secret 的键不能超过 50 个")
		}
		totalKeys += len(secret.StringData)
		size := 0
		for key, value := range secret.StringData {
			checkEntry(field+".string_data."+key, key, CodeSecretInvalid)
			size += len(key) + len(value)
		}
		if size > maxManagedObjectBytes {
			add(field+".string_data", CodeSecretInvalid, "单个 Secret 内容超过 900KiB")
		}
		if secret.MountPath != "" {
			checkMount(field, secret.MountPath, CodeSecretInvalid)
		}
	}
	if totalKeys > maxManagedObjectKeys {
		add("config_maps", CodeConfigMapInvalid, "ConfigMap 与 Secret 的键总数不能超过 512")
	}
	return problems
}

// 错误码：存储卷与挂载分别使用 VOLUME_INVALID / VOLUME_MOUNT_INVALID。
const (
	CodeVolumeInvalid      = "VOLUME_INVALID"
	CodeVolumeMountInvalid = "VOLUME_MOUNT_INVALID"
)

// volumeSchemaIssues 校验 volumes / volume_mounts：命名、唯一性、引用关系与路径安全。
func volumeSchemaIssues(spec AppSpec) []SchemaProblem {
	problems := []SchemaProblem{}
	add := func(field, code, message string) {
		problems = append(problems, SchemaProblem{Field: field, Code: code, Message: message})
	}
	if len(spec.Volumes) > 20 {
		add("volumes", CodeVolumeInvalid, "存储卷数量不能超过 20")
	}
	if len(spec.VolumeMounts) > 20 {
		add("volume_mounts", CodeVolumeMountInvalid, "挂载数量不能超过 20")
	}
	names := map[string]bool{}
	for i, volume := range spec.Volumes {
		field := fmt.Sprintf("volumes[%d]", i)
		if !labelPattern.MatchString(volume.Name) {
			add(field+".name", CodeVolumeInvalid, "存储卷名必须是合法 DNS label")
		}
		if names[volume.Name] {
			add(field+".name", CodeVolumeInvalid, "存储卷名重复")
		}
		names[volume.Name] = true
		if (volume.PersistentVolumeClaim == nil) == (volume.HostPath == nil) {
			add(field, CodeVolumeInvalid, "存储卷必须在 persistent_volume_claim 与 host_path 中二选一")
		}
		if volume.PersistentVolumeClaim != nil && !labelPattern.MatchString(volume.PersistentVolumeClaim.ClaimName) {
			add(field+".persistent_volume_claim.claim_name", CodeVolumeInvalid, "claimName 必须是合法 DNS label")
		}
		if volume.HostPath != nil {
			if !ValidHostPath(volume.HostPath.Path) {
				add(field+".host_path.path", CodeVolumeInvalid, "hostPath 必须是安全的绝对路径（禁止 /、/etc、/proc、/sys、/dev、/var/run 等系统路径与 ..）")
			}
			if !SupportedHostPathType(volume.HostPath.Type) {
				add(field+".host_path.type", CodeVolumeInvalid, "hostPath type 仅支持 DirectoryOrCreate、Directory、FileOrCreate、File")
			}
		}
	}
	paths := map[string]bool{}
	mountNames := map[string]bool{}
	for i, mount := range spec.VolumeMounts {
		field := fmt.Sprintf("volume_mounts[%d]", i)
		switch {
		case !labelPattern.MatchString(mount.Name):
			add(field+".name", CodeVolumeMountInvalid, "挂载名必须是合法 DNS label")
		case !names[mount.Name]:
			add(field+".name", CodeVolumeMountInvalid, "挂载必须引用本 AppSpec 已定义的存储卷 "+mount.Name)
		}
		if mountNames[mount.Name] {
			add(field+".name", CodeVolumeMountInvalid, "同一存储卷只能挂载一次")
		}
		mountNames[mount.Name] = true
		if !strings.HasPrefix(mount.MountPath, "/") {
			add(field+".mount_path", CodeVolumeMountInvalid, "mountPath 必须是绝对路径")
		} else if forbiddenMountPath(mount.MountPath) {
			add(field+".mount_path", CodeVolumeMountInvalid, "禁止挂载到 "+mount.MountPath)
		} else if containsDotDot(mount.MountPath) {
			add(field+".mount_path", CodeVolumeMountInvalid, "mountPath 不得包含 ..")
		}
		if paths[mount.MountPath] {
			add(field+".mount_path", CodeVolumeMountInvalid, "mountPath 重复")
		}
		paths[mount.MountPath] = true
		if mount.SubPath != "" {
			if strings.HasPrefix(mount.SubPath, "/") {
				add(field+".sub_path", CodeVolumeMountInvalid, "subPath 不能是绝对路径")
			} else if containsDotDot(mount.SubPath) {
				add(field+".sub_path", CodeVolumeMountInvalid, "subPath 不得包含 ..")
			}
		}
	}
	return problems
}

// SupportedHostPathType 仅允许目录/普通文件类 hostPath，拒绝 Socket/CharDevice/BlockDevice。
func SupportedHostPathType(t string) bool {
	switch t {
	case "", "DirectoryOrCreate", "Directory", "FileOrCreate", "File":
		return true
	}
	return false
}

// ValidHostPath 校验宿主机路径为绝对路径且不落入系统敏感目录。
func ValidHostPath(path string) bool {
	if !strings.HasPrefix(path, "/") || containsDotDot(path) {
		return false
	}
	cleaned := strings.TrimSuffix(path, "/")
	if cleaned == "" {
		return false
	}
	for _, blocked := range []string{
		"/boot", "/dev", "/etc", "/proc", "/root", "/run", "/sys",
		"/var/run", "/var/lib/kubelet", "/var/lib/rancher", "/var/lib/docker", "/var/lib/containerd",
	} {
		if cleaned == blocked || strings.HasPrefix(cleaned, blocked+"/") {
			return false
		}
	}
	return true
}

// forbiddenMountPath 禁止挂载到根与系统目录，避免覆盖容器运行所需路径。
func forbiddenMountPath(path string) bool {
	cleaned := strings.TrimSuffix(path, "/")
	if cleaned == "" {
		return true
	}
	for _, blocked := range []string{"/proc", "/sys", "/dev"} {
		if cleaned == blocked || strings.HasPrefix(cleaned, blocked+"/") {
			return true
		}
	}
	return false
}

func containsDotDot(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}
