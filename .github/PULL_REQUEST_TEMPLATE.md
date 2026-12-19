<!-- SPDX-License-Identifier: Apache-2.0 -->
## 变更说明

<!-- 这个 PR 做了什么，为什么 -->

## 关联 issue

<!-- 例：Closes #123 -->

## 变更类型

- [ ] fix
- [ ] feat
- [ ] docs
- [ ] test
- [ ] refactor
- [ ] chore

## 测试方式

<!-- 粘贴实际执行的命令与结果；涉及部署时说明是 FakeCluster/dry-run 还是真实 K3s -->

```bash
gofmt -l .
go vet ./...
go test ./...
```

## 检查清单

- [ ] 提交带 DCO 签名（`git commit -s`）
- [ ] 新增/修改的源文件带 `SPDX-License-Identifier: Apache-2.0`
- [ ] 未提交真实密钥、kubeconfig、token、内网地址；示例使用 `example.com` / 文档网段 / `<CHANGE_ME>`
- [ ] 新增 API 补了错误码、角色要求与 handler 测试
- [ ] 涉及 AppSpec 字段时同步更新 schema、证据、校验、渲染、文档与测试
- [ ] 数据库变更只新增迁移文件
- [ ] 行为变更已更新 README / `docs/` / `CHANGELOG.md`
- [ ] CI 全绿（lint / test / race / gitleaks / SPDX / Helm / kustomize）

## 风险与回滚

<!-- 是否有兼容性、权限、迁移或部署风险；出问题如何回滚 -->
