-- SPDX-License-Identifier: Apache-2.0
-- 通知订阅：飞书群 / 钉钉群 / 邮件，构建结果与发布结果可分别订阅。
-- project_id 为空表示空间级渠道；非空表示只接收该项目的通知。
CREATE TABLE IF NOT EXISTS notification_channel (
    id           uuid PRIMARY KEY,
    space_id     uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id   uuid REFERENCES project (id) ON DELETE CASCADE,
    kind         text NOT NULL,
    name         text NOT NULL DEFAULT '',
    target       text NOT NULL,
    secret_enc   text NOT NULL DEFAULT '',
    events       text[] NOT NULL DEFAULT '{}',
    enabled      boolean NOT NULL DEFAULT true,
    last_status  text NOT NULL DEFAULT '',
    last_error   text NOT NULL DEFAULT '',
    last_sent_at timestamptz,
    created_by   uuid REFERENCES "user" (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS notification_channel_space_idx
    ON notification_channel (space_id, created_at DESC);
CREATE INDEX IF NOT EXISTS notification_channel_project_idx
    ON notification_channel (project_id, created_at DESC);
