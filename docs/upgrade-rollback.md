# 升级与回滚 runbook

本文覆盖 **0.1.6 → 0.1.9** 与 **0.1.9 → 后续版本** 的平台升级、备份、失败恢复与回滚演练。

> 核心不变量：Helm 只负责 Kubernetes 资源与镜像；**数据库迁移由控制面 Pod 的 `migrate` initContainer 自动执行**。
> `helm rollback` **不会回滚数据库**，也不会撤销 `0007`–`0011` 已做的数据修复。数据库只能从备份恢复。

## 1. 适用范围与风险

| 版本路径 | 迁移 | 主要数据变更 |
|---|---|---|
| 0.1.6 → 0.1.9 | `0007`–`0011` | 邀请、系统配置、引导状态、RBAC `role`/`role_id`、owner 唯一修复、`project.app_name` 唯一、审计/状态迁移外键改为 `NO ACTION` |
| 0.1.9 → 后续 | 新增迁移 | 以实际版本 CHANGELOG 为准；仍按本 runbook 先备份、再升级 |

需要特别关注：

- `0010`/`0011` 是单向迁移。回滚应用二进制不会撤销表结构、`role_id` 或 owner 修复。
- `0011` 以 `space.owner_user_id` 为权威：同一空间其他 owner 成员会被降为 `admin`，非成员的 `owner_user_id` 会被补成 owner。
- `0011` 会给 `project.app_name` 回填并建立 `(space_id, app_name)` 唯一索引；无法自动修复的重复/非法值会让迁移显式失败。
- `0011` 把 `audit_event`、`state_transition` 的空间/用户外键改为 `NO ACTION`：升级后删除仍有审计记录的空间或用户会被数据库拒绝。
- 备份 CronJob 只备份数据库，不备份 `fast-cicd-app` Secret。Secret 需要单独保存（含主密钥；丢失后已加密凭证无法解密）。

## 2. 升级前检查

以下命令以 release `fast-cicd`、namespace `fast-cicd` 为例，按实际值替换。
该 release 名包含 chart 名，因此 fullname 也是 `fast-cicd`；若使用其他 release 名，PVC/Service/StatefulSet
名称通常是 `<release>-fast-cicd*`，请以 `kubectl get` 实际输出为准。

```bash
NS=fast-cicd
RELEASE=fast-cicd

helm -n "$NS" history "$RELEASE"
helm -n "$NS" get values "$RELEASE" > "values-before-$(date -u +%Y%m%dT%H%M%SZ).yaml"
kubectl -n "$NS" get deploy,statefulset,pod,pvc
kubectl -n "$NS" get cronjob,job
```

`helm get values` 可能包含 `externalDatabase.url` 等敏感连接串；文件只放在受控位置，不要提交到仓库。

### 2.1 数据库连通性与当前版本

```bash
kubectl -n "$NS" exec deploy/$RELEASE -c control-plane -- /fast-cicd version
# 只输出连接串字节数，不回显内容
kubectl -n "$NS" get secret "${RELEASE}-app" -o jsonpath='{.data.database-url}' | base64 -d | wc -c
```

控制面镜像为 distroless，没有 `psql`；SQL 检查请用临时 Pod、外部客户端或数据库控制台：

```sql
SELECT version, applied_at FROM schema_migrations ORDER BY version;
SELECT version() AS postgres_version;
```

### 2.2 owner 唯一与转让检查（0.1.6 升级前必做）

0.1.6 还没有 `role` 表，使用 `membership.role` 文本检查：

```sql
-- 同一空间多个 owner：升级后只保留 space.owner_user_id 对应者，其余降为 admin
SELECT space_id, count(*) AS owner_count
FROM membership
WHERE role = 'owner'
GROUP BY space_id
HAVING count(*) > 1;

-- space.owner_user_id 与 owner 成员不一致 / 没有 owner 成员
SELECT s.id AS space_id, s.name, s.owner_user_id, m.user_id AS owner_member
FROM space s
LEFT JOIN membership m ON m.space_id = s.id AND m.role = 'owner'
WHERE m.user_id IS NULL OR m.user_id <> s.owner_user_id;
```

