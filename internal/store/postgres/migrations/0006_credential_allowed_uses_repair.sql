-- SPDX-License-Identifier: Apache-2.0
-- 修复历史数据：通过「接入 K3s」内联创建凭证时 allowed_uses 被写成空数组，
-- target 自检仍显示 VERIFIED，但部署时会因缺少 kube_deploy 被拒绝。

UPDATE credential
SET allowed_uses = CASE type
    WHEN 'git' THEN ARRAY['git_read']
    WHEN 'gitlab' THEN ARRAY['git_read']
    WHEN 'ssh' THEN ARRAY['ssh_read']
    WHEN 'registry' THEN ARRAY['registry_push']
    WHEN 'kubeconfig' THEN ARRAY['kube_deploy']
    WHEN 'sa_token' THEN ARRAY['kube_deploy']
    WHEN 'build_secret' THEN ARRAY['build_secret']
    ELSE ARRAY[]::text[]
END,
    updated_at = now()
WHERE cardinality(allowed_uses) = 0;
