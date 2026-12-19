// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"strconv"
	"strings"
)

// Diff 生成两份渲染清单的 unified diff（3 行上下文）。
// 空 previous 表示首次部署，所有行都标记为新增。
func Diff(previous, next []byte) string {
	oldLines := splitLines(string(previous))
	newLines := splitLines(string(next))
	if len(oldLines) == 0 && len(newLines) == 0 {
		return ""
	}
	if string(previous) == string(next) {
		return ""
	}

	ops := lcsOps(oldLines, newLines)
	var b strings.Builder
	b.WriteString("--- previous\n+++ next\n")

	const context = 3
	type span struct{ start, end int }
	spans := []span{}
	for i, op := range ops {
		if op.kind == opEqual {
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i + context + 1
		if end > len(ops) {
			end = len(ops)
		}
		if n := len(spans); n > 0 && start <= spans[n-1].end {
			if end > spans[n-1].end {
				spans[n-1].end = end
			}
			continue
		}
		spans = append(spans, span{start: start, end: end})
	}
	for _, s := range spans {
		writeHunk(&b, ops, s.start, s.end)
	}
	return b.String()
}

type opKind int

const (
	opEqual opKind = iota
	opDelete
	opInsert
)

type diffOp struct {
	kind opKind
	line string
}

func splitLines(body string) []string {
	if body == "" {
		return nil
	}
	body = strings.TrimSuffix(body, "\n")
	return strings.Split(body, "\n")
}

// lcsOps 用最长公共子序列生成编辑操作，保证输出稳定。
func lcsOps(oldLines, newLines []string) []diffOp {
	n, m := len(oldLines), len(newLines)
	table := make([][]int, n+1)
	for i := range table {
		table[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				table[i][j] = table[i+1][j+1] + 1
			} else if table[i+1][j] >= table[i][j+1] {
				table[i][j] = table[i+1][j]
			} else {
				table[i][j] = table[i][j+1]
			}
		}
	}
	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, diffOp{kind: opEqual, line: oldLines[i]})
			i++
			j++
		case table[i+1][j] >= table[i][j+1]:
			ops = append(ops, diffOp{kind: opDelete, line: oldLines[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: opInsert, line: newLines[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: opDelete, line: oldLines[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: opInsert, line: newLines[j]})
	}
	return ops
}

func writeHunk(b *strings.Builder, ops []diffOp, start, end int) {
	oldStart, newStart := 0, 0
	for i := 0; i < start; i++ {
		switch ops[i].kind {
		case opEqual:
			oldStart++
			newStart++
		case opDelete:
			oldStart++
		case opInsert:
			newStart++
		}
	}
	oldCount, newCount := 0, 0
	for i := start; i < end; i++ {
		switch ops[i].kind {
		case opEqual:
			oldCount++
			newCount++
		case opDelete:
			oldCount++
		case opInsert:
			newCount++
		}
	}
	b.WriteString("@@ -")
	if oldCount == 0 {
		b.WriteString(intToString(oldStart))
	} else {
		b.WriteString(intToString(oldStart + 1))
		b.WriteString(",")
		b.WriteString(intToString(oldCount))
	}
	b.WriteString(" +")
	if newCount == 0 {
		b.WriteString(intToString(newStart))
	} else {
		b.WriteString(intToString(newStart + 1))
		b.WriteString(",")
		b.WriteString(intToString(newCount))
	}
	b.WriteString(" @@\n")
	for i := start; i < end; i++ {
		switch ops[i].kind {
		case opEqual:
			b.WriteString(" ")
		case opDelete:
			b.WriteString("-")
		case opInsert:
			b.WriteString("+")
		}
		b.WriteString(ops[i].line)
		b.WriteString("\n")
	}
}

func intToString(v int) string {
	return strconv.Itoa(v)
}
