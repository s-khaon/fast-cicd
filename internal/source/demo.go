// SPDX-License-Identifier: Apache-2.0

package source

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/fast-cicd/fast-cicd/examples"
)

const demoRoot = "demo-node"

// demoCommit 是内置示例源的稳定 commit 标识；内容变化时哈希随之变化。
var demoCommit = func() string {
	h := sha256.New()
	_ = fs.WalkDir(examples.DemoNode, demoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, readErr := examples.DemoNode.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		_, _ = h.Write([]byte(p))
		_, _ = h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}()

type demoProvider struct{}

func newDemo(Config) (Provider, error) {
	return &demoProvider{}, nil
}

func (d *demoProvider) Close() error { return nil }

func (d *demoProvider) ListRefs(context.Context) ([]string, error) {
	return []string{"main"}, nil
}

func (d *demoProvider) ListTags(context.Context) ([]string, error) {
	return []string{}, nil
}

func (d *demoProvider) ResolveRef(_ context.Context, ref string) (string, error) {
	if ref != "" && ref != "main" {
		return "", NewError(CodePathNotFound, "内置示例只有 main 分支")
	}
	return demoCommit, nil
}

func (d *demoProvider) DefaultBranch(context.Context) (string, error) {
	return "main", nil
}

func (d *demoProvider) ListDockerfiles(context.Context, string) ([]string, error) {
	paths := []string{}
	err := fs.WalkDir(examples.DemoNode, demoRoot, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		paths = append(paths, strings.TrimPrefix(p, demoRoot+"/"))
		return nil
	})
	if err != nil {
		return nil, NewError(CodeUnreachable, "扫描内置示例 Dockerfile 失败")
	}
	return filterDockerfiles(paths), nil
}

func (d *demoProvider) DetectDockerfile(_ context.Context, _ string, dockerfilePath string) (bool, error) {
	name := path.Join(demoRoot, strings.TrimPrefix(strings.TrimSpace(dockerfilePath), "/"))
	info, err := fs.Stat(examples.DemoNode, name)
	if err != nil {
		return false, nil
	}
	return !info.IsDir(), nil
}

// ReadFile 让项目探测可以读取 Dockerfile 的 EXPOSE。
func (d *demoProvider) ReadFile(_ context.Context, _ string, filePath string) ([]byte, error) {
	name := path.Join(demoRoot, strings.TrimPrefix(strings.TrimSpace(filePath), "/"))
	body, err := examples.DemoNode.ReadFile(name)
	if err != nil {
		return nil, NewError(CodePathNotFound, "内置示例中不存在 "+filePath)
	}
	return body, nil
}

// OpenSnapshot 返回带顶层目录的 tar；Runner 会剥掉第一层目录。
func (d *demoProvider) OpenSnapshot(context.Context, string) (io.ReadCloser, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := fs.WalkDir(examples.DemoNode, demoRoot, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = p
		if entry.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := examples.DemoNode.ReadFile(p)
		if err != nil {
			return err
		}
		_, err = tw.Write(body)
		return err
	})
	if err != nil {
		return nil, NewError(CodeUnreachable, "生成内置示例快照失败: "+err.Error())
	}
	if err := tw.Close(); err != nil {
		return nil, NewError(CodeUnreachable, "生成内置示例快照失败: "+err.Error())
	}
	return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
}
