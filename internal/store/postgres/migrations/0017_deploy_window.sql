-- SPDX-License-Identifier: Apache-2.0
-- 定时发布窗口：项目级开关 + 每日时间窗口（HH:MM）、星期列表与时区。
-- 窗口内自动发布最近一次成功构建的镜像；last_run 记录本窗口是否已触发。
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_start text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_end text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_days text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_tz text NOT NULL DEFAULT '';
ALTER TABLE project ADD COLUMN IF NOT EXISTS deploy_window_last_run timestamptz;

CREATE INDEX IF NOT EXISTS project_deploy_window_idx ON project (deploy_window_enabled) WHERE deploy_window_enabled;