如果 `space.owner_user_id` 不是业务期望的 owner，**升级前**先通过控制台或
`POST /api/v1/spaces/{sid}/transfer` 转让给正确的人；不要依赖“最早创建的 owner”。
升级前把结果留档，升级后逐条核对。

### 2.3 项目应用名预检

0.1.6 没有 `project.app_name`，`0011` 会按“最近部署的 app_name → 最新 spec 的 `app.name` → 项目名 slug”回填。
如果同一个空间内两个项目回填出相同值，迁移会失败。可以先按项目名 slug 预检潜在冲突：

```sql
SELECT space_id,
       trim(both '-' from lower(regexp_replace(name, '[^a-zA-Z0-9]+', '-', 'g'))) AS slug,
       count(*)
FROM project
GROUP BY 1, 2
HAVING count(*) > 1;
```

有冲突时先重命名项目（或确认两个项目不会落到同一 `target/namespace`），再升级。迁移失败时不要反复重试，
按第 6 节恢复。

### 2.4 备份 Secret

```bash
kubectl -n "$NS" get secret "${RELEASE}-app" -o yaml > "secret-${RELEASE}-app-$(date -u +%Y%m%dT%H%M%SZ).yaml"
chmod 600 secret-*.yaml
```

该文件含主密钥、会话密钥、数据库密码与初始管理员密码：加密保存、限制访问，用完销毁；不要放进 Git。
使用 `secrets.existingSecret` 时替换为实际 Secret 名。

## 3. 启用数据库备份（chart）

chart 提供两类备份，均使用现有 `database-url` Secret，兼容内置 PG 与 `externalDatabase.url`：

| 配置 | 默认 | 作用 |
|---|---|---|
| `backup.enabled` | `false` | 创建独立 PVC 与 CronJob，按 schedule 执行 `pg_dump` |
| `backup.schedule` | `0 2 * * *` | UTC cron；按业务低峰调整 |
| `backup.retentionDays` | `7` | dump/checksum 保留天数；`0` 不自动清理 |
| `backup.storage.size` | `5Gi` | 独立备份 PVC 大小 |
| `backup.storage.existingClaim` | 空 | 使用已有 PVC（external / RWX / 备份系统托管）；填写后不创建 PVC |
| `backup.preUpgrade.enabled` | `false` | Helm `pre-upgrade` hook Job；备份失败会阻断 upgrade |

备份产物：

- 文件名：`fast-cicd-<UTC yyyymmddThhmmssZ>.dump`；
- 同目录 `*.dump.sha256`；
- 写入后立即执行 `pg_restore --list` 校验可恢复性，任一步失败以非零退出；
- 日志只输出文件名、字节数与 checksum，不输出连接串或密码。

**生产建议**：`backup.enabled=true` 且 `backup.preUpgrade.enabled=true`。

备份 PVC 默认 `ReadWriteOnce`，CronJob 与 pre-upgrade hook 不要同时运行；请把 `backup.schedule` 安排在升级窗口之外。
多节点集群如需并发/迁移 Pod，使用支持 RWX 的 StorageClass 或预先创建合适的 PVC 并通过 `backup.storage.existingClaim` 引用。

### 3.1 首次启用顺序（重要）

`pre-upgrade` hook 在 Helm 创建/更新普通资源之前运行。如果旧 release 还没有备份 PVC，第一次同时开启
`backup.enabled` 与 `backup.preUpgrade.enabled` 时，hook Job 可能因 PVC 尚未创建而 Pending。

二选一：

1. **推荐**：先只开启 `backup.enabled` 完成一次 upgrade，确认 PVC 与 CronJob 正常，再开启 `preUpgrade.enabled`；
2. 预先创建 PVC 并设置 `backup.storage.existingClaim=<pvc-name>`，让 hook 直接使用。

全新安装时同时开启两者不受影响（install 不执行 pre-upgrade hook）。

### 3.2 内置 PostgreSQL

