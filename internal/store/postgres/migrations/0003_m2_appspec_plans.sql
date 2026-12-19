-- SPDX-License-Identifier: Apache-2.0
-- M2：AI AppSpec 证据、确认闸门与不可变 DeployPlan。

ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS space_id uuid REFERENCES space (id) ON DELETE CASCADE;
UPDATE deployment_spec ds
SET space_id = p.space_id
FROM project p
WHERE ds.project_id = p.id AND ds.space_id IS NULL;
ALTER TABLE deployment_spec ALTER COLUMN space_id SET NOT NULL;

ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS revision integer NOT NULL DEFAULT 1;
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS app_spec_hash text NOT NULL DEFAULT '';
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS evidence_json jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS validation_json jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS ai_provider text NOT NULL DEFAULT 'mock';
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS ai_model text NOT NULL DEFAULT '';
ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS created_by uuid REFERENCES "user" (id) ON DELETE SET NULL;
CREATE UNIQUE INDEX IF NOT EXISTS deployment_spec_project_revision_uniq
    ON deployment_spec (project_id, revision);
CREATE INDEX IF NOT EXISTS deployment_spec_space_status_idx
    ON deployment_spec (space_id, status, created_at DESC);

ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS space_id uuid REFERENCES space (id) ON DELETE CASCADE;
UPDATE deploy_plan dp
SET space_id = ds.space_id
FROM deployment_spec ds
WHERE dp.spec_id = ds.id AND dp.space_id IS NULL;
ALTER TABLE deploy_plan ALTER COLUMN space_id SET NOT NULL;

ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS app_spec_hash text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS image_digest text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS manifest_hash text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS diff_yaml text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS ingress_host text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS invalidated_at timestamptz;
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS invalidated_reason text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS deploy_plan_space_idx
    ON deploy_plan (space_id, created_at DESC);
CREATE INDEX IF NOT EXISTS deploy_plan_target_host_idx
    ON deploy_plan (target_id, namespace, ingress_host);
