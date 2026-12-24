// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"testing"
)

func TestNormalizeQuotaSnapshot(t *testing.T) {
	// 新格式：target 自检写入的 items[].hard（多 ResourceQuota 汇总）。
	newShape := json.RawMessage(`{"items":[{"name":"default","hard":{"requests.cpu":"2","requests.memory":"1Gi","pods":"10"},"used":{"pods":"2"}},{"name":"extra","hard":{"limits.cpu":"4"}}],"limit_ranges":[{"name":"default-limits"}]}`)
	got := normalizeQuota(newShape)
	if got["requests.cpu"] != "2" || got["requests.memory"] != "1Gi" || got["limits.cpu"] != "4" || len(got) != 4 {
		t.Fatalf("normalize new snapshot = %+v", got)
	}
	// 旧格式 {"hard": {...}} 与扁平 map 保持兼容。
	legacy := normalizeQuota(json.RawMessage(`{"hard":{"requests.cpu":"1","pods":"5"}}`))
	if legacy["requests.cpu"] != "1" || legacy["pods"] != "5" {
		t.Fatalf("normalize legacy hard = %+v", legacy)
	}
	flat := normalizeQuota(json.RawMessage(`{"requests.cpu":"500m","pods":8}`))
	if flat["requests.cpu"] != "500m" || flat["pods"] != "8" {
		t.Fatalf("normalize flat = %+v", flat)
	}
	if empty := normalizeQuota(json.RawMessage(`{}`)); len(empty) != 0 {
		t.Fatalf("normalize empty = %+v", empty)
	}
}
