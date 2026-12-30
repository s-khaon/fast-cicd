# 存储卷：引用已有 PVC 或宿主机目录

AppSpec v1 支持两种卷来源，二者必须二选一：

- `persistent_volume_claim`：引用目标 namespace 中已存在的 PVC；平台不创建、不扩容、不删除 PVC，也不做快照与数据备份。
- `host_path`：挂载宿主机目录（如 `/data/esp-control-web`）；平台不创建、不备份目录，仅适用于单节点或可接受节点差异的场景。

## 使用顺序（PVC）

1. 先在目标 namespace 用 `kubectl apply` 创建 PVC，并确认状态为 `Bound`：

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: app-data
  namespace: app-a
spec:
  accessModes: ["ReadWriteOnce"]
  resources:
    requests:
      storage: 10Gi
```

```bash
kubectl -n app-a apply -f pvc.yaml
kubectl -n app-a get pvc app-data   # STATUS 必须是 Bound
```

2. 在平台部署向导的「网络与存储 → 存储卷」填写：

| 表单字段 | AppSpec 字段 | 说明 |
|---|---|---|
| 卷名 | `volumes[].name` | 本 AppSpec 内的卷标识，必须与挂载名一致 |
| 来源选 PVC | `volumes[].persistent_volume_claim` | 引用已有 PVC |
| 目标（PVC 名） | `volumes[].persistent_volume_claim.claim_name` | 已有 PVC 名称 |
| 挂载路径 | `volume_mounts[].mount_path` | 容器内绝对路径，如 `/data` |
| 只读 | `read_only` | 同时写入 Pod 卷与容器挂载 |
| subPath（可选） | `volume_mounts[].sub_path` | 相对路径，用于挂载卷内子目录 |

## 使用顺序（hostPath）

1. 在宿主机准备目录并确保运行用户可写，例如容器以 UID 65534 运行时：

```bash
mkdir -p /data/esp-control-web
chown -R 65534:65534 /data/esp-control-web
```

2. 在部署向导中把「来源」选为 `hostPath: DirectoryOrCreate`（或 `Directory` / `FileOrCreate` / `File`），目标填宿主机绝对路径，再填容器挂载路径。

| 表单字段 | AppSpec 字段 | 说明 |
|---|---|---|
| 来源选 hostPath | `volumes[].host_path` | 挂载宿主机目录 |
| 目标（宿主路径） | `volumes[].host_path.path` | 绝对路径，如 `/data/esp-control-web` |
| hostPath 类型 | `volumes[].host_path.type` | 允许 `DirectoryOrCreate`、`Directory`、`FileOrCreate`、`File`，留空表示不校验类型 |
| 挂载路径 | `volume_mounts[].mount_path` | 容器内绝对路径，如 `/data` |
| subPath（可选） | `volume_mounts[].sub_path` | 相对路径，用于挂载目录内子目录 |

3. 确认生成 DeployPlan，再执行部署。hostPath 不做存在性预检；`DirectoryOrCreate` 由 kubelet 在首次挂载时创建（属主为 root，非 root 容器可能无法写入，需提前建目录并 chown）。

## AppSpec 示例

PVC：

```json
{
  "volumes": [
    {
      "name": "data",
      "persistent_volume_claim": {"claim_name": "app-data", "read_only": false}
    }
  ],
  "volume_mounts": [
    {"name": "data", "mount_path": "/var/lib/app", "sub_path": "db", "read_only": false}
  ]
}
```

hostPath：

```json
{
  "volumes": [
    {
      "name": "data",
      "host_path": {"path": "/data/esp-control-web", "type": "DirectoryOrCreate"}
    }
  ],
  "volume_mounts": [
    {"name": "data", "mount_path": "/data"}
  ]
}
```

渲染结果分别对应：

```yaml
volumes:
  - name: data
    persistentVolumeClaim:
      claimName: app-data
```

```yaml
volumes:
  - name: data
    hostPath:
      path: /data/esp-control-web
      type: DirectoryOrCreate
```

不会出现 `nfs`、`emptyDir`、`secret`、`configMap` 等卷来源。

## 校验规则

| 规则 | 错误码 |
|---|---|
| 卷必须在 `persistent_volume_claim` 与 `host_path` 中二选一；卷名、claimName 必须是 DNS-1123 | `VOLUME_INVALID` |
| `host_path.path` 必须是绝对路径、不含 `..`，且不能是 `/`、`/boot`、`/dev`、`/etc`、`/proc`、`/root`、`/run`、`/sys`、`/var/run`、`/var/lib/kubelet`、`/var/lib/rancher`、`/var/lib/docker`、`/var/lib/containerd` 及其子路径 | `VOLUME_INVALID` |
| `host_path.type` 仅支持 `DirectoryOrCreate`、`Directory`、`FileOrCreate`、`File` 或留空 | `VOLUME_INVALID` |
| 卷名唯一；挂载必须引用本 AppSpec 已定义的卷且只能挂载一次 | `VOLUME_MOUNT_INVALID` |
| `mountPath` 必须绝对、唯一，禁止 `/`、`/proc`、`/sys`、`/dev`，禁止 `..` | `VOLUME_MOUNT_INVALID` |
| `subPath` 不能是绝对路径，也不能包含 `..` | `VOLUME_MOUNT_INVALID` |
| 挂载不能直接写 `claim_name`，只能通过 `name` 引用卷 | `VOLUME_MOUNT_INVALID` |

`volumes` / `volume_mounts` 都不影响必填闸门；不填时渲染结果与无状态应用完全一致。

## 部署预检

- PVC：使用 target 的 `kube_deploy` 凭证 `get` 目标 namespace 的 PVC，只读，不创建也不删除。PVC 不存在 → `PVC_NOT_FOUND`；存在但未 `Bound` → `PVC_NOT_BOUND`；无权读取 → `RBAC_DENIED` 并提示补 Role。
- hostPath：不访问宿主机，无预检；由 kubelet 在节点上按 `type` 处理路径。
- 预检在 apply 之前完成，失败不会产生任何集群变更。

## 已知边界

- **平台不创建/删除 PVC**：不代建、不扩容、不重建、不做快照与备份。
- **平台不管理 hostPath 目录**：不创建、不 chown、不备份；非 root 容器写入前需自行确保目录属主正确。
- **不处理数据**：部署与回滚只替换工作负载；回滚不会恢复卷内数据，数据备份与恢复需自行负责。
- **跨 namespace 不允许**：PVC 必须与 target 的 namespace 相同，不支持跨 namespace 引用。
- **hostPath 仅适合单节点**：多节点调度时各节点目录内容不一致；如需迁移到其他节点需自行同步数据。
- **RWO 建议 `Recreate`**：`ReadWriteOnce` 卷无法被新旧 Pod 同时挂载，滚动更新会卡在 `Multi-Attach`；请在 AppSpec 中把 `strategy.type` 改为 `Recreate`。平台不会强行覆盖用户选择的策略。
- **target SA 只需 `get`**：Role 增加 `persistentvolumeclaims` 的 `get` 即可，不需要 create/delete；hostPath 不需要额外 RBAC。
- 暂不支持 `NFS`、`emptyDir`、`secret`/`configMap` 卷，也暂不支持 PVC 扩容与快照；这些列为后续能力。
