// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// rollbackSpecDiff 描述回滚目标 revision 与当前 deployment 的差异，供确认弹窗展示。
type rollbackSpecDiff struct {
	CurrentRevision    int    `json:"current_revision"`
	TargetRevision     int    `json:"target_revision"`
	CurrentImageDigest string `json:"current_image_digest"`
	TargetImageDigest  string `json:"target_image_digest"`
	DigestChanged      bool   `json:"digest_changed"`
	AppSpecChanged     bool   `json:"app_spec_changed"`
	AppSpecDiff        string `json:"app_spec_diff"`
}

func buildRollbackDiff(current, target model.Deployment) rollbackSpecDiff {
	currentSpec := normalizedRollbackSpec(maskSpecJSON(current.AppSpecJSON), current.ImageDigest)
	targetSpec := normalizedRollbackSpec(maskSpecJSON(target.AppSpecJSON), target.ImageDigest)
	diffText := unifiedLineDiff(
		fmt.Sprintf("current (revision %d)", current.Revision), string(currentSpec),
		fmt.Sprintf("target (revision %d)", target.Revision), string(targetSpec),
	)
	return rollbackSpecDiff{
		CurrentRevision:    current.Revision,
		TargetRevision:     target.Revision,
		CurrentImageDigest: current.ImageDigest,
		TargetImageDigest:  target.ImageDigest,
		DigestChanged:      current.ImageDigest != target.ImageDigest,
		AppSpecChanged:     strings.TrimSpace(diffText) != "",
		AppSpecDiff:        diffText,
	}
}

// normalizedRollbackSpec 统一注入部署实际使用的 digest，并输出键有序的缩进 JSON，避免因字段顺序产生伪差异。
func normalizedRollbackSpec(raw json.RawMessage, digest string) []byte {
	var spec map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &spec) != nil || spec == nil {
		spec = map[string]any{"raw": string(raw)}
	}
	image, _ := spec["image"].(map[string]any)
	if image == nil {
		image = map[string]any{}
		spec["image"] = image
	}
	image["digest"] = digest
	out, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return raw
	}
	return out
}

type lineDiffOp struct {
	kind byte // ' '、'-'、'+'
	line string
}

// unifiedLineDiff 以 LCS 生成带 3 行上下文的 unified diff；无差异时返回空字符串。
func unifiedLineDiff(oldLabel, oldText, newLabel, newText string) string {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)
	ops := lcsLineOps(oldLines, newLines)

	var changed []int
	for i, op := range ops {
		if op.kind != ' ' {
			changed = append(changed, i)
		}
	}
	if len(changed) == 0 {
		return ""
	}

	const contextLines = 3
	type span struct{ start, end int }
	var spans []span
	cur := span{start: changed[0], end: changed[0]}
	for _, idx := range changed[1:] {
		if idx <= cur.end+2*contextLines+1 {
			cur.end = idx
			continue
		}
		spans = append(spans, cur)
		cur = span{start: idx, end: idx}
	}
	spans = append(spans, cur)

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldLabel, newLabel)
	for _, sp := range spans {
		start := sp.start - contextLines
		if start < 0 {
			start = 0
		}
		end := sp.end + contextLines + 1
		if end > len(ops) {
			end = len(ops)
		}
		oldBefore, newBefore := 0, 0
		for _, op := range ops[:start] {
			if op.kind != '+' {
				oldBefore++
			}
			if op.kind != '-' {
				newBefore++
			}
		}
		oldCount, newCount := 0, 0
		for _, op := range ops[start:end] {
			if op.kind != '+' {
				oldCount++
			}
			if op.kind != '-' {
				newCount++
			}
		}
		oldStart, newStart := oldBefore+1, newBefore+1
		if oldCount == 0 {
			oldStart = oldBefore
		}
		if newCount == 0 {
			newStart = newBefore
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range ops[start:end] {
			b.WriteByte(op.kind)
			b.WriteString(op.line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func lcsLineOps(a, b []string) []lineDiffOp {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	ops := make([]lineDiffOp, 0, n+m)
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			ops = append(ops, lineDiffOp{kind: ' ', line: a[i]})
			i++
			j++
		case j < m && (i == n || dp[i][j+1] > dp[i+1][j]):
			ops = append(ops, lineDiffOp{kind: '+', line: b[j]})
			j++
		default:
			ops = append(ops, lineDiffOp{kind: '-', line: a[i]})
			i++
		}
	}
	return ops
}
