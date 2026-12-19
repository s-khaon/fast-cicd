// SPDX-License-Identifier: Apache-2.0

// Package runner 实现集群内/集群外 rootless BuildKit 构建代理。
package runner

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrArchiveTooLarge 表示快照超过大小上限。
var ErrArchiveTooLarge = errors.New("构建快照超过大小上限")

// ExtractTar 将 tar 流安全解压到 dst，拒绝路径穿越与越界链接。
func ExtractTar(dst string, r io.Reader, maxBytes int64, stripTop bool) (int64, error) {
	root, err := filepath.Abs(dst)
	if err != nil {
		return 0, err
	}
	tr := tar.NewReader(r)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return total, fmt.Errorf("读取 tar: %w", err)
		}
		name := cleanArchiveName(hdr.Name)
		if stripTop {
			name = stripFirstComponent(name)
		}
		if name == "" || name == "." {
			continue
		}
		if !safeRelative(name) {
			return total, fmt.Errorf("非法快照路径: %s", hdr.Name)
		}
		target := filepath.Join(root, name)
		if !withinRoot(root, target) {
			return total, fmt.Errorf("快照路径越界: %s", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return total, err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return total, err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return total, err
			}
			written, copyErr := io.Copy(f, io.LimitReader(tr, maxBytes-total+1))
			closeErr := f.Close()
			total += written
			if copyErr != nil {
				return total, copyErr
			}
			if closeErr != nil {
				return total, closeErr
			}
			if total > maxBytes {
				return total, ErrArchiveTooLarge
			}
		case tar.TypeSymlink:
			link := hdr.Linkname
			if link == "" || filepath.IsAbs(link) {
				return total, fmt.Errorf("拒绝绝对符号链接: %s", hdr.Name)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), link))
			if !withinRoot(root, resolved) {
				return total, fmt.Errorf("符号链接越界: %s -> %s", hdr.Name, link)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return total, err
			}
			_ = os.Remove(target)
			if err := os.Symlink(link, target); err != nil {
				return total, err
			}
		case tar.TypeLink:
			linkName := cleanArchiveName(hdr.Linkname)
			if stripTop {
				linkName = stripFirstComponent(linkName)
			}
			if !safeRelative(linkName) {
				return total, fmt.Errorf("非法硬链接: %s", hdr.Linkname)
			}
			source := filepath.Join(root, linkName)
			if !withinRoot(root, source) {
				return total, fmt.Errorf("硬链接越界: %s", hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return total, err
			}
			_ = os.Remove(target)
			if err := os.Link(source, target); err != nil {
				return total, err
			}
		default:
			// 忽略设备文件、FIFO 等类型。
		}
	}
	return total, nil
}

func cleanArchiveName(name string) string {
	name = strings.TrimPrefix(name, "./")
	name = path.Clean(name)
	if name == "." {
		return ""
	}
	return name
}

func stripFirstComponent(name string) string {
	parts := strings.SplitN(name, "/", 2)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

func safeRelative(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
