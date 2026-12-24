-- SPDX-License-Identifier: Apache-2.0
-- 多环境部署与晋级链：
-- 1) project_environment 保存项目的有序环境列表（position 从 0 开始），每个环境绑定一个 target。
-- 2) deployment_spec / deploy_plan / deployment 记录 environment_name，用于环境维度历史与晋级。
-- 3) 旧项目按 project.target_id 回填一个 default 环境；旧部署/计划回填 default 或空。
CREATE TABLE IF NOT EXISTS project_environment (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id   uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES project (id) ON DELETE CASCADE,
    name       text NOT NULL,
    target_id  uuid NOT NULL REFERENCES k3s_target (id) ON DELETE RESTRICT,
    position   integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name),
    UNIQUE (project_id, position)
);
CREATE INDEX IF NOT EXISTS project_environment_project_idx ON project_environment (project_id, position);

INSERT INTO project_environment (id, space_id, project_id, name, target_id, position)
SELECT gen_random_uuid(), p.space_id, p.id, 'default', p.target_id, 0
FROM project p
WHERE p.target_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM project_environment e WHERE e.project_id = p.id);

ALTER TABLE deployment_spec ADD COLUMN IF NOT EXISTS environment_name text NOT NULL DEFAULT '';
ALTER TABLE deploy_plan ADD COLUMN IF NOT EXISTS environment_name text NOT NULL DEFAULT '';
ALTER TABLE deployment ADD COLUMN IF NOT EXISTS environment_name text NOT NULL DEFAULT '';

UPDATE deployment d
SET environment_name = COALESCE((
    SELECT e.name FROM project_environment e
    WHERE e.project_id = d.project_id AND e.target_id = d.target_id
    ORDER BY e.position LIMIT 1
), '')
WHERE d.environment_name = '';

UPDATE deployment_spec ds
SET environment_name = COALESCE((
    SELECT d.environment_name FROM deployment d
    WHERE d.spec_id = ds.id ORDER BY d.created_at DESC LIMIT 1
), '')
WHERE ds.environment_name = '';

UPDATE deploy_plan dp
SET environment_name = COALESCE((
    SELECT ds.environment_name FROM deployment_spec ds WHERE ds.id = dp.spec_id
), '')
WHERE dp.environment_name = '';
