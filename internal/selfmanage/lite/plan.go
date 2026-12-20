// SPDX-License-Identifier: Apache-2.0

// Package lite 实现 P1-lite 平台镜像自升级：只替换 migrate 与 control-plane 两个 image。
// Helm 继续拥有 Deployment 的其他字段；本包不读写 Secret，也不使用 SSA。
package lite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// ScopeImageOnly 与数据库 system_upgrade.scope 一致。
	ScopeImageOnly = "image_only"

	// Deployment 注解：旧 image、已应用计划、升级锁。
	AnnotationPreviousImages = "fast-cicd.io/lite-previous-images"
	AnnotationAppliedPlan    = "fast-cicd.io/lite-applied-plan"
	AnnotationUpgradeLock    = "fast-cicd.io/lite-upgrade-lock"
	AnnotationLockUntil      = "fast-cicd.io/lite-upgrade-lock-until"

	// Job 注解与标签。
	AnnotationUpgradeID = "fast-cicd.io/upgrade-id"
	AnnotationPlanHash  = "fast-cicd.io/plan-hash"
	JobComponentLabel   = "app.kubernetes.io/component"
	JobComponentValue   = "self-image-upgrader"

	// Job 名固定前缀；后缀取 plan_hash 前 12 位，重复创建天然幂等。
	JobNamePrefix = "fast-cicd-image-upgrade-"

	minTimeout = 5 * time.Minute
	maxTimeout = 45 * time.Minute
)

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// 稳定错误码（API、UI、Job 退出码共用）。
const (
	ErrInvalidImage          = "INVALID_IMAGE"
	ErrCrossRepository       = "CROSS_REPOSITORY"
	ErrImageUnchanged        = "IMAGE_UNCHANGED"
	ErrPlanHashMismatch      = "PLAN_HASH_MISMATCH"
	ErrPlanExpired           = "PLAN_EXPIRED"
	ErrPlanUsed              = "PLAN_USED"
	ErrConfirmTextInvalid    = "CONFIRM_TEXT_INVALID"
	ErrMigrationAckRequired  = "MIGRATION_ACK_REQUIRED"
	ErrUpgradeInProgress     = "UPGRADE_IN_PROGRESS"
	ErrUpgradeDisabled       = "SELF_UPGRADE_DISABLED"
	ErrUpgradeUnavailable    = "SELF_UPGRADE_UNAVAILABLE"
	ErrNotPlatformAdmin      = "FORBIDDEN"
	ErrPreconditionChanged   = "PRECONDITION_CHANGED"
	ErrMigrationFailed       = "MIGRATION_FAILED"
	ErrImagePullFailed       = "IMAGE_PULL_FAILED"
	ErrRolloutTimeout        = "ROLLOUT_TIMEOUT"
	ErrReadyzFailed          = "READYZ_FAILED"
	ErrRollbackFailed        = "ROLLBACK_FAILED"
	ErrRollbackRequired      = "ROLLBACK_REQUIRED"
	ErrJobNotFound           = "JOB_NOT_FOUND"
	ErrJobCreateFailed       = "JOB_CREATE_FAILED"
	ErrDeploymentUnavailable = "DEPLOYMENT_UNAVAILABLE"
)

