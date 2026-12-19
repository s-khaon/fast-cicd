-- SPDX-License-Identifier: Apache-2.0
-- M1：项目接入、构建快照、构建日志、凭证用途与 Harbor 推送。

ALTER TABLE credential ADD COLUMN IF NOT EXISTS allowed_uses text[] NOT NULL DEFAULT '{}';
UPDATE credential
SET allowed_uses = CASE type
    WHEN 'git' THEN ARRAY['git_read']
    WHEN 'gitlab' THEN ARRAY['git_read']
    WHEN 'ssh' THEN ARRAY['ssh_read']
    WHEN 'registry' THEN ARRAY['registry_push']
    WHEN 'kubeconfig' THEN ARRAY['kube_deploy']
    WHEN 'sa_token' THEN ARRAY['kube_deploy']
    ELSE ARRAY[]::text[]
END
WHERE cardinality(allowed_uses) = 0;

ALTER TABLE credential DROP CONSTRAINT IF EXISTS credential_type_check;
ALTER TABLE credential ADD CONSTRAINT credential_type_check
    CHECK (type IN ('git', 'gitlab', 'ssh', 'kubeconfig', 'sa_token', 'registry', 'build_secret'));

ALTER TABLE project ADD COLUMN IF NOT EXISTS source_credential_id uuid REFERENCES credential (id);
ALTER TABLE project ADD COLUMN IF NOT EXISTS registry_credential_id uuid REFERENCES credential (id);
ALTER TABLE project ADD COLUMN IF NOT EXISTS image_repository text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS project_space_name_uniq ON project (space_id, name);

ALTER TABLE build ADD COLUMN IF NOT EXISTS ref text NOT NULL DEFAULT '';
ALTER TABLE build ADD COLUMN IF NOT EXISTS config_json jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE build ADD COLUMN IF NOT EXISTS build_args jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE build ADD COLUMN IF NOT EXISTS error_detail text NOT NULL DEFAULT '';
ALTER TABLE build ADD COLUMN IF NOT EXISTS started_at timestamptz;
ALTER TABLE build ADD COLUMN IF NOT EXISTS finished_at timestamptz;
ALTER TABLE build ADD COLUMN IF NOT EXISTS runner_id text NOT NULL DEFAULT '';
ALTER TABLE build ADD COLUMN IF NOT EXISTS lease_expires_at timestamptz;
ALTER TABLE build ADD COLUMN IF NOT EXISTS cancel_requested boolean NOT NULL DEFAULT false;
ALTER TABLE build ADD COLUMN IF NOT EXISTS snapshot_bytes bigint NOT NULL DEFAULT 0;

ALTER TABLE image_artifact ADD COLUMN IF NOT EXISTS tags text[] NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS build_log (
    id         bigserial PRIMARY KEY,
    build_id   uuid NOT NULL REFERENCES build (id) ON DELETE CASCADE,
    line       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS build_log_build_idx ON build_log (build_id, id);
