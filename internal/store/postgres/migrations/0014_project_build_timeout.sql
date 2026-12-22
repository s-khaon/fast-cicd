-- SPDX-License-Identifier: Apache-2.0
-- 项目级构建超时：为空时回退全局 runtime.build_timeout。
ALTER TABLE project ADD COLUMN IF NOT EXISTS build_timeout_seconds integer;
