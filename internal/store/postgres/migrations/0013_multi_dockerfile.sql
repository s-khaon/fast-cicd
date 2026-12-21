-- SPDX-License-Identifier: Apache-2.0
-- 多 Dockerfile 构建：记录每个镜像产物对应的 Dockerfile 路径。
ALTER TABLE image_artifact ADD COLUMN IF NOT EXISTS dockerfile_path text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS image_artifact_repo_idx
    ON image_artifact (repository, dockerfile_path, created_at DESC);
