// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// SnapshotLimits 限制从源码快照中读取的证据体积，防止大仓库拖垮控制面。
type SnapshotLimits struct {
	MaxBytes     int64
	MaxFiles     int
	MaxFileBytes int64
}

// DefaultSnapshotLimits 是安全默认值：只读证据文件，单文件 1MiB、总量 8MiB。
func DefaultSnapshotLimits() SnapshotLimits {
	return SnapshotLimits{MaxBytes: 8 << 20, MaxFiles: 4000, MaxFileBytes: 1 << 20}
}

// Facts 是规则抽取阶段得到的结构化证据，不包含 AI 推断。
type Facts struct {
	DetectedType         string            `json:"detected_type"`
	DetectedTypeSource   string            `json:"detected_type_source"`
	DockerfilePath       string            `json:"dockerfile_path"`
	ExposedPorts         []int             `json:"exposed_ports,omitempty"`
	ExposedPortSources   map[string]string `json:"exposed_port_sources,omitempty"`
	DockerfileEnv        map[string]string `json:"dockerfile_env,omitempty"`
	DockerfileEnvSources map[string]string `json:"dockerfile_env_sources,omitempty"`
	EnvExample           map[string]string `json:"env_example,omitempty"`
	EnvExampleSources    map[string]string `json:"env_example_sources,omitempty"`
	ManifestFiles        []string          `json:"manifest_files,omitempty"`
	ManifestSource       string            `json:"manifest_source,omitempty"`
	ManifestImage        string            `json:"manifest_image,omitempty"`
	ManifestReplicas     int               `json:"manifest_replicas,omitempty"`
	ManifestPorts        []int             `json:"manifest_ports,omitempty"`
	ManifestPortSources  map[string]string `json:"manifest_port_sources,omitempty"`
	ManifestEnv          map[string]string `json:"manifest_env,omitempty"`
	ManifestEnvSources   map[string]string `json:"manifest_env_sources,omitempty"`
	ManifestResources    *Resources        `json:"manifest_resources,omitempty"`
	ManifestResourcesSrc string            `json:"manifest_resources_source,omitempty"`
	ManifestProbes       *Probes           `json:"manifest_probes,omitempty"`
	ManifestProbesSrc    string            `json:"manifest_probes_source,omitempty"`
	ManifestIngress      *Ingress          `json:"manifest_ingress,omitempty"`
	ManifestIngressSrc   string            `json:"manifest_ingress_source,omitempty"`
	ManifestStrategy     *Strategy         `json:"manifest_strategy,omitempty"`
	ManifestStrategySrc  string            `json:"manifest_strategy_source,omitempty"`
	ReadmePath           string            `json:"readme_path,omitempty"`
	HealthPath           string            `json:"health_path,omitempty"`
	HealthPathSource     string            `json:"health_path_source,omitempty"`
	BaseDomain           string            `json:"base_domain,omitempty"`
	TargetNamespace      string            `json:"target_namespace,omitempty"`
	Quota                map[string]string `json:"quota,omitempty"`
	ImageRepository      string            `json:"image_repository,omitempty"`
	ImageDigest          string            `json:"image_digest,omitempty"`
	ImageArtifactID      string            `json:"image_artifact_id,omitempty"`
	AppName              string            `json:"app_name,omitempty"`
	Warnings             []string          `json:"warnings,omitempty"`
	FilesInspected       int               `json:"files_inspected"`
}

// Options 是证据抽取的运行上下文（来自项目、target 与构建产物）。
type Options struct {
	DockerfilePath  string
	AppName         string
	BaseDomain      string
	TargetNamespace string
	Quota           map[string]string
	ImageRepository string
	ImageDigest     string
	ImageArtifactID string
}

