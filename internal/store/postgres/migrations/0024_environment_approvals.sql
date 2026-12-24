-- SPDX-License-Identifier: Apache-2.0
-- 环境级审批：approval_required 默认关闭；开启后进入该环境的部署/晋级需要 approval_count 个不同审批人同意，
-- 发起人不能审批自己的请求。审批通过后才创建并执行新的 Deployment。
ALTER TABLE project_environment ADD COLUMN IF NOT EXISTS approval_required boolean NOT NULL DEFAULT false;
ALTER TABLE project_environment ADD COLUMN IF NOT EXISTS approval_count integer NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS environment_approval (
    id                  uuid PRIMARY KEY,
    space_id            uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id          uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    source_deployment_id uuid REFERENCES deployment (id) ON DELETE SET NULL,
    from_environment    text NOT NULL DEFAULT '',
    target_environment  text NOT NULL,
    target_id           uuid NOT NULL REFERENCES k3s_target (id) ON DELETE RESTRICT,
    spec_id             uuid NOT NULL REFERENCES deployment_spec (id) ON DELETE CASCADE,
    image_digest        text NOT NULL,
    required_approvals  integer NOT NULL DEFAULT 1,
    status              text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED', 'CANCELED')),
    requested_by        uuid REFERENCES "user" (id) ON DELETE SET NULL,
    decision_note       text NOT NULL DEFAULT '',
    deployment_id       uuid REFERENCES deployment (id) ON DELETE SET NULL,
    execution_error     text NOT NULL DEFAULT '',
    decided_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS environment_approval_project_idx
    ON environment_approval (project_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS environment_approval_project_status_idx
    ON environment_approval (space_id, project_id, status);
CREATE UNIQUE INDEX IF NOT EXISTS environment_approval_pending_uniq
    ON environment_approval (spec_id, target_environment)
    WHERE status = 'PENDING';

CREATE TABLE IF NOT EXISTS environment_approval_vote (
    approval_id              uuid NOT NULL REFERENCES environment_approval (id) ON DELETE CASCADE,
    user_id                  uuid NOT NULL REFERENCES "user" (id) ON DELETE CASCADE,
    approver_email           text NOT NULL DEFAULT '',
    approver_display_name    text NOT NULL DEFAULT '',
    decision                 text NOT NULL CHECK (decision IN ('APPROVE', 'REJECT')),
    comment                  text NOT NULL DEFAULT '',
    created_at               timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (approval_id, user_id)
);
CREATE INDEX IF NOT EXISTS environment_approval_vote_approval_idx
    ON environment_approval_vote (approval_id, created_at);

UPDATE role
SET permissions = permissions || '["deployment.approve"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin')
  AND NOT permissions @> '["deployment.approve"]'::jsonb;
