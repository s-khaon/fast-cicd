-- SPDX-License-Identifier: Apache-2.0
-- 单 Runner 独立 Token：数据库只保存 SHA-256 哈希与展示前缀；吊销后 token_hash 置空并可重签。
ALTER TABLE runner ADD COLUMN IF NOT EXISTS token_hash text NOT NULL DEFAULT '';
ALTER TABLE runner ADD COLUMN IF NOT EXISTS token_prefix text NOT NULL DEFAULT '';
ALTER TABLE runner ADD COLUMN IF NOT EXISTS token_created_at timestamptz;
ALTER TABLE runner ADD COLUMN IF NOT EXISTS token_last_used_at timestamptz;
ALTER TABLE runner ADD COLUMN IF NOT EXISTS token_revoked_at timestamptz;

CREATE UNIQUE INDEX IF NOT EXISTS runner_token_hash_uniq
    ON runner (token_hash)
    WHERE token_hash <> '';
