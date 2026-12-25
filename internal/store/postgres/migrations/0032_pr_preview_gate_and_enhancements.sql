-- SPDX-License-Identifier: Apache-2.0
-- 阶段 2：PR 预览环境增强（环境变量、资源覆盖、TTL 提醒/续期）与 PR 审批门禁。

ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_env text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_replicas integer NOT NULL DEFAULT 0;
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_cpu_request text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_cpu_limit text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_memory_request text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS preview_memory_limit text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS pr_gate_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS pr_gate_required_approvals integer NOT NULL DEFAULT 0;

ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS expires_reminded_at timestamptz;
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_status text NOT NULL DEFAULT '';
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_approvals integer NOT NULL DEFAULT 0;
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_required integer NOT NULL DEFAULT 0;
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_detail text NOT NULL DEFAULT '';
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_updated_at timestamptz;
ALTER TABLE project_preview ADD COLUMN IF NOT EXISTS gate_sha text NOT NULL DEFAULT '';
