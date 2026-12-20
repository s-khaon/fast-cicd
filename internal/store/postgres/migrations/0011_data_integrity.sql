-- SPDX-License-Identifier: Apache-2.0
-- 0011：数据与部署正确性修复。
-- 1) owner 唯一不变量改为基于权威列 role_id，并修复历史多 owner / 与 space.owner_user_id 不一致的数据。
-- 2) 项目应用名（app_name）由项目决定并在空间内唯一，避免两个项目互相覆盖同一 target/namespace 的工作负载。
-- 3) 审计与状态迁移不再随空间/用户删除被静默抹掉（改为 NO ACTION，删除被拒绝）。
-- 说明：0001–0010 已发布，本迁移只做向前兼容的增量修复；发现无法自动修复的脏数据时显式报错。

-- ---------------------------------------------------------------------------
-- 1) membership：role_id 为权威，role 文本保持双写一致。
-- ---------------------------------------------------------------------------

-- 旧的唯一索引检查 legacy role 文本，无法阻止 role_id 维度出现多个 owner。
DROP INDEX IF EXISTS membership_one_owner;

-- role_id 缺失时按 legacy role 文本回填（0010 已回填，这里兜底）。
UPDATE membership m
SET role_id = r.id
FROM role r
WHERE r.space_id IS NULL AND r.name = m.role AND m.role_id IS NULL;

-- role 文本由 role_id 派生：系统角色保留名称，自定义角色统一记录为 member。
UPDATE membership m
SET role = CASE WHEN r.name IN ('owner', 'admin', 'viewer') THEN r.name ELSE 'member' END
FROM role r
WHERE m.role_id = r.id
  AND m.role <> CASE WHEN r.name IN ('owner', 'admin', 'viewer') THEN r.name ELSE 'member' END;

-- 修复历史多 owner 与 space.owner_user_id 不一致：以 space.owner_user_id 为准。
DO $$
DECLARE
    owner_role uuid;
    admin_role uuid;
BEGIN
    SELECT id INTO owner_role FROM role WHERE space_id IS NULL AND name = 'owner';
    SELECT id INTO admin_role FROM role WHERE space_id IS NULL AND name = 'admin';
    IF owner_role IS NULL OR admin_role IS NULL THEN
        RAISE EXCEPTION '0011: 缺少 owner/admin 系统角色，无法修复 membership owner 不变量';
    END IF;

    -- 先降级：把非 space.owner_user_id 的 owner 成员降为 admin，避免唯一索引冲突。
    UPDATE membership m
    SET role = 'admin', role_id = admin_role
    FROM space s
    WHERE m.space_id = s.id
      AND m.user_id <> s.owner_user_id
      AND m.role_id = owner_role;

    -- 再提升：确保 space.owner_user_id 对应的成员是唯一的 owner。
    UPDATE membership m
    SET role = 'owner', role_id = owner_role
    FROM space s
    WHERE m.space_id = s.id
      AND m.user_id = s.owner_user_id
      AND (m.role_id IS DISTINCT FROM owner_role OR m.role <> 'owner');

    -- space.owner_user_id 不是成员时补一条 owner membership。
    INSERT INTO membership (space_id, user_id, role, role_id)
    SELECT s.id, s.owner_user_id, 'owner', owner_role
    FROM space s
    WHERE NOT EXISTS (
        SELECT 1 FROM membership m WHERE m.space_id = s.id AND m.user_id = s.owner_user_id
    )
    ON CONFLICT (space_id, user_id) DO UPDATE SET role = 'owner', role_id = owner_role;
END;
$$;

-- 基于 role_id 的 owner 唯一约束（系统 owner 角色 id 由 0010 生成，因此用动态 SQL 固化字面量）。
DO $$
DECLARE
    owner_role uuid;
BEGIN
    SELECT id INTO owner_role FROM role WHERE space_id IS NULL AND name = 'owner';
    IF owner_role IS NULL THEN
        RAISE EXCEPTION '0011: 缺少 owner 系统角色，无法建立 owner 唯一索引';
    END IF;
    EXECUTE format(
        'CREATE UNIQUE INDEX IF NOT EXISTS membership_one_owner ON membership (space_id) WHERE role_id = %L',
        owner_role);
END;
$$;

-- 迁移后校验：每个空间恰好一个 owner，且与 space.owner_user_id 一致。
DO $$
DECLARE
    owner_role uuid;
    bad_space uuid;
    owner_count integer;
BEGIN
    SELECT id INTO owner_role FROM role WHERE space_id IS NULL AND name = 'owner';

    SELECT s.id, count(m.id)
    INTO bad_space, owner_count
    FROM space s
    LEFT JOIN membership m ON m.space_id = s.id AND m.role_id = owner_role
    GROUP BY s.id
    HAVING count(m.id) <> 1
    LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION '0011: 空间 % 的 owner 数量为 %，owner 修复失败', bad_space, owner_count;
    END IF;

    SELECT s.id INTO bad_space
    FROM space s
    WHERE NOT EXISTS (
        SELECT 1 FROM membership m
        WHERE m.space_id = s.id AND m.user_id = s.owner_user_id AND m.role_id = owner_role
    )
    LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION '0011: 空间 % 的 owner_user_id 与 membership owner 不一致，修复失败', bad_space;
    END IF;
