-- SPDX-License-Identifier: Apache-2.0
-- PR/MR 预览环境：项目级开关与 TTL，以及每个 PR/MR 的预览构建/部署与清理状态。
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_ttl_minutes integer NOT NULL DEFAULT 1440;

CREATE TABLE IF NOT EXISTS project_preview (
    id             uuid PRIMARY KEY,
    space_id       uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id     uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    provider       text NOT NULL DEFAULT '',
    pr_number      integer NOT NULL CHECK (pr_number > 0),
    title          text NOT NULL DEFAULT '',
    source_branch  text NOT NULL DEFAULT '',
    target_branch  text NOT NULL DEFAULT '',
    ref            text NOT NULL DEFAULT '',
    commit_sha     text NOT NULL DEFAULT '',
    status         text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','DEPLOYING','ACTIVE','FAILED','CLOSED','EXPIRED')),
    build_id       uuid REFERENCES build (id) ON DELETE SET NULL,
    deployment_id  uuid REFERENCES deployment (id) ON DELETE SET NULL,
    target_id      uuid REFERENCES k3s_target (id) ON DELETE SET NULL,
    environment    text NOT NULL DEFAULT '',
    namespace      text NOT NULL DEFAULT '',
    app_name       text NOT NULL DEFAULT '',
    host           text NOT NULL DEFAULT '',
    url            text NOT NULL DEFAULT '',
    error_code     text NOT NULL DEFAULT '',
    error_detail   text NOT NULL DEFAULT '',
    last_event_at  timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL,
    closed_at      timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, pr_number)
);
CREATE INDEX IF NOT EXISTS project_preview_project_idx
    ON project_preview (project_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS project_preview_expiry_idx
    ON project_preview (expires_at)
    WHERE status NOT IN ('CLOSED', 'EXPIRED');
CREATE INDEX IF NOT EXISTS project_preview_build_idx
    ON project_preview (build_id);
