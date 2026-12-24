-- SPDX-License-Identifier: Apache-2.0
-- Runner 注册/心跳/排空状态：Runner 每次轮询 claim 或构建心跳时刷新 last_seen_at。
-- Runner Token 仍是平台级共享密钥；这里只记录执行器 ID、版本、主机名与是否停止领取新任务。
CREATE TABLE IF NOT EXISTS runner (
    id           text PRIMARY KEY,
    version      text NOT NULL DEFAULT '',
    hostname     text NOT NULL DEFAULT '',
    draining     boolean NOT NULL DEFAULT false,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS runner_last_seen_idx ON runner (last_seen_at DESC);
