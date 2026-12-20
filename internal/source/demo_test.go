// SPDX-License-Identifier: Apache-2.0

package source

import (
	"archive/tar"
	"context"
	"io"
	"strings"
	"testing"
)

func TestDemoProviderSnapshotAndDetect(t *testing.T) {
	provider, err := New(Config{Kind: "demo"})
	if err != nil {
		t.Fatalf("New demo: %v", err)
	}
	defer provider.Close()

	refs, err := provider.ListRefs(context.Background())
	if err != nil || len(refs) != 1 || refs[0] != "main" {
		t.Fatalf("ListRefs = %v, %v", refs, err)
	}
	commit, err := provider.ResolveRef(context.Background(), "main")
	if err != nil || commit == "" {
		t.Fatalf("ResolveRef = %q, %v", commit, err)
	}
	found, err := provider.DetectDockerfile(context.Background(), "main", "Dockerfile")
	if err != nil || !found {
		t.Fatalf("DetectDockerfile = %v, %v", found, err)
	}
	reader, ok := provider.(FileReader)
	if !ok {
		t.Fatal("demo provider should implement FileReader")
	}
	body, err := reader.ReadFile(context.Background(), "main", "Dockerfile")
	if err != nil || !strings.Contains(string(body), "EXPOSE 3000") {
		t.Fatalf("ReadFile = %q, %v", string(body), err)
	}

	snapshot, err := provider.OpenSnapshot(context.Background(), commit)
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	defer snapshot.Close()
	tr := tar.NewReader(snapshot)
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		seen[hdr.Name] = true
	}
	for _, name := range []string{"demo-node/Dockerfile", "demo-node/server.js", "demo-node/package.json"} {
		if !seen[name] {
			t.Fatalf("snapshot missing %s; got %v", name, seen)
		}
	}
}
