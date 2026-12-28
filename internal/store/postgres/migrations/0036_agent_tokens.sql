-- SPDX-License-Identifier: Apache-2.0
-- Agent Token、幂等键存储与审计/审批字段扩展。

ALTER TABLE environment_approval ADD COLUMN IF NOT EXISTS requested_by_token_id uuid;

CREATE TABLE IF NOT EXISTS agent_tokens (
    id                uuid PRIMARY KEY,
    space_id          uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    name              text NOT NULL,
    token_prefix      text NOT NULL,
    secret_hash       text NOT NULL,
    role_id           uuid NOT NULL REFERENCES role (id) ON DELETE RESTRICT,
    scopes            jsonb NOT NULL DEFAULT '[]'::jsonb,
    project_ids       jsonb NOT NULL DEFAULT '[]'::jsonb,
    environment_names jsonb NOT NULL DEFAULT '[]'::jsonb,
    expires_at        timestamptz,
    revoked_at        timestamptz,
    last_used_at      timestamptz,
    created_by        uuid NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_tokens_space_idx ON agent_tokens (space_id, created_at DESC);

CREATE TABLE IF NOT EXISTS agent_idempotency (
    token_id              uuid NOT NULL REFERENCES agent_tokens (id) ON DELETE CASCADE,
    method                text NOT NULL,
    path                  text NOT NULL,
    idempotency_key       text NOT NULL,
    request_hash          text NOT NULL,
    state                 text NOT NULL DEFAULT 'IN_PROGRESS' CHECK (state IN ('IN_PROGRESS', 'COMPLETED')),
    response_status       integer,
    response_content_type text NOT NULL DEFAULT '',
    response_body         bytea,
    created_at            timestamptz NOT NULL DEFAULT now(),
    expires_at            timestamptz NOT NULL,
    PRIMARY KEY (token_id, method, path, idempotency_key)
);

ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS actor_type text NOT NULL DEFAULT 'user';
ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS token_id uuid;
ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS token_name text NOT NULL DEFAULT '';
ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS operation_id text NOT NULL DEFAULT '';
ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS idempotency_key text NOT NULL DEFAULT '';
ALTER TABLE audit_event ADD COLUMN IF NOT EXISTS replayed boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS audit_event_token_idx ON audit_event (token_id, created_at DESC) WHERE token_id IS NOT NULL;

UPDATE role
SET permissions = permissions || '["agent_token.read","agent_token.manage"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name = 'owner'
  AND NOT (permissions @> '["agent_token.read","agent_token.manage"]'::jsonb);