END;
$$;

-- 之后所有写入都保持 role 文本与 role_id 双写一致；兼容只写 role 文本的旧调用（自动补 role_id）。
CREATE OR REPLACE FUNCTION membership_sync_role() RETURNS trigger AS $$
DECLARE
    resolved_role uuid;
    role_name text;
    role_space uuid;
BEGIN
    IF NEW.role_id IS NULL THEN
        SELECT id INTO resolved_role FROM role WHERE space_id IS NULL AND name = NEW.role;
        IF resolved_role IS NULL THEN
            RAISE EXCEPTION 'membership.role 值 % 无法映射到系统角色', NEW.role;
        END IF;
        NEW.role_id := resolved_role;
    END IF;

    SELECT name, space_id INTO role_name, role_space FROM role WHERE id = NEW.role_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'membership.role_id % 不存在', NEW.role_id;
    END IF;
    IF role_space IS NOT NULL AND role_space <> NEW.space_id THEN
        RAISE EXCEPTION 'membership.role_id % 不属于空间 %', NEW.role_id, NEW.space_id;
    END IF;

    NEW.role := CASE WHEN role_name IN ('owner', 'admin', 'viewer') THEN role_name ELSE 'member' END;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_membership_sync_role ON membership;
CREATE TRIGGER trg_membership_sync_role
    BEFORE INSERT OR UPDATE ON membership
    FOR EACH ROW EXECUTE FUNCTION membership_sync_role();

-- ---------------------------------------------------------------------------
-- 2) project.app_name：应用名由项目决定，空间内唯一，部署与回滚都按项目归属。
-- ---------------------------------------------------------------------------

ALTER TABLE project ADD COLUMN IF NOT EXISTS app_name text NOT NULL DEFAULT '';

-- 回填优先保持历史部署身份：最近一次部署的 app_name > 最新 spec 的 app.name > 项目名 slug。
UPDATE project p
SET app_name = COALESCE(
    (SELECT d.app_name FROM deployment d
     WHERE d.project_id = p.id AND d.app_name <> ''
     ORDER BY d.created_at DESC LIMIT 1),
    (SELECT NULLIF(ds.app_spec_json -> 'app' ->> 'name', '') FROM deployment_spec ds
     WHERE ds.project_id = p.id
     ORDER BY ds.revision DESC LIMIT 1),
    NULLIF(trim(both '-' from lower(regexp_replace(p.name, '[^a-zA-Z0-9]+', '-', 'g'))), ''),
    'app')
WHERE p.app_name = '';

-- 无法自动修复的脏数据必须显式失败，而不是静默改名。
DO $$
DECLARE
    bad_project uuid;
    bad_name text;
BEGIN
    SELECT id, app_name INTO bad_project, bad_name
    FROM project
    WHERE app_name !~ '^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$'
    LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION '0011: 项目 % 的 app_name % 不符合 DNS-1123，请先修正项目后再迁移', bad_project, bad_name;
    END IF;
END;
$$;

DO $$
DECLARE
    dup_space uuid;
    dup_app text;
    dup_count integer;
BEGIN
    SELECT space_id, app_name, count(*)
    INTO dup_space, dup_app, dup_count
    FROM project
    GROUP BY space_id, app_name
    HAVING count(*) > 1
    LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION '0011: 空间 % 内 app_name % 被 % 个项目重复使用，请先重命名项目后再迁移',
            dup_space, dup_app, dup_count;
    END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS project_space_app_name_uniq ON project (space_id, app_name);

-- ---------------------------------------------------------------------------
-- 3) 审计与状态迁移不随空间/用户删除丢失：外键改为 NO ACTION（删除被拒绝）。
-- ---------------------------------------------------------------------------

ALTER TABLE audit_event DROP CONSTRAINT IF EXISTS audit_event_space_id_fkey;
ALTER TABLE audit_event DROP CONSTRAINT IF EXISTS audit_event_actor_id_fkey;
ALTER TABLE audit_event
    ADD CONSTRAINT audit_event_space_id_fkey FOREIGN KEY (space_id) REFERENCES space (id) ON DELETE NO ACTION;
ALTER TABLE audit_event
    ADD CONSTRAINT audit_event_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES "user" (id) ON DELETE NO ACTION;

ALTER TABLE state_transition DROP CONSTRAINT IF EXISTS state_transition_space_id_fkey;
ALTER TABLE state_transition DROP CONSTRAINT IF EXISTS state_transition_actor_id_fkey;
ALTER TABLE state_transition
    ADD CONSTRAINT state_transition_space_id_fkey FOREIGN KEY (space_id) REFERENCES space (id) ON DELETE NO ACTION;
ALTER TABLE state_transition
    ADD CONSTRAINT state_transition_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES "user" (id) ON DELETE NO ACTION;
