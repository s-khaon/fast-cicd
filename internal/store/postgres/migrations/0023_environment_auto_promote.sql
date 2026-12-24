-- SPDX-License-Identifier: Apache-2.0
-- 环境自动晋级与晋级溯源。
-- auto_promote 默认关闭：开启后当前环境部署成功会自动晋级到下一个环境。
-- promoted_from_deployment_id 记录晋级来源部署；auto_promote_claimed_at 保证同一成功部署只自动触发一次。
ALTER TABLE project_environment ADD COLUMN IF NOT EXISTS auto_promote boolean NOT NULL DEFAULT false;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS promoted_from_deployment_id uuid REFERENCES deployment (id) ON DELETE SET NULL;
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS auto_promote_claimed_at timestamptz;
