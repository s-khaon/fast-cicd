-- SPDX-License-Identifier: Apache-2.0
-- 审批闭环：环境级审批有效期（默认 1440 分钟）与审批请求过期时间；待审批超时后由控制面 scheduler 转为 EXPIRED。
ALTER TABLE project_environment ADD COLUMN IF NOT EXISTS approval_ttl_minutes integer NOT NULL DEFAULT 1440;

ALTER TABLE environment_approval ADD COLUMN IF NOT EXISTS expires_at timestamptz;
UPDATE environment_approval
SET expires_at = COALESCE(created_at + interval '24 hours', now() + interval '24 hours')
WHERE expires_at IS NULL;
ALTER TABLE environment_approval ALTER COLUMN expires_at SET NOT NULL;

ALTER TABLE environment_approval DROP CONSTRAINT IF EXISTS environment_approval_status_check;
ALTER TABLE environment_approval ADD CONSTRAINT environment_approval_status_check
    CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED', 'CANCELED', 'EXPIRED'));
CREATE INDEX IF NOT EXISTS environment_approval_pending_expiry_idx
    ON environment_approval (expires_at)
    WHERE status = 'PENDING';
