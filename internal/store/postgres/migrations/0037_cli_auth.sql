-- SPDX-License-Identifier: Apache-2.0
-- CLI 设备授权：用户在浏览器确认后，CLI 轮询兑换一次性 Agent Token。

CREATE TABLE IF NOT EXISTS cli_auth_request (
    id               uuid PRIMARY KEY,
    device_code_hash text NOT NULL UNIQUE,
    user_code        text NOT NULL UNIQUE,
    client_name      text NOT NULL,
    status           text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'APPROVED', 'DENIED', 'CONSUMED', 'EXPIRED')),
    user_id          uuid REFERENCES "user" (id) ON DELETE SET NULL,
    space_id         uuid REFERENCES space (id) ON DELETE SET NULL,
    role_id          uuid REFERENCES role (id) ON DELETE SET NULL,
    scopes           jsonb NOT NULL DEFAULT '[]'::jsonb,
    expires_at       timestamptz NOT NULL,
    approved_at      timestamptz,
    consumed_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS cli_auth_request_expires_idx ON cli_auth_request (expires_at);