// Plan 是一次“只换镜像”的完整计划，同时写入 DB 与 Job 环境变量。
type Plan struct {
	UpgradeID  uuid.UUID `json:"upgrade_id"`
	Namespace  string    `json:"namespace"`
	Deployment string    `json:"deployment"`
	FromImage  string    `json:"from_image"`
	ToImage    string    `json:"to_image"`
	FromDigest string    `json:"from_digest"`
	ToDigest   string    `json:"to_digest"`
	PlanHash   string    `json:"plan_hash"`
	Timeout    string    `json:"timeout"`
	ReadyZURL  string    `json:"readyz_url,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// NewPlan 校验目标镜像并生成确定性 plan hash（包含 upgrade id，避免重复计划冲突）。
func NewPlan(id uuid.UUID, namespace, deployment, fromImage, toImage, repository, readyzURL string, createdAt time.Time, timeout time.Duration) (Plan, error) {
	if id == uuid.Nil {
		return Plan{}, errors.New("upgrade id 不能为空")
	}
	fromRepo, fromTag, fromIsDigest, err := SplitImage(fromImage)
	if err != nil {
		return Plan{}, fmt.Errorf("当前镜像非法: %s", err)
	}
	toRepo, toTag, toIsDigest, err := SplitImage(toImage)
	if err != nil {
		return Plan{}, err
	}
	if !toIsDigest {
		return Plan{}, fmt.Errorf("%s: 只接受 repo@sha256:<64hex>，拒绝裸 tag", ErrInvalidImage)
	}
	if strings.TrimSpace(fromRepo) != strings.TrimSpace(toRepo) {
		return Plan{}, fmt.Errorf("%s: 目标仓库必须与当前镜像同源", ErrCrossRepository)
	}
	if repository != "" && toRepo != strings.TrimSpace(repository) {
		return Plan{}, fmt.Errorf("%s: 目标仓库必须是配置的 %s", ErrCrossRepository, repository)
	}
	if fromImage == toImage {
		return Plan{}, fmt.Errorf("%s: 目标镜像与当前一致", ErrImageUnchanged)
	}
	if timeout < minTimeout || timeout > maxTimeout {
		return Plan{}, fmt.Errorf("timeout 必须在 %s 到 %s 之间", minTimeout, maxTimeout)
	}
	plan := Plan{
		UpgradeID:  id,
		Namespace:  namespace,
		Deployment: deployment,
		FromImage:  fromImage,
		ToImage:    toImage,
		FromDigest: "",
		ToDigest:   toTag,
		Timeout:    timeout.String(),
		ReadyZURL:  strings.TrimSpace(readyzURL),
		CreatedAt:  createdAt.UTC().Truncate(time.Microsecond),
	}
	if fromIsDigest {
		plan.FromDigest = fromTag
	}
	plan.PlanHash = plan.computeHash()
	return plan, nil
}

// SplitImage 拆分 repository 与 tag/digest。digest 必须是 sha256:<64hex>。
func SplitImage(ref string) (repo, tagOrDigest string, isDigest bool, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", false, fmt.Errorf("%s: 镜像不能为空", ErrInvalidImage)
	}
	if strings.ContainsAny(ref, " \t\r\n") || strings.Contains(ref, "://") {
		return "", "", false, fmt.Errorf("%s: 镜像不能包含空白或 scheme", ErrInvalidImage)
	}
	if idx := strings.LastIndex(ref, "@"); idx >= 0 {
		repo = ref[:idx]
		tagOrDigest = ref[idx+1:]
		if !digestPattern.MatchString(tagOrDigest) {
			return "", "", false, fmt.Errorf("%s: digest 必须是 sha256:<64hex>", ErrInvalidImage)
		}
		isDigest = true
	} else {
		repo = ref
		slash := strings.LastIndex(ref, "/")
		colon := strings.LastIndex(ref, ":")
		if colon > slash {
			repo = ref[:colon]
			tagOrDigest = ref[colon+1:]
		}
		if tagOrDigest == "" {
			return "", "", false, fmt.Errorf("%s: 镜像缺少 tag 或 digest", ErrInvalidImage)
		}
	}
	if repo == "" || strings.HasSuffix(repo, "/") {
		return "", "", false, fmt.Errorf("%s: 镜像仓库非法", ErrInvalidImage)
	}
	return repo, tagOrDigest, isDigest, nil
}

// ComputeHash 由计划字段派生；UpgradeID 是唯一噪声，保证同一 from→to 可重复规划。
func (p Plan) ComputeHash() string { return p.computeHash() }

func (p Plan) computeHash() string {
	preimage := strings.Join([]string{
		"fast-cicd-self-lite-v1",
		p.UpgradeID.String(),
		p.Namespace,
		p.Deployment,
		p.FromImage,
		p.ToImage,
		p.FromDigest,
		p.ToDigest,
		p.ReadyZURL,
		strconv.FormatInt(p.CreatedAt.UnixMicro(), 10),
	}, "|")
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:])
}

// Validate 校验 Job 内反序列化后的计划未被篡改。
func (p Plan) Validate() error {
	if p.UpgradeID == uuid.Nil {
		return fmt.Errorf("%s: upgrade id 不能为空", ErrPlanHashMismatch)
	}
	if p.Namespace == "" || p.Deployment == "" {
		return fmt.Errorf("%s: namespace/deployment 不能为空", ErrPlanHashMismatch)
	}
	if _, _, isDigest, err := SplitImage(p.ToImage); err != nil || !isDigest {
		return fmt.Errorf("%s: to_image 必须是 digest", ErrInvalidImage)
	}
	if p.FromDigest != "" && !digestPattern.MatchString(p.FromDigest) {
		return fmt.Errorf("%s: from_digest 非法", ErrInvalidImage)
	}
	if p.PlanHash == "" || p.PlanHash != p.computeHash() {
		return fmt.Errorf("%s: plan_hash 与计划内容不一致", ErrPlanHashMismatch)
	}
	if p.TimeoutDuration() < minTimeout || p.TimeoutDuration() > maxTimeout {
		return fmt.Errorf("%s: timeout 非法", ErrPlanHashMismatch)
	}
	return nil
}

// TimeoutDuration 解析计划中的超时；非法时返回默认值。
func (p Plan) TimeoutDuration() time.Duration {
	d, err := time.ParseDuration(p.Timeout)
	if err != nil {
		return 0
	}
	return d
}

// Marshal 序列化为 Job 环境变量值。
func (p Plan) Marshal() ([]byte, error) {
	return json.Marshal(p)
}

// ParsePlan 从 Job 环境变量解析计划，拒绝未知字段。
func ParsePlan(raw string) (Plan, error) {
	var p Plan
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("%s: 计划 JSON 非法: %v", ErrPlanHashMismatch, err)
	}
	return p, nil
}

// JobName 返回确定性 Job 名；plan_hash 为 64 位十六进制。
func JobName(planHash string) string {
	hash := strings.TrimPrefix(planHash, "sha256:")
	if len(hash) > 12 {
		hash = hash[:12]
	}
	return JobNamePrefix + hash
}

// IsDigest 判断字符串是否为合法 digest。
func IsDigest(value string) bool { return digestPattern.MatchString(value) }
