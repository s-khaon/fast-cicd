-- SPDX-License-Identifier: Apache-2.0
-- M3：K3s 部署执行、revision 记录、部署时间线与回滚。

ALTER TABLE deployment ADD COLUMN IF NOT EXISTS space_id uuid REFERENCES space (id) ON DELETE CASCADE;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS project_id uuid REFERENCES project (id) ON DELETE CASCADE;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS spec_id uuid REFERENCES deployment_spec (id);
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS plan_hash text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS app_name text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS error_code text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS error_detail text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS app_spec_json jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS manifest_yaml text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS started_at timestamptz;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS finished_at timestamptz;

UPDATE deployment d
SET space_id = ds.space_id,
    project_id = ds.project_id,
    spec_id = dp.spec_id,
    plan_hash = dp.plan_hash,
    app_name = COALESCE(NULLIF(d.app_name, ''), 'app'),
    manifest_yaml = COALESCE(NULLIF(d.manifest_yaml, ''), dp.manifest_yaml)
FROM deploy_plan dp
JOIN deployment_spec ds ON ds.id = dp.spec_id
WHERE d.plan_id = dp.id AND d.space_id IS NULL;

ALTER TABLE deployment ALTER COLUMN space_id SET NOT NULL;
ALTER TABLE deployment ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE deployment ALTER COLUMN spec_id SET NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS deployment_app_revision_uniq
    ON deployment (target_id, namespace, app_name, revision);
CREATE INDEX IF NOT EXISTS deployment_project_idx
    ON deployment (project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS deployment_event (
    id            bigserial PRIMARY KEY,
    deployment_id uuid NOT NULL REFERENCES deployment (id) ON DELETE CASCADE,
    phase         text NOT NULL,
    message       text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deployment_event_deployment_idx
    ON deployment_event (deployment_id, id);
