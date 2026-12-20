-- SPDX-License-Identifier: Apache-2.0
-- P1-lite：平台镜像自升级。只记录计划/确认/结果；Job 不写数据库。

ALTER TABLE "user" ADD COLUMN IF NOT EXISTS is_platform_admin boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS system_upgrade (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    scope           text NOT NULL DEFAULT 'image_only'
                    CHECK (scope IN ('image_only', 'full')),
    namespace       text NOT NULL,
    deployment_name text NOT NULL,
    from_image      text NOT NULL,
    to_image        text NOT NULL,
    from_digest     text NOT NULL DEFAULT '',
    to_digest       text NOT NULL CHECK (to_digest ~ '^sha256:[a-f0-9]{64}$'),
    plan_hash       text NOT NULL UNIQUE,
    status          text NOT NULL DEFAULT 'PENDING_CONFIRM'
                    CHECK (status IN ('PENDING_CONFIRM','SUPERSEDED','APPROVED','RUNNING',
                                      'SUCCEEDED','FAILED_PREFLIGHT','FAILED_ROLLED_BACK',
                                      'FAILED_ROLLBACK_REQUIRED','ABORTED','STALE')),
    phase           text NOT NULL DEFAULT '',
    job_name        text NOT NULL DEFAULT '',
    backup_ref      text NOT NULL DEFAULT '',
    migration_ack   boolean NOT NULL DEFAULT false,
    error_code      text NOT NULL DEFAULT '',
    error_detail    text NOT NULL DEFAULT '',
    rollback_of     uuid REFERENCES system_upgrade (id),
    requested_by    uuid REFERENCES "user" (id),
    approved_by     uuid REFERENCES "user" (id),
    expires_at      timestamptz NOT NULL,
    used_at         timestamptz,
    started_at      timestamptz,
    finished_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS system_upgrade_created_idx
    ON system_upgrade (created_at DESC);

-- 同一 Deployment 同时只允许一个 APPROVED/RUNNING 升级（并发 confirm 的数据库兜底）。
CREATE UNIQUE INDEX IF NOT EXISTS system_upgrade_active_uniq
    ON system_upgrade (namespace, deployment_name)
    WHERE status IN ('APPROVED', 'RUNNING');

DROP TRIGGER IF EXISTS trg_system_upgrade_updated_at ON system_upgrade;
CREATE TRIGGER trg_system_upgrade_updated_at
    BEFORE UPDATE ON system_upgrade
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
