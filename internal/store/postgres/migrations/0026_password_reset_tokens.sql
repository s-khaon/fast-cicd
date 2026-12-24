-- SPDX-License-Identifier: Apache-2.0
-- 自助找回密码：一次性重置令牌（数据库只保存 token 哈希与到期时间）。
CREATE TABLE IF NOT EXISTS password_reset_token (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES "user" (id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS password_reset_token_user_idx
    ON password_reset_token (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS password_reset_token_expiry_idx
    ON password_reset_token (expires_at)
    WHERE used_at IS NULL;
