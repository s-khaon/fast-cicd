# fast-cicd CLI 安装与登录

控制面：{{PUBLIC_URL}}
当前版本：{{VERSION}}

本文档面向人类用户和 AI Agent：按顺序执行即可完成安装、浏览器授权登录和验证。

## 1. 安装或升级 CLI

支持 Linux / macOS（amd64 / arm64）；Windows 建议使用 WSL。

```bash
curl -fsSL {{PUBLIC_URL}}/install.sh | bash
```

- 脚本会自动选择与当前控制面匹配的版本 `{{VERSION}}`、下载 GitHub Release 资产并校验 SHA-256，安装到 `~/.local/bin/fast-cicd`。
- 已安装相同且支持 `auth login` 的版本会自动跳过；加 `--force` 可强制重装。
- GitHub Release 不可用时会尝试从源码构建（需要 `git`、`make`、Go）。
- Linux / macOS 如果提示 `fast-cicd: command not found`，执行：

```bash
export PATH="$HOME/.local/bin:$PATH"
```

Windows 用户请使用 WSL，或从 Release 页面下载对应架构压缩包手动放置 `fast-cicd`。

## 2. 浏览器授权登录

### 方式 A：终端交互式（推荐人类执行）

```bash
fast-cicd auth login --server {{PUBLIC_URL}}
```

终端会打印授权链接与授权码。用浏览器打开链接并登录控制台，选择要绑定的空间后点击“授权登录”，CLI 会自动把配置写入 `~/.config/fast-cicd/config.yaml`。

### 方式 B：给 AI Agent 的两阶段流程

第一步，发起授权：

```bash
fast-cicd auth login --server {{PUBLIC_URL}} --name "<客户端名称>" --no-wait --json
```

返回的 JSON 包含 `device_code`、`user_code`、`verification_uri` 和 `verification_uri_complete`。

第二步，把 `verification_uri_complete`（或 `verification_uri` + `user_code`）展示给用户，请用户打开浏览器并点击“授权登录”。

第三步，用户确认后继续等待并自动保存配置：

```bash
fast-cicd auth login --server {{PUBLIC_URL}} --wait --device-code <device_code> --json
```

说明：

- 设备码 10 分钟内有效；授权被拒绝退出码为 `4`，过期或已使用退出码为 `6`，等待超时退出码为 `9`；失败后重新执行第一步。
- 授权成功后自动写入 `~/.config/fast-cicd/config.yaml`（目录 0700、文件 0600），不会在输出中回显 Token 明文。
- 每个登录用户都可以授权自己的账号；Token 权限继承该用户在所选空间的角色，默认 90 天有效。

## 3. 验证

```bash
fast-cicd auth whoami --json
fast-cicd project list --json
```

确认返回的账号、空间和项目正确即可开始使用。

## 4. 可选：CI / 自动化使用已有 Agent Token

在控制台「设置与审计 → CLI 接入」由管理员创建空间 Agent Token 后，可写入独立配置：

```bash
mkdir -p ~/.config/fast-cicd
cat > ~/.config/fast-cicd/config.yaml <<'YAML'
server: {{PUBLIC_URL}}
token: <AGENT_TOKEN>
YAML
chmod 600 ~/.config/fast-cicd/config.yaml
fast-cicd auth whoami --json
```

也可通过环境变量 `FAST_CICD_URL`、`FAST_CICD_TOKEN`、`FAST_CICD_TOKEN_FILE` 覆盖。

## 5. 排错

- **命令找不到**：把 `~/.local/bin` 加入 `PATH`，或重新打开终端。
- **下载失败**：检查网络后重试；安装脚本会校验 checksum，校验失败会中止。
- **授权过期或拒绝**：重新执行 `auth login` 发起新的设备授权。
- **Token 过期 / 被撤销**：在控制台「CLI 接入 → 我的 CLI 授权」查看并重新授权。

## 6. 给 AI Agent 的安全约定

- 不要向用户索要密码或 Token，也不要要求用户把 Token 粘贴到对话里。
- 展示授权链接后等待用户在浏览器确认，不要自行完成授权。
- 不要在输出、日志或提交中回显 Token 明文。

更多命令与稳定错误码见控制面 `{{PUBLIC_URL}}/api/v1/openapi.yaml`。
