-- SPDX-License-Identifier: Apache-2.0
-- 项目级 Webhook 自动构建：接收 GitHub / GitLab push 与 tag 事件触发构建。
-- secret 采用 AES-GCM 密文保存（AAD 绑定 space_id:project-webhook:project_id），接口永不回显。
ALTER TABLE project ADD COLUMN IF NOT EXISTS webhook_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS webhook_refs jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE project ADD COLUMN IF NOT EXISTS webhook_secret_enc text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS webhook_last_triggered_at timestamptz;
ALTER TABLE project ADD COLUMN IF NOT EXISTS webhook_last_build_id uuid;
