-- SPDX-License-Identifier: Apache-2.0
-- 自动发布规则：按分支/Tag 模式匹配并选择部署环境；同时记录构建 ref 类型以便区分同名分支与 Tag。
ALTER TABLE build ADD COLUMN IF NOT EXISTS ref_kind text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS project_auto_deploy_rule (
    id          uuid PRIMARY KEY,
    space_id    uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    name        text NOT NULL DEFAULT '',
    ref_kind    text NOT NULL DEFAULT 'any' CHECK (ref_kind IN ('any', 'branch', 'tag')),
    match_mode  text NOT NULL DEFAULT 'glob' CHECK (match_mode IN ('glob', 'exact', 'regex')),
    pattern     text NOT NULL,
    environment text NOT NULL DEFAULT '',
    priority    integer NOT NULL DEFAULT 100,
    enabled     boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS project_auto_deploy_rule_project_idx
    ON project_auto_deploy_rule (project_id, priority ASC, created_at ASC);