```bash
helm upgrade "$RELEASE" ./deploy/helm/fast-cicd -n "$NS" --reuse-values \
  --set backup.enabled=true \
  --set backup.preUpgrade.enabled=true \
  --set backup.schedule="0 2 * * *" \
  --set backup.retentionDays=14 \
  --set backup.storage.size=20Gi
```

### 3.3 外部 PostgreSQL

```bash
helm upgrade "$RELEASE" ./deploy/helm/fast-cicd -n "$NS" --reuse-values \
  --set backup.enabled=true \
  --set backup.preUpgrade.enabled=true \
  --set backup.storage.existingClaim=fast-cicd-backup
```

- 备份 Pod 通过 `database-url` 连接外部 PG；请确保该账号有 `CONNECT` 与读取全部业务表的权限。
- 备份文件仍写到 Kubernetes PVC。需要异地保留时，使用支持快照/RWX 的 StorageClass，或由集群备份系统采集该 PVC；
  也可以把 `backup.image` 换成带 CA/客户端证书与上传工具的自定义镜像（本 chart 只内置 `postgres:16-alpine`）。
- 外部 PG 的 PITR/托管快照仍应由数据库团队配置；本 CronJob 是逻辑备份的兜底，不替代 PITR。

### 3.4 立即触发并校验

```bash
kubectl -n "$NS" create job --from=cronjob/"$RELEASE"-backup "manual-backup-$(date -u +%s)"
kubectl -n "$NS" get jobs -w
kubectl -n "$NS" logs job/<manual-backup-job-name>
```

日志应包含 `backup_ok` 与 sha256 行。检查 PVC 内容：

```bash
kubectl -n "$NS" run backup-inspect --rm -it --image=postgres:16-alpine \
  --overrides='{"spec":{"containers":[{"name":"inspect","image":"postgres:16-alpine","command":["/bin/sh","-ec","ls -lh /backup; cd /backup; sha256sum -c *.sha256; for f in *.dump; do echo \"== $f\"; pg_restore --list \"$f\" | head -20; done"],"volumeMounts":[{"name":"backup","mountPath":"/backup"}]}],"volumes":[{"name":"backup","persistentVolumeClaim":{"claimName":"'"$RELEASE"'-backup"}}]}}'
```

PVC/Job 名称以 `kubectl -n "$NS" get pvc,cronjob` 实际输出为准。

## 4. 升级步骤

### 4.1 执行 upgrade

```bash
helm upgrade "$RELEASE" oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.40 -n "$NS" --reuse-values \
  --wait --timeout 15m
```

本地 chart：

```bash
helm upgrade "$RELEASE" ./deploy/helm/fast-cicd -n "$NS" \
  -f examples/helm/values-quickstart.yaml --reuse-values \
  --wait --timeout 15m
```

说明：

- `--wait` 等待 Deployment/StatefulSet/PVC 等资源就绪，但不等待 CronJob 触发的 Job；pre-upgrade hook 失败会直接让 upgrade 失败。
- `--reuse-values` 不会合并 chart 新增默认值；当前 chart 对 `selfManagement.*`、`backup.*` 缺失均有默认关闭保护。
- 迁移在 `migrate` initContainer 中执行；每个迁移文件在一个事务内提交，失败会阻止新 Pod 就绪。

### 4.2 升级后检查

```bash
kubectl -n "$NS" rollout status deploy/"$RELEASE" --timeout=10m
kubectl -n "$NS" get pods
kubectl -n "$NS" logs deploy/"$RELEASE" -c migrate --tail=100
kubectl -n "$NS" logs deploy/"$RELEASE" -c control-plane --tail=100
curl -fsS https://fast-cicd.example.com/healthz
curl -fsS https://fast-cicd.example.com/readyz
```

登录与核心链路：

```bash
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=https://fast-cicd.example.com bash scripts/smoke.sh
```

数据库核对：

