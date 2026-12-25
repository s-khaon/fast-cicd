-- SPDX-License-Identifier: Apache-2.0
-- 供应链安全：镜像产物 SBOM 与平台签名证明。

ALTER TABLE image_artifact
    ADD COLUMN IF NOT EXISTS sbom_format TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS sbom_digest TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS sbom_json JSONB,
    ADD COLUMN IF NOT EXISTS sbom_component_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS attestation_payload JSONB,
    ADD COLUMN IF NOT EXISTS attestation_signature TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS attestation_key_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS attestation_algorithm TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS signed_at TIMESTAMPTZ;
