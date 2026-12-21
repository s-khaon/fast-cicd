// SPDX-License-Identifier: Apache-2.0

// Package examples 只用于把内置示例项目编译进控制面二进制。
package examples

import "embed"

// DemoNode 是 examples/demo-node 的只读内嵌副本。
//
//go:embed all:demo-node
var DemoNode embed.FS