// ExtractFacts 从文件集合中抽取证据。纯函数、无网络、无随机。
func ExtractFacts(files map[string][]byte, opts Options) Facts {
	f := Facts{
		ExposedPortSources:   map[string]string{},
		DockerfileEnv:        map[string]string{},
		DockerfileEnvSources: map[string]string{},
		EnvExample:           map[string]string{},
		EnvExampleSources:    map[string]string{},
		ManifestPortSources:  map[string]string{},
		ManifestEnv:          map[string]string{},
		ManifestEnvSources:   map[string]string{},
		BaseDomain:           strings.TrimSpace(opts.BaseDomain),
		TargetNamespace:      strings.TrimSpace(opts.TargetNamespace),
		Quota:                opts.Quota,
		ImageRepository:      opts.ImageRepository,
		ImageDigest:          opts.ImageDigest,
		ImageArtifactID:      opts.ImageArtifactID,
		AppName:              opts.AppName,
		FilesInspected:       len(files),
	}
	f.DockerfilePath = strings.TrimSpace(opts.DockerfilePath)
	if f.DockerfilePath == "" {
		f.DockerfilePath = "Dockerfile"
	}

	detectProjectType(&f, files)
	parseDockerfile(&f, files[f.DockerfilePath])
	parseEnvExample(&f, files)
	parseManifests(&f, files)
	if f.ReadmePath == "" {
		for name := range files {
			base := strings.ToLower(path.Base(name))
			if strings.HasPrefix(base, "readme") {
				f.ReadmePath = name
				break
			}
		}
	}
	defaultHealthPath(&f)
	return f
}

func detectProjectType(f *Facts, files map[string][]byte) {
	checks := []struct {
		file string
		kind string
	}{
		{"go.mod", "go"},
		{"package.json", "node"},
		{"requirements.txt", "python"},
		{"pyproject.toml", "python"},
		{"Pipfile", "python"},
		{"pom.xml", "java"},
		{"build.gradle", "java"},
		{"build.gradle.kts", "java"},
		{"index.html", "static"},
	}
	for _, c := range checks {
		if _, ok := files[c.file]; ok {
			f.DetectedType = c.kind
			f.DetectedTypeSource = c.file + ":1"
			return
		}
	}
	// 允许文件位于子目录（如 app/package.json）。
	keys := make([]string, 0, len(files))
	for name := range files {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		base := path.Base(name)
		for _, c := range checks {
			if base == c.file {
				f.DetectedType = c.kind
				f.DetectedTypeSource = name + ":1"
				return
			}
		}
	}
	f.DetectedType = "unknown"
	f.DetectedTypeSource = "rule:project-type"
}

func parseDockerfile(f *Facts, body []byte) {
	if len(body) == 0 {
		f.Warnings = append(f.Warnings, "未读取到 "+f.DockerfilePath)
		return
	}
	lines := strings.Split(string(body), "\n")
	for i := 0; i < len(lines); i++ {
		raw := strings.TrimSpace(lines[i])
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		start := i + 1
		// 合并行尾反斜杠续行。
		for strings.HasSuffix(raw, "\\") && i+1 < len(lines) {
			raw = strings.TrimSuffix(raw, "\\")
			i++
			raw += " " + strings.TrimSpace(lines[i])
		}
		upper := strings.ToUpper(raw)
		source := fmt.Sprintf("%s:%d", f.DockerfilePath, start)
		switch {
		case strings.HasPrefix(upper, "EXPOSE "):
			for _, tok := range strings.Fields(raw)[1:] {
				portPart := strings.SplitN(tok, "/", 2)[0]
				port, err := strconv.Atoi(portPart)
				if err != nil || port < 1 || port > 65535 {
					continue
				}
				f.ExposedPorts = append(f.ExposedPorts, port)
				f.ExposedPortSources[strconv.Itoa(port)] = source
			}
		case strings.HasPrefix(upper, "ENV "):
			rest := strings.TrimSpace(raw[4:])
			for _, pair := range envPairs(rest) {
				f.DockerfileEnv[pair[0]] = pair[1]
				f.DockerfileEnvSources[pair[0]] = source
			}
		}
	}
	f.ExposedPorts = dedupeInts(f.ExposedPorts)
}

