-- SPDX-License-Identifier: Apache-2.0
-- 构建可靠性：项目级构建并发上限（0 表示不限制）与活动构建索引。

ALTER TABLE project ADD COLUMN IF NOT EXISTS max_concurrent_builds integer NOT NULL DEFAULT 0;

ALTER TABLE project DROP CONSTRAINT IF EXISTS project_max_concurrent_builds_check;
ALTER TABLE project ADD CONSTRAINT project_max_concurrent_builds_check
    CHECK (max_concurrent_builds BETWEEN 0 AND 20);

CREATE INDEX IF NOT EXISTS build_project_active_idx
    ON build (project_id, created_at)
    WHERE status IN ('QUEUED', 'BUILDING', 'PUSHING');
