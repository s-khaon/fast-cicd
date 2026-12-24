-- SPDX-License-Identifier: Apache-2.0
-- 账号安全：记录密码最近修改时间，用于使修改前签发的无状态会话 Cookie 失效。
ALTER TABLE "user" ADD COLUMN IF NOT EXISTS password_changed_at timestamptz;
