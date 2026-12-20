-- SPDX-License-Identifier: Apache-2.0
-- 空间成员邀请：只保存 token 的 SHA-256 哈希，单次使用、可撤销、可重发。
-- 空间隔离沿用现有模式：所有查询由应用层带 space_id 过滤，不启用 RLS。

CREATE TABLE IF NOT EXISTS invitation (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id     uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    email        text NOT NULL CHECK (email = lower(email)),
    role         text NOT NULL CHECK (role IN ('member', 'viewer')),
    token_hash   text NOT NULL UNIQUE,
    invited_by   uuid NOT NULL REFERENCES "user" (id),
    expires_at   timestamptz NOT NULL,
    accepted_at  timestamptz,
    revoked_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_sent_at timestamptz NOT NULL DEFAULT now(),
    CHECK (accepted_at IS NULL OR revoked_at IS NULL)
);

CREATE INDEX IF NOT EXISTS invitation_space_idx
    ON invitation (space_id, created_at DESC);
CREATE INDEX IF NOT EXISTS invitation_email_idx
    ON invitation (space_id, email);

-- 同一空间同一邮箱只允许一个未接受、未撤销的邀请；过期后走 resend 换新 token。
CREATE UNIQUE INDEX IF NOT EXISTS invitation_pending_uniq
    ON invitation (space_id, email)
    WHERE accepted_at IS NULL AND revoked_at IS NULL;
