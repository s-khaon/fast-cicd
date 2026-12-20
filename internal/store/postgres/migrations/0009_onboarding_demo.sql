-- SPDX-License-Identifier: Apache-2.0
-- v3 引导层：引导跳过/完成状态 + 内置示例项目来源。

-- 引导进度本身由凭证、项目、构建、部署数据推导；这里只记录用户显式跳过或完成。
CREATE TABLE IF NOT EXISTS onboarding_state (
    space_id     uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES "user" (id) ON DELETE CASCADE,
    skipped_at   timestamptz,
    completed_at timestamptz,
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (space_id, user_id)
);

-- 示例项目使用内嵌只读源码，不需要源码凭证。
ALTER TABLE credential ADD COLUMN IF NOT EXISTS base_url text NOT NULL DEFAULT '';

ALTER TABLE project DROP CONSTRAINT IF EXISTS project_source_kind_check;
ALTER TABLE project ADD CONSTRAINT project_source_kind_check
    CHECK (source_kind IN ('github', 'gitlab', 'ssh_path', 'demo'));

ALTER TABLE source_connection DROP CONSTRAINT IF EXISTS source_connection_kind_check;
ALTER TABLE source_connection ADD CONSTRAINT source_connection_kind_check
    CHECK (kind IN ('github', 'gitlab', 'ssh_path', 'demo'));

-- 源码凭证可为空只对 demo 生效；其他来源仍由 API 校验必须绑定凭证。
ALTER TABLE project ALTER COLUMN source_credential_id DROP NOT NULL;

DROP TRIGGER IF EXISTS trg_onboarding_state_updated_at ON onboarding_state;
CREATE TRIGGER trg_onboarding_state_updated_at
    BEFORE UPDATE ON onboarding_state
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
