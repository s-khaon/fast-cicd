-- SPDX-License-Identifier: Apache-2.0
-- fast-cicd M0 初始 schema（方案第 5.1 节 14 张表 + 第 2.1 节 state_transition）。
-- 说明：user 为 PostgreSQL 关键字，统一使用双引号。

CREATE TABLE IF NOT EXISTS "user" (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text NOT NULL UNIQUE CHECK (email = lower(email)),
    password_hash text NOT NULL,
    display_name  text NOT NULL,
    status        text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'DISABLED')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS space (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type          text NOT NULL CHECK (type IN ('personal', 'team')),
    name          text NOT NULL,
    slug          text NOT NULL UNIQUE,
    owner_user_id uuid NOT NULL REFERENCES "user" (id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS membership (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id   uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES "user" (id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('owner', 'member', 'viewer')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (space_id, user_id)
);

CREATE TABLE IF NOT EXISTS credential (
    id            uuid PRIMARY KEY,
    space_id      uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES "user" (id),
    visibility    text NOT NULL DEFAULT 'space' CHECK (visibility IN ('space', 'private')),
    type          text NOT NULL CHECK (type IN ('git', 'gitlab', 'ssh', 'kubeconfig', 'sa_token', 'registry')),
    payload_enc   text NOT NULL,
    fingerprint   text NOT NULL,
    revoked_at    timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS credential_space_idx ON credential (space_id);

CREATE TABLE IF NOT EXISTS k3s_target (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id       uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    name           text NOT NULL,
    api_server     text NOT NULL,
    credential_id  uuid NOT NULL REFERENCES credential (id),
    namespace      text NOT NULL,
    ingress_class  text NOT NULL DEFAULT 'traefik',
    base_domain    text NOT NULL DEFAULT '',
    status         text NOT NULL DEFAULT 'UNVERIFIED' CHECK (status IN ('UNVERIFIED', 'VERIFIED', 'DEGRADED')),
    quota_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb,
    last_probed_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (space_id, name)
);
CREATE INDEX IF NOT EXISTS k3s_target_space_idx ON k3s_target (space_id);

CREATE TABLE IF NOT EXISTS project (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id        uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    name            text NOT NULL,
    source_kind     text NOT NULL CHECK (source_kind IN ('github', 'gitlab', 'ssh_path')),
    repo_ref        text NOT NULL DEFAULT '',
    dockerfile_path text NOT NULL DEFAULT 'Dockerfile',
    target_id       uuid REFERENCES k3s_target (id) ON DELETE SET NULL,
    status          text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'READY', 'DISABLED')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS project_space_idx ON project (space_id);

CREATE TABLE IF NOT EXISTS source_connection (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id        uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    kind              text NOT NULL CHECK (kind IN ('github', 'gitlab', 'ssh_path')),
    endpoint          text NOT NULL DEFAULT '',
    path              text NOT NULL DEFAULT '',
    default_branch    text NOT NULL DEFAULT 'main',
    last_validated_at timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS source_connection_project_idx ON source_connection (project_id);

CREATE TABLE IF NOT EXISTS build (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id        uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id      uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    commit_sha      text NOT NULL,
    snapshot_hash   text NOT NULL,
    idempotency_key text NOT NULL UNIQUE,
    status          text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED', 'BUILDING', 'PUSHING', 'SUCCEEDED', 'FAILED', 'TIMEOUT')),
    error_code      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS build_project_idx ON build (project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS image_artifact (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    build_id   uuid NOT NULL REFERENCES build (id) ON DELETE CASCADE,
    registry   text NOT NULL,
    repository text NOT NULL,
    tag        text NOT NULL,
    digest     text NOT NULL,
    size       bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS image_artifact_build_idx ON image_artifact (build_id);

CREATE TABLE IF NOT EXISTS deployment_spec (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id        uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    image_artifact_id uuid NOT NULL REFERENCES image_artifact (id),
    app_spec_json     jsonb NOT NULL,
    status            text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'NEEDS_INPUT', 'PENDING_CONFIRM', 'CONFIRMED', 'SUPERSEDED')),
    evidence_hash     text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deployment_spec_project_idx ON deployment_spec (project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS deploy_plan (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    spec_id       uuid NOT NULL REFERENCES deployment_spec (id) ON DELETE CASCADE,
    plan_hash     text NOT NULL UNIQUE,
    target_id     uuid NOT NULL REFERENCES k3s_target (id),
    namespace     text NOT NULL,
    manifest_yaml text NOT NULL,
    expires_at    timestamptz NOT NULL,
    used_at       timestamptz,
    confirmed_by  uuid NOT NULL REFERENCES "user" (id),
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deploy_plan_spec_idx ON deploy_plan (spec_id);

CREATE TABLE IF NOT EXISTS deployment (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id      uuid NOT NULL REFERENCES deploy_plan (id),
    target_id    uuid NOT NULL REFERENCES k3s_target (id),
    namespace    text NOT NULL,
    revision     integer NOT NULL,
    image_digest text NOT NULL,
    status       text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED', 'DEPLOYING', 'SUCCEEDED', 'FAILED', 'ROLLED_BACK')),
    health_result jsonb NOT NULL DEFAULT '{}'::jsonb,
    log_ref      text NOT NULL DEFAULT '',
    rollback_of  uuid REFERENCES deployment (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deployment_target_idx ON deployment (target_id, namespace, created_at DESC);

CREATE TABLE IF NOT EXISTS audit_event (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id      uuid REFERENCES space (id) ON DELETE SET NULL,
    actor_id      uuid REFERENCES "user" (id) ON DELETE SET NULL,
    action        text NOT NULL,
    resource_type text NOT NULL,
    resource_id   text NOT NULL DEFAULT '',
    result        text NOT NULL CHECK (result IN ('SUCCESS', 'FAILURE', 'DENIED')),
    request_id    text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS audit_event_space_idx ON audit_event (space_id, created_at DESC);

CREATE TABLE IF NOT EXISTS proxy_config (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id        uuid REFERENCES space (id) ON DELETE CASCADE,
    scope           text NOT NULL CHECK (scope IN ('global', 'space')),
    http_proxy_enc  text NOT NULL DEFAULT '',
    no_proxy        text NOT NULL DEFAULT '',
    mirrors_json    jsonb NOT NULL DEFAULT '{}'::jsonb,
    fail_mode       text NOT NULL DEFAULT 'closed' CHECK (fail_mode IN ('closed', 'open')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((scope = 'global' AND space_id IS NULL) OR (scope = 'space' AND space_id IS NOT NULL))
);

-- 方案 2.1：所有状态迁移必须留痕，禁止原地改字段。
CREATE TABLE IF NOT EXISTS state_transition (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id      uuid REFERENCES space (id) ON DELETE CASCADE,
    resource_type text NOT NULL,
    resource_id   uuid NOT NULL,
    from_state    text NOT NULL,
    to_state      text NOT NULL,
    actor_id      uuid REFERENCES "user" (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS state_transition_resource_idx ON state_transition (resource_type, resource_id, created_at DESC);

-- updated_at 自动维护。
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['user', 'space', 'credential', 'k3s_target', 'project',
                             'source_connection', 'build', 'deployment_spec', 'deployment', 'proxy_config']
    LOOP
        EXECUTE format('DROP TRIGGER IF EXISTS trg_%s_updated_at ON %I', t, t);
        EXECUTE format('CREATE TRIGGER trg_%s_updated_at BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION set_updated_at()', t, t);
    END LOOP;
END;
$$;

-- 审计表 append-only。
CREATE OR REPLACE FUNCTION audit_event_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'audit_event is append-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_event_immutable ON audit_event;
CREATE TRIGGER trg_audit_event_immutable
    BEFORE UPDATE OR DELETE ON audit_event
    FOR EACH ROW EXECUTE FUNCTION audit_event_immutable();
