-- SPDX-License-Identifier: Apache-2.0
-- 0012：运维基线加固。
-- 1) 每个用户最多一个 personal 空间，避免多副本启动时的 bootstrap 竞态产生重复个人空间。
-- 2) 构建领取次数与部署租约，用于 Runner 崩溃/控制面重启后的残留回收。
-- 说明：0001–0011 已发布并保持不变；本迁移只做向前兼容的增量修改。

-- ---------------------------------------------------------------------------
-- 1) personal 空间唯一性。
-- 历史数据若已出现重复，必须人工确认保留哪个空间后再迁移，避免静默级联删除。
-- ---------------------------------------------------------------------------
DO $$
DECLARE
    dup_owner uuid;
    dup_count integer;
BEGIN
    SELECT owner_user_id, count(*)
    INTO dup_owner, dup_count
    FROM space
    WHERE type = 'personal'
    GROUP BY owner_user_id
    HAVING count(*) > 1
    LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION '0012: 用户 % 有 % 个 personal 空间，请先人工合并后再迁移', dup_owner, dup_count;
    END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS space_one_personal_per_owner
    ON space (owner_user_id)
    WHERE type = 'personal';

-- ---------------------------------------------------------------------------
-- 2) 构建租约回收与部署租约。
-- build.claim_count 记录被 Runner 领取次数；连续过期超过阈值时由控制面收敛为失败，
-- 避免一个持续崩溃的构建在队列中无限重领。
-- ---------------------------------------------------------------------------
ALTER TABLE build ADD COLUMN IF NOT EXISTS claim_count integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS build_lease_expiry_idx
    ON build (lease_expires_at)
    WHERE status IN ('BUILDING', 'PUSHING');

ALTER TABLE deployment ADD COLUMN IF NOT EXISTS lease_expires_at timestamptz;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS owner_id text NOT NULL DEFAULT '';

-- 升级前的 DEPLOYING 没有租约；回填一个短暂租约，给仍在执行的旧实例 2 分钟宽限，
-- 之后由控制面 reconciliation 收敛为可重试失败。
UPDATE deployment
SET lease_expires_at = now() + interval '2 minutes'
WHERE status = 'DEPLOYING' AND lease_expires_at IS NULL;

CREATE INDEX IF NOT EXISTS deployment_active_lease_idx
    ON deployment (lease_expires_at)
    WHERE status = 'DEPLOYING';
