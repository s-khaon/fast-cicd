-- SPDX-License-Identifier: Apache-2.0
-- 多副本共享限流与登录失败锁定：固定窗口计数 + 登录失败/锁定状态。
CREATE TABLE IF NOT EXISTS rate_limit_bucket (
    key          text PRIMARY KEY,
    window_start timestamptz NOT NULL,
    count        integer NOT NULL DEFAULT 0,
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS rate_limit_bucket_updated_idx
    ON rate_limit_bucket (updated_at);

CREATE TABLE IF NOT EXISTS login_attempt (
    key          text PRIMARY KEY,
    window_start timestamptz NOT NULL,
    failures     integer NOT NULL DEFAULT 0,
    locked_until timestamptz,
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS login_attempt_updated_idx
    ON login_attempt (updated_at);