func envPairs(rest string) [][2]string {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return nil
	}
	// 传统写法：ENV KEY VALUE WITH SPACES。
	if !strings.Contains(fields[0], "=") {
		if len(fields) >= 2 {
			return [][2]string{{fields[0], strings.Join(fields[1:], " ")}}
		}
		return nil
	}
	out := [][2]string{}
	for _, field := range fields {
		kv := strings.SplitN(field, "=", 2)
		if len(kv) != 2 || kv[0] == "" {
			continue
		}
		out = append(out, [2]string{kv[0], strings.Trim(kv[1], `"'`)})
	}
	return out
}

func parseEnvExample(f *Facts, files map[string][]byte) {
	names := make([]string, 0, len(files))
	for name := range files {
		base := strings.ToLower(path.Base(name))
		if base == ".env.example" || base == ".env.sample" || base == "env.example" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return
	}
	name := names[0]
	for i, line := range strings.Split(string(files[name]), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		if key == "" {
			continue
		}
		value := strings.Trim(strings.TrimSpace(kv[1]), `"'`)
		f.EnvExample[key] = value
		f.EnvExampleSources[key] = fmt.Sprintf("%s:%d", name, i+1)
	}
}

// yamlScalar 记录 YAML 标量的路径与行号，用于字段级证据。
type yamlScalar struct {
	Path  string
	Value string
	Line  int
}

func collectYAMLScalars(node *yaml.Node, prefix string, out *[]yamlScalar) {
	if node.Kind == yaml.ScalarNode {
		*out = append(*out, yamlScalar{Path: prefix, Value: node.Value, Line: node.Line})
		return
	}
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			collectYAMLScalars(child, prefix, out)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			val := node.Content[i+1]
			childPath := key.Value
			if prefix != "" {
				childPath = prefix + "." + key.Value
			}
			if val.Kind == yaml.ScalarNode {
				*out = append(*out, yamlScalar{Path: childPath, Value: val.Value, Line: key.Line})
				continue
			}
			collectYAMLScalars(val, childPath, out)
		}
	case yaml.SequenceNode:
		for i, child := range node.Content {
			childPath := fmt.Sprintf("%s.%d", prefix, i)
			collectYAMLScalars(child, childPath, out)
		}
	}
}

func (s yamlScalar) source(file string) string {
	return fmt.Sprintf("%s:%d", file, s.Line)
}

func findFirst(scalars []yamlScalar, pred func(yamlScalar) bool) (yamlScalar, bool) {
	for _, s := range scalars {
		if pred(s) {
			return s, true
		}
	}
	return yamlScalar{}, false
}

