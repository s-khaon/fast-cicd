# fast-cicd 0.1.18 发布说明

发布日期：2026-12-22　适用版本：控制面 / Runner `v0.1.18`

本版本收口了「源码快照拉取 → 编译 → 推送 → 产物入库」这条主链路，并把构建耗时相关的
能力全部做成 Helm values + 运行时环境变量双可配，同时新增项目级构建超时。

## 一、修复

| 问题 | 现象 | 修复 |
| --- | --- | --- |
| GitHub 快照 302 被当成源不可达 | Runner 报 `SNAPSHOT_FAILED`，控制面回 502 `SOURCE_UNREACHABLE`（`HTTP 302`） | 快照下载按跳校验目标地址后跟随重定向（最多 3 跳），且不把源码令牌转发给 `codeload` |
| registry digest 回读只支持 Basic | 镜像已推送成功，构建仍判 `REGISTRY_AUTH` | 按 `WWW-Authenticate` 的 Bearer challenge 换取令牌后重试，且回读固定直连（不走构建代理） |
| digest 回读受网络路径影响 | 走代理时仓库 CONNECT 返回 502，被误判 `REGISTRY_UNREACHABLE` | 产物 digest 直接取 BuildKit metadata（权威值），仅 metadata 为空时才回读仓库 |

## 二、可配置项（Helm values / 环境变量）

### 1. 构建缓存

| values | 环境变量 | 默认 | 说明 |
| --- | --- | --- | --- |
| `runner.accelerate.persistence.enabled` | `FAST_CICD_BUILDKIT_ROOT`（自动渲染） | `true` | 把 buildkit root 持久化，层缓存与依赖缓存跨任务/重启复用 |
| `runner.accelerate.persistence.hostPath` | — | `""` | 非空时用宿主目录（单节点/本地盘）；留空则用 PVC |
| `runner.accelerate.persistence.size / storageClass / accessMode / existingClaim` | — | `20Gi / 默认 SC / RWO / ""` | PVC 模式参数 |
| `runner.accelerate.registryCache.enabled` | `FAST_CICD_BUILD_REGISTRY_CACHE` | `true` | 把层缓存导入导出到 `<registry>/<repo>:buildcache`，冷 Pod/多节点也能命中 |
| `runner.accelerate.registryCache.mode` | `FAST_CICD_BUILD_CACHE_MODE` | `max` | `min` 只缓存最终层，`max` 缓存全部中间层 |

### 2. 依赖就近源（镜像层与语言生态分开）

| values | 环境变量 | 默认 | 说明 |
| --- | --- | --- | --- |
| `runner.mirrors` | `FAST_CICD_REGISTRY_MIRRORS` | 由部署方设置 | **基础镜像层**从哪个仓库拉，命中后不走代理 |
| `runner.accelerate.languageMirrors.enabled` | — | `true` | 是否注入语言生态默认源 |
| `runner.accelerate.languageMirrors.npm` | `FAST_CICD_BUILD_MIRROR_NPM` | `https://registry.npmmirror.com` | 注入 `NPM_CONFIG_REGISTRY` |
| `runner.accelerate.languageMirrors.pip` | `FAST_CICD_BUILD_MIRROR_PIP` | `https://mirrors.aliyun.com/pypi/simple` | 注入 `PIP_INDEX_URL` |
| `runner.accelerate.languageMirrors.go` | `FAST_CICD_BUILD_MIRROR_GO` | `https://goproxy.cn,direct` | 注入 `GOPROXY` |

### 3. 构建期出网代理

| values | 环境变量 | 默认 | 说明 |
| --- | --- | --- | --- |
| `runner.env.httpProxy` | `HTTP_PROXY/http_proxy` | `""` | 同时注入 buildkitd 与每个 `RUN` 步骤 |
| `runner.env.httpsProxy` | `HTTPS_PROXY/https_proxy` | `""` | 同上 |
| `runner.env.allProxy` | `ALL_PROXY/all_proxy` | `""` | socks5 场景使用 |
| `runner.env.noProxy` | `NO_PROXY/no_proxy` | `localhost,127.0.0.1,.svc,.cluster.local` | registry 主机（`task.Registry`）与 mirror 主机应加入，代码会自动补 registry |

### 4. Runner 运行形态

