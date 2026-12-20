-- SPDX-License-Identifier: Apache-2.0
-- 0010：完整 RBAC。系统角色为全局种子（space_id 为空），自定义角色按空间隔离。
-- 旧 role 文本字段保留，role_id 为权威来源；回滚旧版本仍可读取 role 文本。

CREATE TABLE IF NOT EXISTS role (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id    uuid REFERENCES space (id) ON DELETE CASCADE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    permissions jsonb NOT NULL DEFAULT '[]'::jsonb,
    is_system   boolean NOT NULL DEFAULT false,
    created_by  uuid REFERENCES "user" (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (is_system = false OR space_id IS NULL),
    CHECK (is_system = true OR space_id IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS role_system_name_uniq ON role (name) WHERE space_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS role_space_name_uniq ON role (space_id, name) WHERE space_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS role_space_idx ON role (space_id);

INSERT INTO role (space_id, name, description, permissions, is_system)
VALUES
    (NULL, 'owner', '空间所有者：全部权限，唯一且不可邀请', '["audit.read","build.cancel","build.read","build.trigger","credential.create_private","credential.create_shared","credential.delete_own","credential.delete_shared","credential.read","credential.test_own","credential.test_shared","credential.update_own","credential.update_shared","credential.use","deployment.confirm","deployment.create","deployment.read","deployment.rollback","member.invite","member.read","member.remove","member.update","project.build","project.create","project.delete","project.read","project.update","role.manage","role.read","runner.manage","runner.read","space.delete","space.onboarding","space.read","space.transfer","space.update","target.create","target.delete","target.read","target.test","target.update"]'::jsonb, true),
    (NULL, 'admin', '运营管理：项目/构建/部署/共享凭证/target/runner/审计；成员只读', '["audit.read","build.cancel","build.read","build.trigger","credential.create_private","credential.create_shared","credential.delete_own","credential.delete_shared","credential.read","credential.test_own","credential.test_shared","credential.update_own","credential.update_shared","credential.use","deployment.confirm","deployment.create","deployment.read","deployment.rollback","member.read","project.build","project.create","project.delete","project.read","project.update","role.read","runner.manage","runner.read","space.onboarding","space.read","target.create","target.delete","target.read","target.test","target.update"]'::jsonb, true),
    (NULL, 'member', '成员：项目/构建/部署；使用共享凭证；管理自己的 private 凭证', '["build.cancel","build.read","build.trigger","credential.create_private","credential.delete_own","credential.read","credential.test_own","credential.update_own","credential.use","deployment.confirm","deployment.create","deployment.read","deployment.rollback","member.read","project.build","project.create","project.read","project.update","role.read","space.onboarding","space.read","target.read","target.test"]'::jsonb, true),
    (NULL, 'viewer', '只读：查看空间、项目、构建、部署与凭证元数据', '["audit.read","build.read","credential.read","deployment.read","member.read","project.read","role.read","runner.read","space.read","target.read"]'::jsonb, true)
ON CONFLICT (name) WHERE space_id IS NULL DO UPDATE
SET description = EXCLUDED.description,
    permissions = EXCLUDED.permissions,
    updated_at = now();

ALTER TABLE membership ADD COLUMN IF NOT EXISTS role_id uuid REFERENCES role (id);
ALTER TABLE invitation ADD COLUMN IF NOT EXISTS role_id uuid REFERENCES role (id);

ALTER TABLE membership DROP CONSTRAINT IF EXISTS membership_role_check;
ALTER TABLE membership ADD CONSTRAINT membership_role_check CHECK (role IN ('owner', 'admin', 'member', 'viewer'));
ALTER TABLE invitation DROP CONSTRAINT IF EXISTS invitation_role_check;
ALTER TABLE invitation ADD CONSTRAINT invitation_role_check CHECK (role IN ('owner', 'admin', 'member', 'viewer'));

UPDATE membership m
SET role_id = r.id
FROM role r
WHERE r.space_id IS NULL AND r.name = m.role AND m.role_id IS NULL;

UPDATE invitation i
SET role_id = r.id,
    role = CASE WHEN i.role = 'viewer' THEN 'viewer' ELSE 'member' END
FROM role r
WHERE r.space_id IS NULL AND r.name = i.role AND i.role_id IS NULL;

-- owner 唯一：迁移前若存在历史脏数据，保留最早创建的 owner，其余降为 admin。
WITH ranked AS (
    SELECT id, row_number() OVER (PARTITION BY space_id ORDER BY created_at) AS rn
    FROM membership WHERE role = 'owner'
)
UPDATE membership m
SET role = 'admin', role_id = (SELECT id FROM role WHERE space_id IS NULL AND name = 'admin')
FROM ranked
WHERE m.id = ranked.id AND ranked.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS membership_one_owner ON membership (space_id) WHERE role = 'owner';
CREATE INDEX IF NOT EXISTS membership_role_idx ON membership (role_id);
CREATE INDEX IF NOT EXISTS invitation_role_idx ON invitation (role_id);

DROP TRIGGER IF EXISTS trg_role_updated_at ON role;
CREATE TRIGGER trg_role_updated_at BEFORE UPDATE ON role
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