func parseManifests(f *Facts, files map[string][]byte) {
	names := make([]string, 0, len(files))
	for name := range files {
		ext := strings.ToLower(path.Ext(name))
		if ext == ".yaml" || ext == ".yml" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		body := files[name]
		if len(body) == 0 || len(body) > 1<<20 {
			continue
		}
		if !bytes.Contains(body, []byte("kind:")) {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(body, &doc); err != nil {
			continue
		}
		var scalars []yamlScalar
		collectYAMLScalars(&doc, "", &scalars)
		kind := ""
		if s, ok := findFirst(scalars, func(s yamlScalar) bool { return s.Path == "kind" }); ok {
			kind = s.Value
		}
		switch kind {
		case "Deployment", "StatefulSet":
			f.ManifestFiles = append(f.ManifestFiles, name)
			parseWorkloadManifest(f, name, scalars)
		case "Ingress":
			f.ManifestFiles = append(f.ManifestFiles, name)
			parseIngressManifest(f, name, scalars)
		}
	}
	f.ManifestFiles = dedupeStrings(f.ManifestFiles)
	f.ManifestPorts = dedupeInts(f.ManifestPorts)
	if f.ManifestSource == "" && len(f.ManifestFiles) > 0 {
		f.ManifestSource = f.ManifestFiles[0]
	}
}

func parseWorkloadManifest(f *Facts, file string, scalars []yamlScalar) {
	// replicas
	if s, ok := findFirst(scalars, func(s yamlScalar) bool {
		return s.Path == "spec.replicas"
	}); ok {
		if n, err := strconv.Atoi(s.Value); err == nil && n > 0 && n <= 50 {
			f.ManifestReplicas = n
		}
	}
	// 容器端口
	for _, s := range scalars {
		if !strings.HasSuffix(s.Path, ".ports.containerPort") {
			continue
		}
		port, err := strconv.Atoi(s.Value)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		f.ManifestPorts = append(f.ManifestPorts, port)
		if _, exists := f.ManifestPortSources[strconv.Itoa(port)]; !exists {
			f.ManifestPortSources[strconv.Itoa(port)] = s.source(file)
		}
		if f.ManifestSource == "" {
			f.ManifestSource = file
		}
	}
	// 镜像
	if s, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.HasSuffix(s.Path, ".containers.0.image")
	}); ok {
		f.ManifestImage = s.Value
	}
	// env
	for _, s := range scalars {
		if !strings.Contains(s.Path, ".env.") || !strings.HasSuffix(s.Path, ".value") {
			continue
		}
		base := strings.TrimSuffix(s.Path, ".value")
		nameScalar, ok := findFirst(scalars, func(c yamlScalar) bool {
			return c.Path == base+".name"
		})
		if ok {
			f.ManifestEnv[nameScalar.Value] = s.Value
			f.ManifestEnvSources[nameScalar.Value] = s.source(file)
		}
	}
	// resources
	var requests, limits ResourceList
	resourcesFound := false
	for _, s := range scalars {
		switch {
		case strings.HasSuffix(s.Path, ".resources.requests.cpu"):
			requests.CPU = s.Value
			resourcesFound = true
		case strings.HasSuffix(s.Path, ".resources.requests.memory"):
			requests.Memory = s.Value
			resourcesFound = true
		case strings.HasSuffix(s.Path, ".resources.limits.cpu"):
			limits.CPU = s.Value
			resourcesFound = true
		case strings.HasSuffix(s.Path, ".resources.limits.memory"):
			limits.Memory = s.Value
			resourcesFound = true
		}
	}
	if resourcesFound {
		f.ManifestResources = &Resources{Requests: requests, Limits: limits}
		f.ManifestResourcesSrc = file
	}
	// 探针
	readiness, rok := parseManifestProbe(scalars, ".readinessProbe")
	liveness, lok := parseManifestProbe(scalars, ".livenessProbe")
	if rok || lok {
		f.ManifestProbes = &Probes{}
		if rok {
			f.ManifestProbes.Readiness = readiness
		}
		if lok {
			f.ManifestProbes.Liveness = liveness
		}
		f.ManifestProbesSrc = file
	}
	// 策略
	for _, s := range scalars {
		if strings.HasSuffix(s.Path, ".strategy.type") && s.Value != "" {
			strategy := &Strategy{Type: s.Value}
			if v, ok := findFirst(scalars, func(c yamlScalar) bool {
				return strings.HasSuffix(c.Path, ".strategy.rollingUpdate.maxSurge")
			}); ok {
				strategy.MaxSurge = v.Value
			}
			if v, ok := findFirst(scalars, func(c yamlScalar) bool {
				return strings.HasSuffix(c.Path, ".strategy.rollingUpdate.maxUnavailable")
			}); ok {
				strategy.MaxUnavailable = v.Value
			}
			f.ManifestStrategy = strategy
			f.ManifestStrategySrc = s.source(file)
			break
		}
	}
}

func parseManifestProbe(scalars []yamlScalar, suffix string) (*Probe, bool) {
	pathScalar, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.HasSuffix(s.Path, suffix+".httpGet.path")
	})
	if !ok {
		return nil, false
	}
	portScalar, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.HasSuffix(s.Path, suffix+".httpGet.port")
	})
	if !ok {
		return nil, false
	}
	port, err := strconv.Atoi(portScalar.Value)
	if err != nil || port < 1 || port > 65535 {
		return nil, false
	}
	return &Probe{Path: pathScalar.Value, Port: port}, true
}