| values | 说明 |
| --- | --- |
| `runner.buildkitdBin` | buildkitd 路径，可指向包装脚本（如去掉 rootful 不接受的参数） |
| `runner.podSecurityContext` / `runner.securityContext` | 非空时**整体替换**内置默认值（默认：非 root + Unconfined + 只读根文件系统） |
| `runner.extraEnv` / `extraVolumes` / `extraVolumeMounts` | 集群特定能力扩展点 |

### 5. 构建超时（项目级 + 全局兜底）

| 位置 | 字段 | 默认 | 说明 |
| --- | --- | --- | --- |
| 项目 | `project.build_timeout_seconds` | 空 | 范围 60-14400；`0` 表示清除（回退全局） |
| 全局 | `runtime.build_timeout`（设置页 / `FAST_CICD_BUILD_TIMEOUT` / `config.buildTimeout`） | `40m` | 范围 1m-4h，仅作兜底 |
| 单次请求 | `POST .../builds` 的 `timeout_seconds` | 空 | 优先级最高，范围 60-14400 |

取值优先级：**单次请求 > 项目 > 全局兜底**。项目级超时在界面路径「项目 → 设置 → 构建超时（秒）」也可直接填写。

API 示例：

```bash
# 设置项目超时（40 分钟）
curl -X PATCH .../spaces/{sid}/projects/{pid} \
  -H 'Content-Type: application/json' \
  -d '{"build_timeout_seconds": 2400}'

# 清除项目超时，回退全局
curl -X PATCH .../spaces/{sid}/projects/{pid} \
  -H 'Content-Type: application/json' \
  -d '{"build_timeout_seconds": 0}'
```

## 三、加速能力之间的关系（避免互相冲突）

1. **缓存优先**：命中持久 root 或 registry 缓存时，既不拉层也不重新安装依赖。
2. **镜像层走 mirror**：`runner.mirrors` 决定 `FROM` 层来源，且 registry/mirror 主机始终在 `NO_PROXY` 内直连。
3. **依赖走就近源**：`languageMirrors` 以 build-arg 注入，只影响 `RUN` 里的下载，不碰镜像层。
4. **代理只兜底**：mirror 和就近源都覆盖不到的源（如 GitHub raw）才走代理；`Runner → 代理` 必须网络可达。

## 四、默认值与开关示例

```yaml
runner:
  mirrors:
    docker.io:
      - https://mirror.ccs.tencentyun.com
  accelerate:
    persistence:
      enabled: true
      hostPath: /var/lib/fast-cicd/runner-cache   # PVC 可用时留空
    registryCache:
      enabled: true
      mode: max
    languageMirrors:
      enabled: true
  env:
    httpProxy: http://127.0.0.1:7897
    httpsProxy: http://127.0.0.1:7897
    allProxy: socks5://127.0.0.1:7897
    noProxy: localhost,127.0.0.1,.svc,.cluster.local,mirror.ccs.tencentyun.com,ccr.ccs.tencentyun.com
config:
  buildTimeout: 40m
```

## 五、已知约束

1. **语言就近源需要 Dockerfile 配合**：`ARG NPM_CONFIG_REGISTRY`（pip/go 同理）声明后才会进入构建环境；项目 `build_args` 同名键优先于平台默认。
2. **registry 缓存需要 push 权限**：会向 `<registry>/<repo>:buildcache` 推缓存层；仓库只读时应关闭该开关。缓存 tag 会占用仓库配额，可按需清理。
3. **持久缓存建议单副本**：RWO 卷 + `replicas=1`；多副本共享同一 buildkit root 会互斥。
4. **StorageClass 不可用时用 hostPath**：如 k3s 默认 local-path 的 helper pod 拉不到镜像，可改用 `persistence.hostPath`（注意目录归属需与运行用户一致）。
5. **代理可达性**：代理地址必须是 Runner Pod 能直连的地址（集群内或同组网）；不要把 registry/mirror 主机放进代理。
6. **超时上限 4 小时**：项目级与全局上限一致；单次请求覆盖只在本次构建生效。
7. **缓存不含 secret**：build-arg 中的代理凭据会写入构建参数，敏感凭据建议用 `--mount=type=secret` 而不是 build-arg。

## 六、升级与回滚

- 升级：`helm upgrade fast-cicd deploy/helm/fast-cicd -f values.yaml`（镜像 tag 由 `image.tag` / `runner.image.tag` 控制）。
- 数据库：`0014_project_build_timeout.sql` 仅新增可空列，向后兼容；回滚镜像不需要回滚该列。
- 回滚：`helm rollback fast-cicd`，或将 tag 指回上一版本；缓存目录/缓存 tag 可保留，不需要清理。
