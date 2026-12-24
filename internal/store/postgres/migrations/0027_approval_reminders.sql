-- SPDX-License-Identifier: Apache-2.0
-- 审批催办与过期前提醒：记录人工催办时间/次数，以及自动过期前提醒的领取标记。
ALTER TABLE environment_approval ADD COLUMN IF NOT EXISTS last_reminded_at timestamptz;
ALTER TABLE environment_approval ADD COLUMN IF NOT EXISTS reminder_count integer NOT NULL DEFAULT 0;
ALTER TABLE environment_approval ADD COLUMN IF NOT EXISTS expiry_reminded_at timestamptz;

CREATE INDEX IF NOT EXISTS environment_approval_expiry_reminder_idx
    ON environment_approval (expires_at)
    WHERE status = 'PENDING' AND expiry_reminded_at IS NULL;