```sql
-- 0011 应已应用
SELECT version, applied_at FROM schema_migrations WHERE version = '0011_data_integrity.sql';

-- 每个空间恰好一个 owner，且与 space.owner_user_id 一致
SELECT s.id, count(*) FILTER (WHERE r.name = 'owner') AS owner_count
FROM space s
LEFT JOIN membership m ON m.space_id = s.id
LEFT JOIN role r ON r.id = m.role_id
GROUP BY s.id
HAVING count(*) FILTER (WHERE r.name = 'owner') <> 1;

SELECT s.id
FROM space s
WHERE NOT EXISTS (
  SELECT 1 FROM membership m
  JOIN role r ON r.id = m.role_id
  WHERE m.space_id = s.id AND m.user_id = s.owner_user_id AND r.name = 'owner'
);

-- project.app_name 唯一
SELECT space_id, app_name, count(*)
FROM project
GROUP BY 1, 2
HAVING count(*) > 1;
```

再检查：

- 控制台「设置与审计 → 成员」owner 是否正确；需要时用转让功能调整；
- 「系统配置」页面可打开，`publicURL`/SMTP/AI 值符合预期；
- 审计页可加载，`GET /api/v1/spaces/{sid}/audit/export` 可导出 CSV；
- `backup.enabled=true` 时 CronJob 已创建，最近一次 Job 成功；
- `backup.preUpgrade.enabled=true` 时 upgrade 期间应能看到 `<release>-...-pre-upgrade` Job 成功记录。

## 5. 0.1.9 → 后续版本

流程与第 3–4 节一致，差异：

1. 先阅读目标版本 CHANGELOG 的迁移说明；确认是否有新的单向数据修复。
2. 若新增迁移会改写业务数据（如 owner、应用名、唯一索引），按第 2 节做对应预检并备份。
3. 保持 `backup.preUpgrade.enabled=true`，让 Helm 在迁移前自动备份；升级后检查 `helm history` 与 pre-upgrade Job 日志。
4. 升级后重新执行第 4.2 节 SQL 与 smoke 测试。
5. 新版本 chart 若新增 values，`--reuse-values` 不会自动补齐；按 release notes 显式设置或改用完整 values 文件。

## 6. 升级失败：停止、恢复数据库、再 Helm 回滚

> 顺序必须是：**先停止写入 → 从备份恢复数据库 → 再 `helm rollback`**。
> 反过来先回滚应用，旧二进制可能直接读写新 schema（例如 `role_id`），造成二次损坏。

### 6.1 停止 rollout 与写入

```bash
NS=fast-cicd
RELEASE=fast-cicd

# 暂停后续滚动（若 Deployment 正在更新）
kubectl -n "$NS" rollout pause deploy/"$RELEASE" || true

# 停止控制面与 Runner，避免恢复期间继续写库/构建
kubectl -n "$NS" scale deploy/"$RELEASE" --replicas=0
kubectl -n "$NS" scale deploy/"$RELEASE"-runner --replicas=0
kubectl -n "$NS" get pods
```

保留现场：

```bash
helm -n "$NS" status "$RELEASE"
helm -n "$NS" history "$RELEASE"
kubectl -n "$NS" describe pod -l app.kubernetes.io/instance="$RELEASE"
kubectl -n "$NS" logs deploy/"$RELEASE" -c migrate --previous --tail=200 || true
```

### 6.2 恢复数据库（内置 PG）

先确认已无业务连接，再恢复。备份文件在备份 PVC 上；下面用临时 Pod 同时挂载备份 PVC 并连接数据库：

```bash
kubectl -n "$NS" run restore-drill --rm -it --image=postgres:16-alpine \
  --overrides='{"spec":{"containers":[{"name":"restore","image":"postgres:16-alpine","command":["/bin/sh","-ec","ls -lh /backup; export PGDATABASE=\"$DATABASE_URL\"; pg_restore --list /backup/<file>.dump | head"],"env":[{"name":"DATABASE_URL","valueFrom":{"secretKeyRef":{"name":"'"$RELEASE"'-app","key":"database-url"}}}],"volumeMounts":[{"name":"backup","mountPath":"/backup"}]}],"volumes":[{"name":"backup","persistentVolumeClaim":{"claimName":"'"$RELEASE"'-backup"}}]}}'
```

正式恢复（维护窗口内、控制面已 scale 到 0）：

