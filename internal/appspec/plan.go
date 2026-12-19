// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// DefaultPlanTTL 是 DeployPlan 的默认有效期。
const DefaultPlanTTL = 30 * time.Minute

// PlanInput 是生成 plan hash 的不可变输入。
// IssuedAt 作为一次性盐：同一 spec 重新确认会得到新 plan，旧 plan 同时被作废。
type PlanInput struct {
	SpecHash    string
	TargetID    string
	Namespace   string
	ImageDigest string
	IssuedAt    string
	Nonce       string
}

// ComputePlanHash 计算不可变 plan hash；任一字段变化都会得到新 hash。
func ComputePlanHash(in PlanInput) string {
	payload := fmt.Sprintf("appspec=%s\ntarget=%s\nnamespace=%s\ndigest=%s\nissued_at=%s\nnonce=%s\n",
		in.SpecHash, in.TargetID, in.Namespace, in.ImageDigest, in.IssuedAt, in.Nonce)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// PlanState 描述 plan 的可用性。
type PlanState struct {
	Expired     bool `json:"expired"`
	Invalidated bool `json:"invalidated"`
	Used        bool `json:"used"`
	Usable      bool `json:"usable"`
}

// PlanError 是 plan 校验失败的可分类错误。
type PlanError struct {
	Code    string
	Message string
}

func (e *PlanError) Error() string { return e.Message }

// Plan 错误码。
const (
	CodePlanExpired     = "PLAN_EXPIRED"
	CodePlanInvalidated = "PLAN_INVALIDATED"
	CodePlanUsed        = "PLAN_USED"
	CodePlanMismatch    = "PLAN_MISMATCH"
)

// EvaluatePlan 判断 plan 在给定时刻是否仍可用。
func EvaluatePlan(now, expiresAt time.Time, invalidatedAt, usedAt *time.Time) PlanState {
	state := PlanState{
		Expired:     !now.Before(expiresAt),
		Invalidated: invalidatedAt != nil,
		Used:        usedAt != nil,
	}
	state.Usable = !state.Expired && !state.Invalidated && !state.Used
	return state
}

// VerifyPlan 在确认/部署前校验 plan，返回稳定错误码。
func VerifyPlan(now, expiresAt time.Time, invalidatedAt, usedAt *time.Time) error {
	state := EvaluatePlan(now, expiresAt, invalidatedAt, usedAt)
	switch {
	case state.Invalidated:
		return &PlanError{Code: CodePlanInvalidated, Message: "plan 已因字段变更失效，请重新确认"}
	case state.Used:
		return &PlanError{Code: CodePlanUsed, Message: "plan 已被使用，请重新确认生成新 plan"}
	case state.Expired:
		return &PlanError{Code: CodePlanExpired, Message: "plan 已过期，请重新确认"}
	}
	return nil
}
