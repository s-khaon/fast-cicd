-- SPDX-License-Identifier: Apache-2.0
-- 构建成功后自动发布：项目级开关 + ref 白名单（空表示全部），
-- 部署记录 trigger_build_id 与 auto_deploy_attempt 用于追溯与站内提醒。
ALTER TABLE project ADD COLUMN IF NOT EXISTS auto_deploy_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS auto_deploy_refs text[] NOT NULL DEFAULT '{}';

ALTER TABLE deployment ADD COLUMN IF NOT EXISTS trigger_build_id uuid REFERENCES build (id) ON DELETE SET NULL;

CREATE TABLE IF NOT EXISTS auto_deploy_attempt (
    id            uuid PRIMARY KEY,
    space_id      uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id    uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    build_id      uuid NOT NULL UNIQUE REFERENCES build (id) ON DELETE CASCADE,
    ref           text NOT NULL DEFAULT '',
    status        text NOT NULL,
    reason_code   text NOT NULL DEFAULT '',
    reason        text NOT NULL DEFAULT '',
    deployment_id uuid REFERENCES deployment (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS auto_deploy_attempt_project_idx
    ON auto_deploy_attempt (project_id, created_at DESC);
