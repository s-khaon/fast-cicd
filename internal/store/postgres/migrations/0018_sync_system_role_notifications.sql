-- SPDX-License-Identifier: Apache-2.0
-- 通知权限同步：0016 新增了 notification 权限，但系统角色权限此前只在 0010 初始化，
-- 升级实例的 owner/admin/member/viewer 角色缺少 notification.read / notification.manage。
UPDATE role
SET permissions = permissions || '["notification.read"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin', 'member', 'viewer')
  AND NOT permissions @> '["notification.read"]'::jsonb;

UPDATE role
SET permissions = permissions || '["notification.manage"]'::jsonb,
    updated_at = now()
WHERE space_id IS NULL AND is_system
  AND name IN ('owner', 'admin')
  AND NOT permissions @> '["notification.manage"]'::jsonb;
