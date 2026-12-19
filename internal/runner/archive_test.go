// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tarEntry 描述一个测试用 tar 条目。
type tarEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
	mode     int64
}

func buildTar(t *testing.T, entries []tarEntry) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		typeflag := e.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: e.name, Typeflag: typeflag, Mode: mode, Size: int64(len(e.body)), Linkname: e.linkname}
		if typeflag != tar.TypeReg && typeflag != tar.TypeRegA {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func TestExtractTarStripsTopLevel(t *testing.T) {
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{name: "acme-main/Dockerfile", body: "FROM scratch\n"},
		{name: "acme-main/app/main.go", body: "package main\n"},
	})
	n, err := ExtractTar(dst, archive, 1<<20, true)
	if err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	if n == 0 {
		t.Fatal("expected non-zero extracted bytes")
	}
	raw, err := os.ReadFile(filepath.Join(dst, "Dockerfile"))
	if err != nil || string(raw) != "FROM scratch\n" {
		t.Fatalf("Dockerfile = %q err=%v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "app", "main.go")); err != nil {
		t.Fatalf("app/main.go missing: %v", err)
	}
}

func TestExtractTarKeepsSSHRelativePaths(t *testing.T) {
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{name: "./Dockerfile", body: "FROM scratch\n"},
		{name: "./src/a.txt", body: "a"},
	})
	if _, err := ExtractTar(dst, archive, 1<<20, false); err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "Dockerfile")); err != nil {
		t.Fatalf("Dockerfile missing: %v", err)
	}
}

func TestExtractTarRejectsTraversal(t *testing.T) {
	cases := []tarEntry{
		{name: "../evil.txt", body: "x"},
		{name: "a/../../evil.txt", body: "x"},
		{name: "/etc/passwd", body: "x"},
	}
	for _, c := range cases {
		archive := buildTar(t, []tarEntry{c})
		if _, err := ExtractTar(t.TempDir(), archive, 1<<20, false); err == nil {
			t.Fatalf("entry %q should be rejected", c.name)
		}
	}
}

func TestExtractTarRejectsEscapingSymlink(t *testing.T) {
	archive := buildTar(t, []tarEntry{
		{name: "link", typeflag: tar.TypeSymlink, linkname: "../../etc/passwd"},
	})
	if _, err := ExtractTar(t.TempDir(), archive, 1<<20, false); err == nil {
		t.Fatal("escaping symlink should be rejected")
	}
	archive = buildTar(t, []tarEntry{
		{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
	})
	if _, err := ExtractTar(t.TempDir(), archive, 1<<20, false); err == nil {
		t.Fatal("absolute symlink should be rejected")
	}
}

func TestExtractTarHonorsSizeLimit(t *testing.T) {
	archive := buildTar(t, []tarEntry{{name: "big.bin", body: strings.Repeat("a", 4096)}})
	_, err := ExtractTar(t.TempDir(), archive, 1024, false)
	if !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("err = %v, want ErrArchiveTooLarge", err)
	}
}

func TestExtractTarSupportsHardlinks(t *testing.T) {
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{name: "a.txt", body: "shared"},
		{name: "b.txt", typeflag: tar.TypeLink, linkname: "a.txt"},
	})
	if _, err := ExtractTar(dst, archive, 1<<20, false); err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dst, "b.txt"))
	if err != nil || string(raw) != "shared" {
		t.Fatalf("hardlink content = %q err=%v", raw, err)
	}
}

func TestExtractTarIgnoresUnsupportedTypes(t *testing.T) {
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{
		{name: "fifo", typeflag: tar.TypeFifo},
		{name: "ok.txt", body: "ok"},
	})
	if _, err := ExtractTar(dst, archive, 1<<20, false); err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "ok.txt")); err != nil {
		t.Fatalf("regular file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "fifo")); !os.IsNotExist(err) {
		t.Fatalf("fifo should be skipped, stat err=%v", err)
	}
}

func TestExtractTarExecutableBit(t *testing.T) {
	dst := t.TempDir()
	archive := buildTar(t, []tarEntry{{name: "run.sh", body: "#!/bin/sh\n", mode: 0o755}})
	if _, err := ExtractTar(dst, archive, 1<<20, false); err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	info, err := os.Stat(filepath.Join(dst, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("expected executable mode, got %v", info.Mode())
	}
}

func TestExtractTarEmptyStream(t *testing.T) {
	n, err := ExtractTar(t.TempDir(), bytes.NewReader(nil), 1<<20, false)
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := io.Copy(io.Discard, bytes.NewReader(nil)); err != nil {
		t.Fatal(err)
	}
}