func parseIngressManifest(f *Facts, file string, scalars []yamlScalar) {
	hostScalar, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.Contains(s.Path, ".rules.") && strings.HasSuffix(s.Path, ".host")
	})
	if !ok {
		return
	}
	ing := Ingress{Enabled: true, Host: hostScalar.Value, Path: "/", PathType: "Prefix"}
	if p, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.Contains(s.Path, ".rules.") && strings.HasSuffix(s.Path, ".paths.0.path")
	}); ok && p.Value != "" {
		ing.Path = p.Value
	}
	if p, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.Contains(s.Path, ".rules.") && strings.HasSuffix(s.Path, ".paths.0.pathType")
	}); ok && p.Value != "" {
		ing.PathType = p.Value
	}
	if tls, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.HasPrefix(s.Path, "spec.tls.0.hosts.0")
	}); ok && tls.Value != "" {
		ing.TLS = true
	}
	if secret, ok := findFirst(scalars, func(s yamlScalar) bool {
		return strings.HasPrefix(s.Path, "spec.tls.0.secretName")
	}); ok && secret.Value != "" {
		ing.TLSSecret = secret.Value
	}
	if f.ManifestIngress == nil {
		f.ManifestIngress = &ing
		f.ManifestIngressSrc = hostScalar.source(file)
	}
}

func defaultHealthPath(f *Facts) {
	switch f.DetectedType {
	case "static":
		f.HealthPath = "/"
	case "go", "node", "python", "java":
		f.HealthPath = "/healthz"
	default:
		f.HealthPath = "/"
	}
	f.HealthPathSource = "rule:health-path"
}

func dedupeInts(in []int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// ReadSnapshotFiles 读取 tar / tar.gz 快照，只保留证据相关的小文件。
// 快照只在内存中处理，不落控制面磁盘。
func ReadSnapshotFiles(r io.Reader, limits SnapshotLimits) (map[string][]byte, error) {
	if limits.MaxBytes <= 0 || limits.MaxFiles <= 0 || limits.MaxFileBytes <= 0 {
		limits = DefaultSnapshotLimits()
	}
	br := bufio.NewReaderSize(r, 64<<10)
	reader := io.Reader(br)
	if magic, err := br.Peek(2); err == nil && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("解压快照失败: %w", err)
		}
		defer gz.Close()
		reader = gz
	}

	tr := tar.NewReader(reader)
	raw := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("读取快照失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > limits.MaxFileBytes {
			continue
		}
		name := normalizeArchivePath(hdr.Name)
		if name == "" || !evidenceFile(name) {
			continue
		}
		if len(raw) >= limits.MaxFiles || total+hdr.Size > limits.MaxBytes {
			break
		}
		body, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return nil, fmt.Errorf("读取快照文件失败: %w", err)
		}
		raw[name] = body
		total += int64(len(body))
	}
	return stripCommonRoot(raw), nil
}

func normalizeArchivePath(name string) string {
	name = strings.TrimPrefix(path.Clean(strings.ReplaceAll(name, "\\", "/")), "./")
	if name == "." || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") {
		return ""
	}
	if strings.Contains(name, ".git/") {
		return ""
	}
	return name
}

func evidenceFile(name string) bool {
	base := strings.ToLower(path.Base(name))
	if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile") {
		return true
	}
	if strings.HasPrefix(base, ".env") || strings.HasPrefix(base, "env.") {
		return true
	}
	switch base {
	case "readme.md", "readme", "readme.txt", "package.json", "requirements.txt", "pyproject.toml",
		"pipfile", "go.mod", "pom.xml", "build.gradle", "build.gradle.kts", "index.html":
		return true
	}
	ext := strings.ToLower(path.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

// stripCommonRoot 去掉归档顶层目录（GitHub/GitLab tarball 会附带 owner-repo-sha/）。
func stripCommonRoot(files map[string][]byte) map[string][]byte {
	if len(files) == 0 {
		return files
	}
	root := ""
	for name := range files {
		first := strings.SplitN(name, "/", 2)[0]
		if !strings.Contains(name, "/") {
			return files
		}
		if root == "" {
			root = first
		} else if root != first {
			return files
		}
	}
	if root == "" {
		return files
	}
	out := make(map[string][]byte, len(files))
	for name, body := range files {
		out[strings.TrimPrefix(name, root+"/")] = body
	}
	return out
}
