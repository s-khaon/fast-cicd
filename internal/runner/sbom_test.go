// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateSBOMFromBuildContext(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package-lock.json", `{
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "demo", "version": "1.0.0"},
    "node_modules/lodash": {"version": "4.17.21"}
  }
}`)
	write("go.mod", `module example.com/demo
go 1.23
require github.com/pkg/errors v0.9.1
require (
	golang.org/x/sys v0.20.0 // indirect
)
`)
	write("requirements.txt", "requests==2.31.0 # http\nflask>=3.0\n-r other.txt\n")
	write("Cargo.lock", `[[package]]
name = "serde"
version = "1.0.200"
source = "registry+https://github.com/rust-lang/crates.io-index"
`)
	write("composer.lock", `{"packages":[{"name":"monolog/monolog","version":"3.6.0"}]}`)
	// 被忽略目录中的清单不应进入 SBOM。
	write("node_modules/inner/package-lock.json", `{"lockfileVersion":3,"packages":{"node_modules/ignored":{"version":"1.0.0"}}}`)
	write("vendor/demo/go.mod", "module ignored\nrequire example.com/ignored v1.0.0\n")

	raw, err := GenerateSBOM(root)
	if err != nil {
		t.Fatal(err)
	}
	var doc sbomDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.BOMFormat != "CycloneDX" || doc.SpecVersion != "1.5" {
		t.Fatalf("doc header = %+v", doc)
	}
	got := map[string]bool{}
	for _, component := range doc.Components {
		got[component.PURL] = true
	}
	for _, want := range []string{
		"pkg:npm/lodash@4.17.21",
		"pkg:golang/github.com/pkg/errors@v0.9.1",
		"pkg:golang/golang.org/x/sys@v0.20.0",
		"pkg:pypi/requests@2.31.0",
		"pkg:cargo/serde@1.0.200",
		"pkg:composer/monolog/monolog@3.6.0",
	} {
		if !got[want] {
			t.Fatalf("SBOM missing %s in %s", want, string(raw))
		}
	}
	for purl := range got {
		if strings.Contains(purl, "ignored") || strings.Contains(purl, "flask") {
			t.Fatalf("unexpected component %s in %s", purl, string(raw))
		}
	}
}

func TestGenerateSBOMEmptyContext(t *testing.T) {
	raw, err := GenerateSBOM(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var doc sbomDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.BOMFormat != "CycloneDX" || len(doc.Components) != 0 {
		t.Fatalf("empty doc = %+v", doc)
	}
}