```bash
# 在 restore Pod 内执行；<file> 替换为要恢复的 dump
DB_URL="$DATABASE_URL"
pg_restore --clean --if-exists --exit-on-error --single-transaction \
  --no-owner --no-privileges --dbname="$DB_URL" /backup/<file>.dump
```

`--clean --if-exists` 会删除同名对象后重建；`--single-transaction` 保证失败整体回滚。
如果应用账号不是对象 owner，恢复可能因权限失败，此时改用数据库 owner/管理员账号，或让 DBA 执行。

内置 PG 的 PVC 仍保留；不要删除 StatefulSet 的 `data` PVC。恢复后检查：

```sql
SELECT version, applied_at FROM schema_migrations ORDER BY version;
SELECT count(*) FROM "user";
SELECT count(*) FROM space;
SELECT count(*) FROM audit_event;
```

### 6.3 恢复数据库（外部 PG）

外部 PG 有两条路径，优先使用托管能力：

1. **托管快照/PITR**：按云厂商控制台恢复到升级前时间点，或克隆一个新实例；
2. **逻辑备份**：DBA 用备份 PVC 中的 dump 恢复到新库/新实例：

```bash
pg_restore --clean --if-exists --exit-on-error --single-transaction \
  --no-owner --no-privileges --dbname="$RESTORE_DATABASE_URL" /backup/<file>.dump
```

验证新库后，二选一：

- 把 `externalDatabase.url` 指向新库，重新 `helm upgrade`（会创建新 revision）；
- 或由 DBA 将原库切回旧实例/快照。

不要把恢复库和旧库同时暴露给控制面；切换前保持控制面 `replicas=0`。

### 6.4 Helm 回滚

数据库恢复并验证通过后：

```bash
helm -n "$NS" rollback "$RELEASE" <revision> --wait --timeout 15m
kubectl -n "$NS" rollout resume deploy/"$RELEASE" || true
kubectl -n "$NS" rollout status deploy/"$RELEASE" --timeout=10m
```

`<revision>` 用 `helm history` 中升级前的 revision。回滚只恢复 Deployment/Service/Ingress/ConfigMap/SA/RBAC/Secret/PG
等 Helm 管理的资源与镜像，不会修改数据库。

回滚后再检查：

```bash
curl -fsS https://fast-cicd.example.com/readyz
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=https://fast-cicd.example.com bash scripts/smoke.sh
```

如果回滚到 0.1.9 之前的版本，注意：

- 旧二进制不识别 `role_id`；恢复的备份若已经是 0.1.9 schema，需把 admin/自定义角色成员改回旧版本认识的
  `owner`/`member`/`viewer`，或直接恢复到升级前备份；
- `0011` 的 owner 修复不会因为 `helm rollback` 自动撤销；
- 审计/状态迁移的 `NO ACTION` 外键仍然存在。

### 6.5 重新升级

恢复并确认旧版本稳定后，按第 3–4 节重新执行升级；不要跳过备份与 owner 预检。
第二次升级会重新执行未应用的迁移；`0011` 等修复迁移是幂等的（重复执行不会重复降级 owner）。

## 7. 恢复演练（建议每季度一次）

目标：验证“备份文件能恢复到一个临时库，关键表与迁移版本正确”，不影响生产库。

1. 触发一次手动备份并确认 checksum：

   ```bash
   kubectl -n "$NS" create job --from=cronjob/"$RELEASE"-backup "drill-backup-$(date -u +%s)"
   kubectl -n "$NS" logs job/<drill-backup-job-name>
   ```

2. 在内部 PG 或外部 PG 创建临时库（示例为内置 PG）：

   ```bash
   kubectl -n "$NS" exec statefulset/"$RELEASE"-postgres -- \
     createdb -U fastcicd fastcicd_restore
   ```

