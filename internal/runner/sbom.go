// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	sbomMaxComponents = 500
	sbomMaxFileBytes  = 4 << 20
	sbomMaxFiles      = 5000
)

type sbomDocument struct {
	BOMFormat   string          `json:"bomFormat"`
	SpecVersion string          `json:"specVersion"`
	Version     int             `json:"version"`
	Metadata    sbomMetadata    `json:"metadata"`
	Components  []sbomComponent `json:"components"`
}

type sbomMetadata struct {
	Timestamp string `json:"timestamp"`
}

type sbomComponent struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Version string `json:"version"`
	PURL    string `json:"purl"`
}

// GenerateSBOM 从构建上下文中常见的依赖清单/锁文件生成轻量 CycloneDX JSON SBOM。
// 不解析镜像层文件系统，因此不需要在 Runner 镜像内安装额外工具；未识别到清单时返回空组件列表。
func GenerateSBOM(root string) ([]byte, error) {
	components := map[string]sbomComponent{}
	files := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if path != root && sbomSkipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		files++
		if files > sbomMaxFiles {
			return filepath.SkipAll
		}
		info, err := entry.Info()
		if err != nil || info.Size() > sbomMaxFileBytes {
			return nil
		}
		add := func(ecosystem, name, version string) {
			name = strings.TrimSpace(name)
			version = strings.TrimSpace(version)
			if name == "" || version == "" {
				return
			}
			purl := sbomPURL(ecosystem, name, version)
			components[purl] = sbomComponent{Type: "library", Name: name, Version: version, PURL: purl}
		}
		switch filepath.Base(path) {
		case "package-lock.json":
			parsePackageLock(path, add)
		case "go.mod":
			parseGoMod(path, add)
		case "requirements.txt":
			parseRequirements(path, add)
		case "Cargo.lock":
			parseCargoLock(path, add)
		case "composer.lock":
			parseComposerLock(path, add)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	keys := make([]string, 0, len(components))
	for key := range components {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > sbomMaxComponents {
		keys = keys[:sbomMaxComponents]
	}
	list := make([]sbomComponent, 0, len(keys))
	for _, key := range keys {
		list = append(list, components[key])
	}
	doc := sbomDocument{
		BOMFormat:   "CycloneDX",
		SpecVersion: "1.5",
		Version:     1,
		Metadata:    sbomMetadata{Timestamp: time.Now().UTC().Format(time.RFC3339)},
		Components:  list,
	}
	return json.Marshal(doc)
}

func sbomSkipDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", "vendor", ".venv", "venv", "dist", "build", "target", "__pycache__":
		return true
	}
	return false
}

func sbomPURL(ecosystem, name, version string) string {
	switch ecosystem {
	case "npm":
		return "pkg:npm/" + name + "@" + version
	case "golang":
		return "pkg:golang/" + name + "@" + version
	case "pypi":
		return "pkg:pypi/" + strings.ToLower(name) + "@" + version
	case "cargo":
		return "pkg:cargo/" + name + "@" + version
	case "composer":
		return "pkg:composer/" + name + "@" + version
	default:
		return "pkg:generic/" + name + "@" + version
	}
}

func parsePackageLock(path string, add func(ecosystem, name, version string)) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var lock struct {
		Packages map[string]struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if json.Unmarshal(raw, &lock) != nil {
		return
	}
	for key, pkg := range lock.Packages {
		if key == "" {
			continue
		}
		name := pkg.Name
		if idx := strings.LastIndex(key, "node_modules/"); idx >= 0 {
			name = key[idx+len("node_modules/"):]
		}
		if name == "" {
			continue
		}
		add("npm", name, pkg.Version)
	}
	if len(lock.Packages) == 0 {
		for name, dep := range lock.Dependencies {
			add("npm", name, dep.Version)
		}
	}
}

func parseGoMod(path string, add func(ecosystem, name, version string)) {
	fh, err := os.Open(path)
	if err != nil {
		return
	}
	defer fh.Close()
	inRequire := false
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if fields[0] == "require" {
			if len(fields) == 2 && fields[1] == "(" {
				inRequire = true
				continue
			}
			if len(fields) >= 3 {
				add("golang", fields[1], fields[2])
				continue
			}
		}
		if inRequire {
			if fields[0] == ")" {
				inRequire = false
				continue
			}
			if len(fields) >= 2 {
				add("golang", fields[0], fields[1])
			}
		}
	}
}

func parseRequirements(path string, add func(ecosystem, name, version string)) {
	fh, err := os.Open(path)
	if err != nil {
		return
	}
	defer fh.Close()
	scanner := bufio.NewScanner(fh)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" || strings.HasPrefix(line, "-") {
			continue
		}
		if idx := strings.Index(line, ";"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		name, version, ok := strings.Cut(line, "==")
		if !ok {
			continue
		}
		if idx := strings.Index(name, "["); idx >= 0 {
			name = name[:idx]
		}
		add("pypi", name, version)
	}
}

func parseCargoLock(path string, add func(ecosystem, name, version string)) {
	fh, err := os.Open(path)
	if err != nil {
		return
	}
	defer fh.Close()
	scanner := bufio.NewScanner(fh)
	var name, version string
	flush := func() {
		if name != "" && version != "" {
			add("cargo", name, version)
		}
		name, version = "", ""
	}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "[[package]]" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "name = ") {
			name = strings.Trim(strings.TrimPrefix(line, "name = "), `"`)
		} else if strings.HasPrefix(line, "version = ") {
			version = strings.Trim(strings.TrimPrefix(line, "version = "), `"`)
		}
	}
	flush()
}

func parseComposerLock(path string, add func(ecosystem, name, version string)) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var lock struct {
		Packages    []struct{ Name, Version string } `json:"packages"`
		PackagesDev []struct{ Name, Version string } `json:"packages-dev"`
	}
	if json.Unmarshal(raw, &lock) != nil {
		return
	}
	for _, pkg := range append(lock.Packages, lock.PackagesDev...) {
		add("composer", pkg.Name, pkg.Version)
	}
}
