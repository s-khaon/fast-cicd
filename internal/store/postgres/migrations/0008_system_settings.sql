-- SPDX-License-Identifier: Apache-2.0
-- 系统配置：平台管理员可在页面修改的运行期设置（publicURL、SMTP、AI 等）。
-- 读取顺序由应用层实现：DB > 环境变量/Helm 种子 > 默认值。
-- secret 只写不读：value 保存 AES-GCM 密文（AAD = system_setting:<key>），API 只返回是否已配置。

CREATE TABLE IF NOT EXISTS system_setting (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    is_secret  boolean NOT NULL DEFAULT false,
    updated_by uuid REFERENCES "user" (id),
    updated_at timestamptz NOT NULL DEFAULT now(),
    version    integer NOT NULL DEFAULT 1,
    CHECK (key ~ '^[a-z][a-z0-9_.]*$'),
    CHECK (length(key) <= 64)
);

-- 审计只记录 key 与操作者，不记录 value；secret 明文与密文都不进入审计。
COMMENT ON TABLE system_setting IS '平台运行期设置；secret 值使用 AES-GCM 加密，AAD 绑定 key';
COMMENT ON COLUMN system_setting.value IS '非 secret 为明文；secret 为 v1:base64(nonce||ciphertext)';