3. 用临时 Pod 恢复 dump 到临时库：

   ```bash
   kubectl -n "$NS" run restore-drill --rm -it --image=postgres:16-alpine \
     --overrides='{"spec":{"containers":[{"name":"restore","image":"postgres:16-alpine","command":["/bin/sh","-ec","pg_restore --exit-on-error --single-transaction --no-owner --no-privileges /backup/<file>.dump"],"env":[{"name":"PGHOST","value":"'"$RELEASE"'-postgres"},{"name":"PGPORT","value":"5432"},{"name":"PGUSER","value":"fastcicd"},{"name":"PGDATABASE","value":"fastcicd_restore"},{"name":"PGSSLMODE","value":"disable"},{"name":"PGPASSWORD","valueFrom":{"secretKeyRef":{"name":"'"$RELEASE"'-app","key":"db-password"}}}],"volumeMounts":[{"name":"backup","mountPath":"/backup"}]}],"volumes":[{"name":"backup","persistentVolumeClaim":{"claimName":"'"$RELEASE"'-backup"}}]}}'
   ```

   密码通过 `PGPASSWORD` 从现有 Secret 注入，不出现在命令行或日志中；不要把它写进 shell 历史或工单。

4. 校验：

   ```bash
   kubectl -n "$NS" exec statefulset/"$RELEASE"-postgres -- \
     psql -U fastcicd -d fastcicd_restore -c 'SELECT version FROM schema_migrations ORDER BY version;'
   kubectl -n "$NS" exec statefulset/"$RELEASE"-postgres -- \
     psql -U fastcicd -d fastcicd_restore -c 'SELECT count(*) FROM "user"; SELECT count(*) FROM space; SELECT count(*) FROM audit_event;'
   ```

5. 记录演练时间、dump 文件、恢复耗时、迁移版本与校验结果；删除临时库：

   ```bash
   kubectl -n "$NS" exec statefulset/"$RELEASE"-postgres -- \
     dropdb -U fastcicd fastcicd_restore
   ```

## 8. 保留期与审计导出

- 系统配置提供 `retention.audit_days`（默认 `365`）、`retention.build_log_days`（默认 `30`）、
  `retention.approval_days`（默认 `0`，清理已结束审批，`PENDING` 永不清理）与
  `retention.auto_deploy_days`（默认 `0`，清理自动发布尝试记录），`0` 表示不清理。
  只有平台管理员可在「系统配置 → 数据保留」修改。
- 清理命令（可作为 Job 或 `kubectl exec` 执行）：

  ```bash
  kubectl -n "$NS" exec deploy/"$RELEASE" -c control-plane -- \
    /fast-cicd maintenance --dry-run
  kubectl -n "$NS" exec deploy/"$RELEASE" -c control-plane -- \
    /fast-cicd maintenance --actor-email admin@example.com
  ```

  审计清理与“删除条数/时间范围/执行者”留痕在同一数据库事务内完成；清理失败会整体回滚，不会静默删除。
  普通 API 的 `audit_event` 仍是 append-only，维护命令是唯一有意的例外。
  该命令需要在事务内临时关闭并恢复 `trg_audit_event_immutable` 触发器，数据库账号必须是 `audit_event` 表 owner
  （通常就是执行迁移的账号）；外部 PG 由 DBA 预建表时请提前确认权限。
- `maintenance` 只做保留期清理，不替代备份归档；需要长期留存的审计/日志，请先确保 `backup.enabled`
  的 dump 已异地保留，或由外部日志系统采集。
- 导出审计：`GET /api/v1/spaces/{sid}/audit/export?from=<RFC3339>&to=<RFC3339>&limit=<1-50000>`，
  需要 `audit.read`；默认最近 30 天、最多 10000 行，单次范围不超过 90 天。
  导出字段固定，CSV 按 RFC 4180 转义，并对以 `= + - @` 开头的单元格做公式注入防护；不包含 secret 明文。

## 9. 未验证项

本 runbook 在仓库内通过 `helm lint`/`helm template`、真实 PostgreSQL 的 `pg_dump`/`pg_restore --list`/临时库恢复验证；
**没有在真实 K3s 集群执行完整升级、pre-upgrade hook、PVC 恢复演练与外部托管 PG 切换**。生产上线前请在不承载流量的
预发 K3s 环境按第 7 节完整演练一次，并补充实际耗时与负责人。
