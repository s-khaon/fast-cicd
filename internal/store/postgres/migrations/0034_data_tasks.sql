-- SPDX-License-Identifier: Apache-2.0
-- 阶段 5：数据任务编排与回滚（与工作负载发布解耦的一次性任务）。

CREATE TABLE IF NOT EXISTS project_data_task (
    id               uuid PRIMARY KEY,
    space_id         uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id       uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    name             text NOT NULL,
    description      text NOT NULL DEFAULT '',
    environment      text NOT NULL DEFAULT '',
    image            text NOT NULL DEFAULT '',
    secret_name      text NOT NULL DEFAULT '',
    command          text NOT NULL,
    rollback_command text NOT NULL DEFAULT '',
    timeout_seconds  integer NOT NULL DEFAULT 600 CHECK (timeout_seconds BETWEEN 30 AND 3600),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);
CREATE INDEX IF NOT EXISTS project_data_task_project_idx
    ON project_data_task (project_id, created_at);

CREATE TABLE IF NOT EXISTS data_task_run (
    id              uuid PRIMARY KEY,
    space_id        uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id      uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    task_id         uuid NOT NULL REFERENCES project_data_task (id) ON DELETE CASCADE,
    task_name       text NOT NULL DEFAULT '',
    kind            text NOT NULL DEFAULT 'FORWARD' CHECK (kind IN ('FORWARD', 'ROLLBACK')),
    rollback_of     uuid REFERENCES data_task_run (id) ON DELETE SET NULL,
    environment     text NOT NULL DEFAULT '',
    target_id       uuid NOT NULL REFERENCES k3s_target (id) ON DELETE CASCADE,
    namespace       text NOT NULL DEFAULT '',
    image           text NOT NULL DEFAULT '',
    secret_name     text NOT NULL DEFAULT '',
    command         text NOT NULL,
    timeout_seconds integer NOT NULL DEFAULT 600,
    status          text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED', 'RUNNING', 'SUCCEEDED', 'FAILED', 'TIMED_OUT')),
    job_name        text NOT NULL DEFAULT '',
    error_code      text NOT NULL DEFAULT '',
    error_detail    text NOT NULL DEFAULT '',
    log_text        text NOT NULL DEFAULT '',
    requested_by    uuid REFERENCES "user" (id) ON DELETE SET NULL,
    started_at      timestamptz,
    finished_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS data_task_run_project_idx
    ON data_task_run (project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS data_task_run_task_idx
    ON data_task_run (task_id, created_at DESC);
-- 同一数据任务同时只允许一个 QUEUED/RUNNING 执行中的 run。
CREATE UNIQUE INDEX IF NOT EXISTS data_task_run_active_uniq
    ON data_task_run (task_id)
    WHERE status IN ('QUEUED', 'RUNNING');

-- 系统角色权限同步：补齐 data_task 权限。
UPDATE role
SET permissions = permissions || '["data_task.read"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin', 'member', 'viewer')
  AND NOT permissions @> '["data_task.read"]'::jsonb;

UPDATE role
SET permissions = permissions || '["data_task.run"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin', 'member')
  AND NOT permissions @> '["data_task.run"]'::jsonb;

UPDATE role
SET permissions = permissions || '["data_task.manage"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin')
  AND NOT permissions @> '["data_task.manage"]'::jsonb;
