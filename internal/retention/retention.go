// SPDX-License-Identifier: Apache-2.0

// Package retention 提供数据保留期的纯计算与校验逻辑。
//
// 保留天数定义在系统配置 retention.audit_days / retention.build_log_days：
// 0 表示不清理；正数表示保留最近 N 天（按 UTC 时间计算）。
package retention

import (
	"fmt"
	"time"
)

// MaxDays 是单个保留期允许的最大天数（约 10 年），避免误配置导致长期不清理。
const MaxDays = 3650

// ValidateDays 校验保留天数：0 表示关闭，最大 MaxDays。
func ValidateDays(days int) error {
	if days < 0 || days > MaxDays {
		return fmt.Errorf("保留天数必须在 0-%d 之间（0 表示不清理）", MaxDays)
	}
	return nil
}

// Cutoff 返回以 now 为基准的清理截止时间；days=0 时 enabled=false。
// 截止时间之前（created_at < cutoff）的数据会被清理。
func Cutoff(now time.Time, days int) (cutoff time.Time, enabled bool) {
	if days <= 0 {
		return time.Time{}, false
	}
	return now.UTC().Add(-time.Duration(days) * 24 * time.Hour), true
}
