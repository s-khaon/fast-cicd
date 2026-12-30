// SPDX-License-Identifier: Apache-2.0
// fast-cicd v2 控制台：hash 路由、分区视图、部署向导与资源管理。
// 约束：仅使用同源 API；不引入外部依赖；所有动态文本经 esc() 转义。

const $ = (selector, root = document) => root.querySelector(selector);
const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];

function esc(value) {
  return String(value == null ? "" : value).replace(/[&<>"']/g, (ch) => ({
    "&": "&amp;",
    "<": "&lt;",
    ">": "&gt;",
    '"': "&quot;",
    "'": "&#39;",
  })[ch]);
}

function fmtTime(value) {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString("zh-CN", { hour12: false });
}

function fmtDuration(start, end) {
  if (!start) return "—";
  const a = new Date(start).getTime();
  const b = end ? new Date(end).getTime() : Date.now();
  if (Number.isNaN(a) || Number.isNaN(b) || b < a) return "—";
  const sec = Math.round((b - a) / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rest = sec % 60;
  return `${min}m ${rest}s`;
}

function fmtBytes(n) {
  if (!n) return "—";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MiB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GiB`;
}

function shortDigest(value, head = 19) {
  if (!value) return "—";
  return value.length > head ? `${value.slice(0, head)}…` : value;
}

// truncHtml 输出截断后的长字符，并在悬浮时通过 title 展示完整值。
function truncHtml(value, head = 8, cls = "mono") {
  const full = value == null ? "" : String(value);
  if (!full) return cls ? `<span class="${cls}">—</span>` : "—";
  const shown = shortDigest(full, head);
  const attr = shown === full ? "" : ` data-full="${esc(full)}"`;
  return cls ? `<span class="${cls}"${attr}>${esc(shown)}</span>` : `<span${attr}>${esc(shown)}</span>`;
}

let fullTipNode = null;
let fullTipTimer = 0;
let fullTipPinned = false;

function initFullTip() {
  if (fullTipNode) return;
  const node = document.createElement("div");
  node.id = "full-tip";
  node.className = "full-tip";
  node.hidden = true;
  node.setAttribute("role", "tooltip");
  document.body.append(node);
  fullTipNode = node;

  node.addEventListener("click", (event) => {
    const button = event.target.closest && event.target.closest(".full-tip-copy");
    if (!button) return;
    event.preventDefault();
    event.stopPropagation();
    const value = node.dataset.value || "";
    copyText(value, "完整内容");
    button.textContent = "已复制";
    clearTimeout(button._resetTimer);
    button._resetTimer = setTimeout(() => { button.textContent = "复制"; }, 1200);
  });
  node.addEventListener("pointerdown", (event) => {
    fullTipPinned = true;
    event.stopPropagation();
  });

  document.addEventListener("pointerover", (event) => {
    if (node.contains(event.target)) {
      clearTimeout(fullTipTimer);
      return;
    }
    const target = event.target.closest && event.target.closest("[data-full]");
    if (target) showFullTip(target);
  });
  document.addEventListener("pointerout", (event) => {
    const related = event.relatedTarget;
    if (node.contains(event.target)) {
      if (related && node.contains(related)) return;
      scheduleHideFullTip();
      return;
    }
    const target = event.target.closest && event.target.closest("[data-full]");
    if (!target) return;
    if (related && (target.contains(related) || node.contains(related))) return;
    scheduleHideFullTip();
  });
  document.addEventListener("focusin", (event) => {
    if (node.contains(event.target)) return;
    const target = event.target.closest && event.target.closest("[data-full]");
    if (target) showFullTip(target);
  });
  document.addEventListener("focusout", (event) => {
    if (node.contains(event.target)) return;
    const target = event.target.closest && event.target.closest("[data-full]");
    if (target) scheduleHideFullTip();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") hideFullTip();
  });
  document.addEventListener("click", (event) => {
    if (!node.hidden && !node.contains(event.target)) hideFullTip();
  });
  window.addEventListener("scroll", () => hideFullTip(), true);
  window.addEventListener("resize", () => hideFullTip());
}

function showFullTip(target) {
  if (!fullTipNode || !target) return;
  const value = target.dataset.full || "";
  if (!value) return;
  clearTimeout(fullTipTimer);
  if (fullTipNode.dataset.target === value && !fullTipNode.hidden) return;
  fullTipPinned = false;
  fullTipNode.dataset.value = value;
  fullTipNode.dataset.target = value;
  const text = document.createElement("div");
  text.className = "full-tip-text";
  text.textContent = value;
  const button = document.createElement("button");
  button.type = "button";
  button.className = "btn sm full-tip-copy";
  button.textContent = "复制";
  fullTipNode.replaceChildren(text, button);
  fullTipNode.hidden = false;
  positionFullTip(target);
}

function positionFullTip(target) {
  const tip = fullTipNode;
  if (!tip || tip.hidden) return;
  const rect = target.getBoundingClientRect();
  const tipRect = tip.getBoundingClientRect();
  const margin = 10;
  let top = rect.top - tipRect.height - 8;
  if (top < margin) top = rect.bottom + 8;
  const maxTop = Math.max(margin, window.innerHeight - tipRect.height - margin);
  top = Math.min(Math.max(margin, top), maxTop);
  const left = Math.min(Math.max(margin, rect.left), Math.max(margin, window.innerWidth - tipRect.width - margin));
  tip.style.left = `${left}px`;
  tip.style.top = `${top}px`;
}

function scheduleHideFullTip() {
  if (fullTipPinned) return;
  clearTimeout(fullTipTimer);
  fullTipTimer = setTimeout(hideFullTip, 260);
}

function hideFullTip() {
  if (!fullTipNode) return;
  clearTimeout(fullTipTimer);
  fullTipPinned = false;
  fullTipNode.hidden = true;
  delete fullTipNode.dataset.target;
}

function statusTone(status) {
  const map = {
    SUCCEEDED: "ok", ACTIVE: "ok", VERIFIED: "ok", CONFIRMED: "ok", READY: "ok",
    FAILED: "err", TIMEOUT: "err", INVALID: "err",
    ROLLED_BACK: "warn", CANCELED: "warn", NEEDS_INPUT: "warn", PENDING: "warn",
    BUILDING: "info", PUSHING: "info", QUEUED: "info", DEPLOYING: "info", PENDING_CONFIRM: "info",
    APPROVED: "info", RUNNING: "info", TIMED_OUT: "err", FAILED_PREFLIGHT: "err", FAILED_ROLLED_BACK: "warn",
    FAILED_ROLLBACK_REQUIRED: "err", ABORTED: "muted", STALE: "muted",
    SUPERSEDED: "muted", DRAFT: "muted", ONLINE: "ok", OFFLINE: "muted", DISABLED: "muted",
  };
  return map[status] || "muted";
}

function badge(status) {
  return `<span class="badge ${statusTone(status)}">${esc(status || "UNKNOWN")}</span>`;
}

function sourceLabel(kind) {
  return { github: "GitHub", gitlab: "自建 GitLab", ssh_path: "SSH 路径", demo: "内置示例" }[kind] || kind || "—";
}

// sourceCommitUrl 生成代码平台的提交页面地址；来源不支持或信息不足时返回空串。
function sourceCommitUrl(project, sourceConnection, sha) {
  const commit = String(sha || "").trim();
  if (!commit || !/^[0-9a-f]{4,64}$/i.test(commit)) return "";
  const kind = (sourceConnection && sourceConnection.kind) || (project && project.source_kind) || "";
  if (kind !== "github" && kind !== "gitlab") return "";
  let repo = String((project && project.repo_ref) || (sourceConnection && sourceConnection.path) || "").trim();
  if (!repo) return "";
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(repo)) {
    try {
      repo = new URL(repo).pathname;
    } catch (_) {
      return "";
    }
  }
  repo = repo.replace(/\.git$/i, "").replace(/^\/+|\/+$/g, "");
  const segments = repo ? repo.split("/") : [];
  if (!segments.length || segments.some((segment) => !segment || segment === "." || segment === "..")) return "";
  const repoPath = segments.map(encodeURIComponent).join("/");
  const endpoint = String((sourceConnection && sourceConnection.endpoint) || "").trim();
  let base = "";
  if (kind === "github") {
    base = "https://github.com";
    if (endpoint) {
      try {
        const url = new URL(endpoint);
        if (url.protocol !== "http:" && url.protocol !== "https:") return "";
        if (url.hostname === "github.com" || url.hostname === "www.github.com" || url.hostname === "api.github.com") {
          base = "https://github.com";
        } else {
          base = `${url.origin}${url.pathname.replace(/\/api\/v3\/?$/i, "").replace(/\/+$/, "")}`;
        }
      } catch (_) {
        return "";
      }
    }
  } else {
    if (!endpoint) return "";
    try {
      const url = new URL(endpoint);
      if (url.protocol !== "http:" && url.protocol !== "https:") return "";
      base = `${url.origin}${url.pathname.replace(/\/api\/v4\/?$/i, "").replace(/\/+$/, "")}`;
    } catch (_) {
      return "";
    }
  }
  base = base.replace(/\/+$/, "");
  return kind === "github"
    ? `${base}/${repoPath}/commit/${encodeURIComponent(commit)}`
    : `${base}/${repoPath}/-/commit/${encodeURIComponent(commit)}`;
}

function sourceCommitLinkHtml(project, sourceConnection, sha, className = "", label = "") {
  const url = sourceCommitUrl(project, sourceConnection, sha);
  if (!url) return "";
  const kind = (sourceConnection && sourceConnection.kind) || (project && project.source_kind) || "";
  const full = String(sha || "").trim();
  const cls = className ? ` class="${className}"` : "";
  return `<a${cls} href="${esc(url)}" target="_blank" rel="noopener noreferrer" title="在 ${esc(sourceLabel(kind))} 查看提交 ${esc(full)}">${esc(label || full.slice(0, 8))}</a>`;
}

// ---------- 帮助层 ----------
const HELP_CONCEPTS = [
  ["空间", "团队协作的边界：成员、凭证、target、项目都属于某个空间。", "不用填，登录后已选好；左上角切换。"],
  ["项目", "一个仓库 + Dockerfile + 分支 + 部署目标的组合。", "项目名与 namespace 会自动带出。"],
  ["构建", "用 Dockerfile 产出镜像，结果用 digest 标识。", "一般只选分支。"],
  ["target", "集群 + 只读凭证 + namespace + 域名的组合。", "名称、API 地址、token；namespace 用推荐值。"],
  ["凭证", "平台访问代码或镜像仓库用的只读密钥。", "粘贴 token 或公钥，测试通过即可。"],
  ["AppSpec", "部署信息：副本、端口、域名、探针、环境变量。", "只确认低置信度字段。"],
  ["DeployPlan", "确认后生成的不可变部署计划，固定 digest 与清单摘要，30 分钟有效。", "不用填。"],
  ["digest", "镜像内容的唯一指纹；部署固定 digest，回滚无需重建。", "不用填，构建产出。"],
];

const HELP_FAQ = [
  ["必须用 OAuth 吗？", "不需要。MVP 使用 fine-grained PAT 或 GitLab Access Token，权限更小、可随时撤销；OAuth 是后续可选项。"],
  ["能只授权一个仓库吗？", "可以。GitHub 选择 Only select repositories 并只勾目标仓库；GitLab 使用 Project Access Token。"],
  ["private 和 shared 有什么区别？", "private 仅创建者可见、可用、可测试、可撤销；shared 由具备 shared 权限的角色管理，其他成员只能引用，列表只显示元数据，不返回明文。"],
  ["没有 target 能先构建吗？", "可以。构建只依赖代码源与镜像仓库凭证；部署前再添加 Kubernetes target（K3s / 标准 K8s 均可）。"],
  ["可以跳过引导吗？", "可以。跳过会回到概览，侧栏「快速开始」保留进度，可随时继续。"],
  ["完成新手任务后还会显示「快速开始」吗？", "不会。首次使用的四步任务全部完成后，侧栏「快速开始」入口会自动隐藏。"],
  ["示例项目会占资源吗？", "示例只在构建与部署时使用你配置的 Runner、镜像仓库与 namespace；可以随时重置或删除。"],
  ["token 会泄露吗？", "不会回显。凭证加密保存，列表只显示指纹；日志与错误信息会脱敏。"],
  ["重复点构建会重复建镜像吗？", "相同项目、commit 与 Dockerfile 会命中幂等键，复用已有构建结果。"],
];

const PERMISSION_GROUPS = [
  { key: "space", label: "空间", items: [["space.read", "查看"], ["space.update", "修改设置"], ["space.delete", "删除（仅 owner）"], ["space.transfer", "转让（仅 owner）"], ["space.onboarding", "完成个人引导"]] },
  { key: "member", label: "成员", items: [["member.read", "查看"], ["member.invite", "邀请"], ["member.update", "改角色"], ["member.remove", "移除"]] },
  { key: "role", label: "角色", items: [["role.read", "查看"], ["role.manage", "管理（仅 owner）"]] },
  { key: "credential", label: "凭证", items: [["credential.read", "查看元数据"], ["credential.create_private", "创建 private"], ["credential.create_shared", "创建 shared"], ["credential.test_own", "测试 private"], ["credential.test_shared", "测试 shared"], ["credential.update_own", "改 private"], ["credential.update_shared", "改 shared"], ["credential.delete_own", "删 private"], ["credential.delete_shared", "删 shared"], ["credential.use", "使用"]] },
  { key: "target", label: "Target", items: [["target.read", "查看"], ["target.create", "创建"], ["target.update", "修改"], ["target.delete", "删除"], ["target.test", "测试"]] },
  { key: "project", label: "项目", items: [["project.read", "查看"], ["project.create", "创建"], ["project.update", "修改"], ["project.delete", "删除"], ["project.build", "构建"]] },
  { key: "build", label: "构建", items: [["build.read", "查看"], ["build.trigger", "触发"], ["build.cancel", "取消"]] },
  { key: "deployment", label: "部署", items: [["deployment.read", "查看"], ["deployment.create", "创建"], ["deployment.confirm", "确认"], ["deployment.rollback", "回滚"], ["deployment.approve", "审批"]] },
  { key: "data_task", label: "数据任务", items: [["data_task.read", "查看任务与日志"], ["data_task.run", "执行与回滚"], ["data_task.manage", "创建 / 修改 / 删除"]] },
  { key: "runner", label: "Runner", items: [["runner.read", "查看"], ["runner.manage", "管理"]] },
  { key: "agent_token", label: "Agent Token", items: [["agent_token.read", "查看"], ["agent_token.manage", "管理（创建 / 撤销）"]] },
  { key: "audit", label: "审计", items: [["audit.read", "查看"]] },
];
const PERMISSION_LABELS = Object.fromEntries(PERMISSION_GROUPS.flatMap((g) => g.items));

function permissionGroupHTML(selected, disabled = false) {
  const picked = new Set(selected || []);
  const reserved = new Set(["role.manage", "space.transfer", "space.delete"]);
  return PERMISSION_GROUPS.map((group) => `<div class="perm-group"><b>${esc(group.label)}</b><div class="perm-items">${group.items.map(([key, label]) => `<label class="perm-item" title="${reserved.has(key) ? "仅 owner 系统角色拥有，不能写入自定义角色" : ""}"><input type="checkbox" name="permissions" value="${esc(key)}" ${picked.has(key) ? "checked" : ""} ${(disabled || reserved.has(key)) ? "disabled" : ""}><span>${esc(label)}</span><code>${esc(key)}</code></label>`).join("")}</div></div>`).join("");
}
const ERROR_HELP = {
  TOKEN_INVALID: { title: "token 无效或已过期", what: "代码源返回 401：token 复制不完整、已过期或已被撤销。", steps: ["检查是否复制完整（含 github_pat_ / glpat- 前缀）", "回到代码源重新生成只读 token", "重新粘贴并测试连接"] },
  TOKEN_SCOPE_INSUFFICIENT: { title: "权限不足，无法读取仓库内容", what: "token 有效，但缺少读取仓库内容所需的 scope。", steps: ["GitHub 把 Contents 改为 Read-only；GitLab 勾选 read_repository", "需要读分支/项目信息时再加 read_api", "重新生成 token 后重新测试"] },
  SOURCE_UNREACHABLE: { title: "无法连接到代码源", what: "平台到代码源的网络不可达或超时。", steps: ["放行 443（HTTPS）或 22（SSH）出口", "确认地址可解析、没有多余路径或结尾 /", "内网实例改用 SSH 或联系管理员配置代理"] },
  OUTBOUND_SCHEME_DENIED: { title: "出站地址必须使用 HTTPS", what: "平台默认只允许公网 HTTPS；HTTP 需要显式白名单。", steps: ["把地址改成 https://", "如实例只能用 HTTP，请管理员在「系统配置 → 安全 → 出站白名单」加入 host:port", "保存后重新测试连接"] },
  OUTBOUND_ADDRESS_DENIED: { title: "目标地址被出站策略拒绝", what: "目标是环回、私网、链路本地或云元数据地址，且不在白名单。", steps: ["确认填写的是自建 GitLab/SSH 的真实主机", "请管理员把 host:port 加入「系统配置 → 安全 → 出站白名单」", "不要指向本机或云元数据地址"] },
  WEBHOOK_UNAUTHORIZED: { title: "Webhook 签名或令牌无效", what: "GitHub 的 X-Hub-Signature-256 与项目密钥不匹配，或 GitLab 的 X-Gitlab-Token 与 Secret token 不一致。", steps: ["在项目设置 → Webhook 自动构建重新复制回调地址与密钥", "同步更新 GitHub Webhook Secret 或 GitLab Secret token", "如刚轮换过密钥，请确认仓库侧也已更新"] },
  WEBHOOK_REPO_MISMATCH: { title: "Webhook 事件仓库不匹配", what: "事件中的仓库路径与项目绑定的仓库不一致，平台拒绝触发构建。", steps: ["确认同一 Webhook 密钥没有被配置到其他仓库", "核对项目仓库路径与事件里的 owner/repo 或 group/project", "移除错误仓库的 Webhook 后重试"] },
  PREVIEW_REQUIRES_WEBHOOK: { title: "预览环境需要启用 Webhook", what: "PR/MR 预览依赖 Webhook 接收 pull_request / Merge Request 事件；未启用 Webhook 时预览无法工作。", steps: ["同时勾选「启用 Webhook 自动构建」", "在代码仓库 Webhook 中勾选 Pull requests / Merge request events", "保存后推送一次新提交或重开 PR/MR"] },
  WEBHOOK_UNSUPPORTED: { title: "当前项目来源不支持 Webhook", what: "只有 GitHub 与自建 GitLab 项目提供公开回调地址；SSH 路径与示例项目不支持。", steps: ["使用 GitHub 或自建 GitLab 来源创建项目", "或继续手动触发构建", "需要自动发布时可在推送后手动构建并依赖自动发布"] },
  INVALID_CURRENT_PASSWORD: { title: "当前密码不正确", what: "修改密码时当前密码校验失败，新密码不会生效。", steps: ["重新输入当前密码（注意大小写与输入法）", "本平台不提供找回旧密码接口，请核对保存的密码", "连续失败会触发频率限制，稍后重试"] },
  PREVIOUS_ENV_NOT_READY: { title: "上一环境还没有成功部署", what: "晋级只能从上一环境最近一次成功部署开始。", steps: ["先在上一环境完成一次成功部署", "确认部署状态为 SUCCEEDED 而不是 FAILED/ROLLED_BACK", "或检查环境顺序是否配置正确"] },
  SOURCE_DEPLOYMENT_NOT_READY: { title: "来源部署未成功", what: "只有状态为 SUCCEEDED 的部署可以作为晋级来源。", steps: ["选择上一环境的成功部署", "失败部署先重试或回滚后再晋级"] },
  SOURCE_DEPLOYMENT_ENV_MISMATCH: { title: "来源部署不属于上一环境", what: "晋级目标环境只能使用它前一个环境的成功部署。", steps: ["检查环境顺序与部署详情里的部署环境", "清除 from_deployment_id 让平台自动选择上一环境最近成功部署"] },
  SOURCE_ARTIFACT_MISSING: { title: "来源构建的镜像产物不存在", what: "晋级需要复用来源构建的镜像 artifact 与 digest。", steps: ["重新构建来源环境镜像", "在成功部署后再次晋级"] },
  SPEC_NEEDS_INPUT: { title: "晋级生成的 AppSpec 需要补全", what: "目标环境的规则结果仍缺少必填字段或低置信度主机名；平台已保存待确认 spec。", steps: ["按错误 details 中的 spec_id 或重新生成查看缺失字段", "为目标 target 配置 base_domain 或填写 ingress_host", "补全后重新晋级或按向导手动确认"] },
  APPROVAL_REQUIRED: { title: "当前环境需要审批", what: "目标环境开启了审批保护，部署请求已提交等待审批人同意。", steps: ["到项目部署页查看待审批请求", "由具备 deployment.approve 的成员审批（发起人不能审批自己的请求）", "达到所需人数后平台自动执行部署"] },
  APPROVAL_NOT_PENDING: { title: "审批请求已处理", what: "该请求已经通过、被拒绝或取消，不能重复操作。", steps: ["刷新项目部署页查看最新状态", "需要再次发布时重新发起晋级或部署"] },
  APPROVAL_SELF_VOTE_FORBIDDEN: { title: "不能审批自己的请求", what: "为了保证复核有效，发起人不能审批自己的部署/晋级请求。", steps: ["请其他具备 deployment.approve 的成员审批", "发起人如需撤回可以取消请求", "如无人可审批，请空间 owner 调整角色权限"] },
  APPROVAL_ALREADY_VOTED: { title: "你已经审批过该请求", what: "每个审批人对同一请求只能提交一次意见。", steps: ["等待其他审批人处理", "需要改变决定时让发起人取消后重新提交"] },
  APPROVAL_NOT_APPROVED: { title: "审批尚未通过", what: "只有已通过的审批请求可以执行部署。", steps: ["等待剩余审批人同意"] },
  APPROVAL_ALREADY_EXECUTED: { title: "审批已执行过部署", what: "该审批请求已经生成过部署记录。", steps: ["到项目部署页查看部署详情"] },
  TARGET_ENVIRONMENT_GONE: { title: "目标环境已不存在", what: "审批通过前环境配置被删除，无法执行。", steps: ["重新配置环境并提交审批"] },
  TARGET_ENVIRONMENT_CHANGED: { title: "目标环境绑定已变更", what: "审批发起后目标环境的 target 被修改，旧 spec 不再适用。", steps: ["重新发起晋级或部署审批"] },
  LAST_PLATFORM_ADMIN: { title: "不能禁用最后一个平台管理员", what: "系统必须保留至少一个启用中的平台管理员，否则无法再进入系统配置/用户管理。", steps: ["先为另一个账号开启平台管理员", "再禁用当前平台管理员", "平台管理员调整请使用运维命令/数据库流程"] },
  RUNNER_IDENTITY_MISMATCH: { title: "Runner 身份不匹配", desc: "单 Runner 独立 Token 只能由绑定的 Runner ID 使用。", steps: ["检查 Runner 的 FAST_CICD_RUNNER_ID 是否与签发 Token 时填写的 ID 一致", "不一致时重新为正确 ID 签发 Token，或修改 Runner 配置并重启"] },
  CREDENTIAL_IN_USE: { title: "凭证仍被引用", what: "仍有 target 或项目引用该凭证，直接撤销会导致后续构建或部署失败。", steps: ["打开「引用」查看受影响的 target 与项目", "先把引用切换到替代凭证，或由有权限成员确认强制撤销", "轮换凭证通常比撤销更适合替换密钥"] },
  APPROVAL_REMIND_COOLDOWN: { title: "催办过于频繁", what: "同一条待审批请求 5 分钟内只能催办一次，避免重复打扰审批人。", steps: ["等待几分钟后再次催办", "审批人可在通知中直接打开项目部署页处理"] },
  PASSWORD_RESET_INVALID: { title: "重置链接无效或已过期", what: "重置令牌不存在、已使用、已过期，或申请了更新的重置邮件使旧链接失效。", steps: ["回到登录页重新点击「忘记密码？」申请", "打开最新一封重置邮件中的链接（30 分钟内有效）", "仍失败请联系平台管理员在「用户」页重置密码"] },
  SMTP_NOT_CONFIGURED: { title: "邮件服务未启用", what: "平台未配置或未启用 SMTP，无法发送邀请或密码重置邮件。", steps: ["联系平台管理员在「系统配置 → 邮件」配置 SMTP", "启用后重新申请找回密码", "紧急情况下可由平台管理员直接重置密码"] },
  OUTBOUND_DENIED: { title: "出站访问被拒绝", what: "控制面访问代码源/AI 等外部地址被出站策略拦截。", steps: ["确认目标地址为受信任的公网 HTTPS", "自建内网实例需管理员加入出站白名单", "修正后重新保存或触发"] },
  OUTBOUND_PORT_DENIED: { title: "目标端口不在允许范围", what: "默认只允许 HTTPS 443/8443、HTTP 80/8080、SSH 22/2222。", steps: ["改用标准端口", "或请管理员把 host:端口 加入出站白名单", "保存后重新测试连接"] },
  OUTBOUND_DNS_FAILED: { title: "域名无法解析", what: "控制面无法解析该主机名。", steps: ["检查域名拼写", "确认集群 DNS 可解析内网域名", "改用可解析的地址后重试"] },
  OUTBOUND_REDIRECT_DENIED: { title: "目标返回重定向", what: "平台不跟随重定向，避免跳转到内网地址。", steps: ["直接填写最终地址（GitLab 实例根地址）", "确认反向代理没有强制跳转", "保存后重新测试连接"] },
  RATE_LIMITED: { title: "操作过于频繁", what: "触发限流或登录锁定。", steps: ["按 Retry-After 秒数等待后重试", "确认没有脚本循环重试", "多次登录失败请检查密码或联系平台管理员"] },
  TLS_CERT_INVALID: { title: "TLS 证书不受信任", what: "代码源使用自签名或内部 CA 证书，平台无法验证。", steps: ["让管理员把内部 CA 加入平台信任链", "或为实例换用受信任证书", "不建议长期跳过校验"] },
  REPO_NOT_FOUND: { title: "仓库或路径不存在", what: "token 可能没勾选这个仓库，或 owner/repo 写错。", steps: ["检查仓库路径是否为 owner/repo 或 group/project", "GitHub 确认 Repository access 已勾选该仓库", "GitLab 确认 Project Token 属于该项目"] },
  SSH_KEY_INVALID: { title: "SSH 私钥无法解析", what: "私钥不是未加密的 OpenSSH/PEM 格式，或复制不完整。", steps: ["重新粘贴完整私钥（含 BEGIN/END 行）", "去掉私钥口令，或生成新的只读密钥", "确认没有把公钥填到私钥字段"] },
  HOST_KEY_REQUIRED: { title: "缺少 known_hosts", what: "平台拒绝跳过主机指纹校验。", steps: ["在可信网络执行 ssh-keyscan <host>", "把输出粘贴到 known_hosts 字段", "重新测试连接"] },
  HOST_KEY_MISMATCH: { title: "主机指纹不匹配", what: "目标主机返回的指纹与 known_hosts 不一致，可能被中间人篡改。", steps: ["向管理员核对主机指纹", "更新 known_hosts 后重试", "不要关闭校验来绕过"] },
  SOURCE_AUTH_FAILED: { title: "代码源认证失败", what: "SSH 用户名或密钥未被仓库接受。", steps: ["确认公钥已添加为只读 Deploy Key", "确认用户名（通常为 git）", "确认 Deploy Key 没有勾选 write access"] },
  NO_PERMISSION: { title: "没有权限执行该操作", what: "当前空间角色不允许此操作，或 token 缺少读取该仓库的权限。", steps: ["确认你在空间中的角色（viewer 只读）", "确认 token 已勾选目标仓库", "让 owner 授予 member 权限"] },
  FORBIDDEN_PERMISSION: { title: "权限不足", what: "服务端返回 required_permissions，当前角色不具备该权限。", steps: ["查看提示中的 required_permissions", "联系空间 owner 在「设置与审计 → 角色」调整或分配角色", "private 凭证仅创建者可用；shared 凭证需 shared 权限"] },
  PATH_NOT_FOUND: { title: "仓库路径或文件不存在", what: "分支、目录或 Dockerfile 路径在仓库中不存在。", steps: ["检查仓库路径与分支名", "确认 Dockerfile 在所选分支存在", "修正后重新探测"] },
  SOURCE_CONFIG_INVALID: { title: "代码源配置不完整", what: "地址、仓库路径或凭证类型不匹配。", steps: ["检查是否填写实例根地址", "检查仓库路径格式", "重新选择凭证并测试连接"] },
  SOURCE_NOT_GIT: { title: "目标不是 Git 仓库", what: "SSH 路径不是裸仓库或工作区。", steps: ["填写包含 .git 的仓库路径", "确认服务器目录存在", "确认使用只读账号"] },
  DOCKERFILE_NOT_FOUND: { title: "找不到 Dockerfile", what: "所选分支下没有指定路径的 Dockerfile。", steps: ["确认分支正确", "确认 Dockerfile 路径是仓库内相对路径", "在仓库根目录添加 Dockerfile"] },
  BUILD_FAILED: { title: "构建失败", what: "Runner 执行 Dockerfile 失败，具体原因在构建日志。", steps: ["打开构建日志查看错误行", "检查基础镜像是否可拉取", "修正 Dockerfile 后重新构建"] },
  IMAGE_PULL_FAILED: { title: "镜像拉取失败", what: "集群无法从镜像仓库拉取构建产物。", steps: ["确认 target 可访问镜像仓库", "检查 registry 凭证与 pull secret", "确认镜像 digest 存在"] },
  NAMESPACE_FORBIDDEN: { title: "namespace 无权限", what: "target 的 ServiceAccount 不能操作该 namespace。", steps: ["确认 namespace 与 target 配置一致", "让管理员补 RoleBinding", "不要改用 cluster-admin"] },
  QUOTA_EXCEEDED: { title: "配额不足", what: "namespace 的 CPU / 内存配额不足以创建副本。", steps: ["降低副本数或资源 requests/limits", "让管理员提高 namespace 配额", "删除不用的工作负载"] },
  VALIDATION_ERROR: { title: "表单校验未通过", what: "提交的字段不满足格式或必填要求。", steps: ["按字段旁提示修正", "检查是否粘贴了多余空格", "重试"] },
  PLAN_EXPIRED: { title: "DeployPlan 已过期", what: "确认后超过有效期，计划不可再用。", steps: ["回到部署第 4 步重新生成 DeployPlan", "确认期间没有修改字段", "立即执行部署"] },
  PLAN_INVALIDATED: { title: "DeployPlan 已失效", what: "字段修改或生成新计划使旧计划失效。", steps: ["重新确认并生成 DeployPlan", "核对摘要后部署"] },
  TARGET_REQUIRED: { title: "缺少 K8s target", what: "部署需要至少一个 target 提供集群、namespace 与域名。", steps: ["添加 Kubernetes target", "namespace 使用项目名推荐值", "保存后回到部署向导"] },
  VOLUME_INVALID: { title: "存储卷配置不合法", what: "volumes 支持引用已有 PVC（persistent_volume_claim）或宿主机目录（host_path），二者必须二选一。", steps: ["卷名与 PVC 名使用小写字母、数字与连字符", "hostPath 必须是安全的绝对路径（禁止 /etc、/proc、/sys、/dev、/var/run 等系统路径与 ..）", "不要使用 NFS / emptyDir / secret / configMap", "引用 PVC 前先在目标 namespace 创建并确认 Bound"] },
  VOLUME_MOUNT_INVALID: { title: "存储挂载配置不合法", what: "挂载只能通过 name 引用本 AppSpec 的存储卷，路径必须绝对且不能覆盖系统目录。", steps: ["挂载名必须与某个存储卷名一致", "mountPath 使用 /data 这类绝对路径，禁止 /、/proc、/sys、/dev", "subPath 不能以 / 开头，也不能包含 .."] },
  PVC_NOT_FOUND: { title: "引用的 PVC 不存在", what: "部署预检在目标 namespace 中没有找到 AppSpec 引用的 PVC。", steps: ["kubectl -n <namespace> apply 你的 PVC 清单", "确认 PVC 与 target 在同一 namespace", "若权限自检提示缺少 persistentvolumeclaims get，请让管理员补 Role"] },
  PVC_NOT_BOUND: { title: "PVC 尚未 Bound", what: "PVC 存在但未绑定到 PV，容器无法挂载。", steps: ["kubectl -n <namespace> get pvc 查看状态", "检查 StorageClass 与容量是否可满足", "状态为 Bound 后重新部署"] },
  // 构建失败（internal/model/model.go 的稳定错误码）
  DOCKERFILE_SYNTAX: { title: "Dockerfile 语法错误", what: "BuildKit 解析 Dockerfile 失败：指令拼写、参数或换行有误。", steps: ["按构建日志中的行号修正 Dockerfile", "确认指令大写、参数完整，续行只用反斜杠", "本地 docker build / buildctl 复现后再重新构建"] },
  BASE_IMAGE_PULL: { title: "基础镜像拉取失败", what: "构建节点无法从 FROM 指定的仓库拉取基础镜像。", steps: ["核对镜像名、tag 与是否存在（含私有仓库路径）", "私有仓库需配置 registry 凭证，并确认构建节点可访问", "修正后点「重新构建」"] },
  PROXY_UNREACHABLE: { title: "构建代理不可达", what: "构建节点到代理/镜像加速地址网络不可达或超时。", steps: ["检查代理地址、端口与协议是否正确", "确认 NO_PROXY 覆盖内网 GitLab / registry 域名", "由管理员在系统配置修正后重新构建"] },
  REGISTRY_AUTH: { title: "镜像仓库认证失败", what: "推送构建产物时 registry 返回 401/403。", steps: ["确认 registry 凭证用户名与密码/Token 仍有效", "确认账号对目标 repository 有 push 权限", "在「凭证与仓库」重新测试后重新构建"] },
  IMAGE_NOT_FOUND: { title: "镜像不在镜像仓库中", what: "部署预检在 registry 中查不到目标 digest，节点本地缓存无法替代仓库镜像。", steps: ["打开对应构建详情，确认日志出现 pushing manifest 且状态 SUCCEEDED", "核对项目 image_repository 与 registry 凭证指向同一仓库（注意短横线/下划线差异）", "补推镜像或重新构建后再部署；多节点环境必须保证每个节点都能从仓库拉取"] },
  REGISTRY_UNREACHABLE: { title: "镜像仓库不可达", what: "构建节点无法连接 registry 主机。", steps: ["确认 registry 地址可从构建节点解析与访问", "内网仓库把域名加入 NO_PROXY 并放行端口", "确认 TLS 证书受信任后重新构建"] },
  REGISTRY_DIGEST_MISMATCH: { title: "镜像 digest 回读不一致", what: "推送后仓库返回的 digest 与本地结果不一致，产物不可信。", steps: ["确认 registry 没有改写镜像（如代理缓存、镜像转换）", "重新构建一次确认是否稳定复现", "持续不一致请联系镜像仓库管理员"] },
  REGISTRY_QUOTA: { title: "镜像仓库配额或限流", what: "registry 返回配额不足或 429 限流。", steps: ["清理不再使用的 tag / 项目", "提高仓库配额或等待限流窗口", "重新构建"] },
  TIMEOUT: { title: "构建超时", what: "构建超过允许时长被中止，通常卡在依赖下载或大镜像层。", steps: ["检查构建日志最后阶段卡在哪里", "减少镜像层或使用缓存/内网镜像源", "必要时由管理员调整构建超时后重新构建"] },
  DISK_FULL: { title: "构建节点磁盘不足", what: "Runner 工作目录或镜像存储空间耗尽。", steps: ["清理构建节点上的旧构建缓存与悬空镜像", "扩容磁盘或迁移构建目录", "确认空间充足后重新构建"] },
  ARCHIVE_TOO_LARGE: { title: "源码快照超过上限", what: "仓库快照体积超过平台允许的最大值。", steps: ["在仓库添加 .dockerignore 排除 node_modules、dist 等", "不要提交大二进制或数据文件", "必要时由管理员调整快照上限"] },
  SNAPSHOT_FAILED: { title: "读取源码快照失败", what: "Runner 拉取或打包只读快照失败。", steps: ["检查代码源凭证是否仍有效", "确认分支存在且仓库可读", "重新构建；持续失败时查看构建日志的网络错误"] },
  NO_DOCKERFILE: { title: "分支中没有 Dockerfile", what: "构建时在所选分支的指定路径没有找到 Dockerfile。", steps: ["确认分支与 Dockerfile 路径", "在仓库根目录添加 Dockerfile 并提交", "重新构建"] },
  CANCELED: { title: "构建已取消", what: "构建被用户或系统取消，未产生可用镜像。", steps: ["确认是否有人主动取消", "需要产物时点「重新构建」", "频繁被取消请检查并发与超时设置"] },
  IMAGE_NOT_PUSHED: { title: "镜像尚未推送完成", what: "构建成功但镜像产物尚未写入仓库，无法部署。", steps: ["稍等后刷新构建详情，确认镜像产物 digest", "查看推送阶段日志是否被中断", "仍无产物时重新构建"] },
  BUILD_NOT_FOUND: { title: "构建记录不存在", what: "构建 ID 不存在、已被清理或不属于当前空间。", steps: ["回到构建列表重新选择", "确认没有使用过期链接", "必要时重新触发构建"] },
  BUILD_LEASE_LOST: { title: "Runner 租约丢失", what: "构建过程中 Runner 心跳中断，任务被回收。", steps: ["确认 Runner 进程与网络正常", "重新构建", "频繁出现请检查 Runner 副本与租约配置"] },
  BUILD_LEASE_EXPIRED: { title: "构建租约连续过期", what: "构建多次被 Runner 领取后均未完成心跳，已回收为失败，不再无限重领。", steps: ["查看构建日志确认 Runner 是否在执行中退出", "检查 Runner 资源、磁盘与到控制面的网络", "确认 Runner 正常后重新构建"] },
  AI_UNAVAILABLE: { title: "AI 补全不可用", what: "配置的 AI 网关超时或不可达；平台会回退到规则生成。", steps: ["可直接使用内置规则生成的 AppSpec", "如需 AI 补全，请管理员检查网关与密钥", "重新生成 AppSpec"] },
  AI_INVALID_OUTPUT: { title: "AI 返回内容不合法", what: "AI 输出不符合 AppSpec Schema，已被丢弃。", steps: ["使用规则结果或手动填写关键字段", "重试生成；持续失败请管理员检查模型配置"] },
  // 部署失败（internal/deploy/types.go 与部署接口的稳定错误码）
  PREFLIGHT_FAILED: { title: "部署预检未通过", what: "集群连通性、namespace、配额或 PVC 检查失败。", steps: ["确认 target 的 API 地址与 token 仍有效", "确认 namespace 存在且配额足够", "按事件里的具体资源修正后重试部署"] },
  RBAC_DENIED: { title: "集群权限不足", what: "target 的 ServiceAccount 在目标 namespace 没有所需 verbs。", steps: ["按「K8s 目标 → 目标 SA 所需权限」补 Role", "在目标详情执行权限自检", "通过后重试部署；不要改用 cluster-admin"] },
  APPLY_FAILED: { title: "清单应用失败", what: "server-side apply 被集群拒绝，常见于字段冲突或不可变字段。", steps: ["查看部署事件中的具体字段错误", "确认同名资源不是由其他工具创建（字段管理器冲突）", "修正后重试部署"] },
  IMAGE_PULL_BACKOFF: { title: "镜像拉取失败（ImagePullBackOff）", what: "Pod 无法拉取镜像：地址、凭证或仓库不可达。", steps: ["确认镜像 digest 在仓库中存在", "确认 target 能访问 registry，且 pull secret 正确", "修正后重试部署"] },
  IMAGE_PULL_SECRET_FAILED: { title: "镜像拉取凭证写入失败", what: "平台无法在 namespace 创建或更新 imagePullSecret。", steps: ["确认 target 具备 secrets 的 create/update 权限", "确认 registry 凭证未过期", "重试部署"] },
  CRASH_LOOP_BACKOFF: { title: "容器反复重启（CrashLoopBackOff）", what: "应用启动即退出，通常是端口、启动命令或环境变量配置错误。", steps: ["查看部署事件中的 Pod 日志", "核对容器端口与 AppSpec 的 container_port", "修正镜像或配置后重试部署"] },
  CREATE_CONTAINER_ERROR: { title: "容器创建失败", what: "kubelet 无法创建容器，常见于镜像入口或卷挂载错误。", steps: ["检查 Pod 事件中的 CreateContainerError 详情", "确认挂载路径与只读 PVC 配置", "修正后重试部署"] },
  READINESS_TIMEOUT: { title: "Readiness 探测超时", what: "Pod 已启动但未在超时内通过就绪探针。", steps: ["确认探针路径与端口与应用实际监听一致", "确认 initialDelaySeconds 足够", "修正 AppSpec 后重新确认并部署"] },
  ROLLOUT_TIMEOUT: { title: "Rollout 等待超时", what: "Deployment 在允许时间内没有完成可用副本更新。", steps: ["查看 Pod 状态与事件", "检查资源配额、调度与镜像拉取", "必要时回滚到上一 revision"] },
  NAMESPACE_NOT_FOUND: { title: "namespace 不存在", what: "target 指向的 namespace 在集群中不存在。", steps: ["kubectl create namespace <ns> 或修正 target 配置", "确认 namespace 与项目一致", "重新部署"] },
  HOST_CONFLICT: { title: "Ingress 域名冲突", what: "集群中已有其他 Ingress 使用相同 host/path。", steps: ["换一个唯一域名", "或先清理冲突的 Ingress", "重新生成 DeployPlan 后部署"] },
  SELECTOR_IMMUTABLE: { title: "Deployment selector 不可变", what: "集群中已有同名 Deployment 的 selector 与 fast-cicd 渲染结果不一致，无法原地更新。", steps: ["首次接入旧项目时，确认可短暂中断后删除旧 Deployment", "重新生成 DeployPlan 再部署", "后续由 fast-cicd 管理的 Deployment 不会再触发"] },
  NO_PREVIOUS_REVISION: { title: "没有可回滚的 revision", what: "当前部署是首个 revision，或历史 revision 不可用。", steps: ["首个部署无法回滚，请修正后重新部署", "后续 revision 可在部署详情回滚"] },
  DEPLOY_INTERRUPTED: { title: "部署被中断", what: "控制面重启或心跳超时，部署被标记为失败。", steps: ["确认集群中当前工作负载状态", "在部署详情点「重试部署」重新生成计划", "持续出现请检查控制面稳定性"] },
  DEPLOY_IN_PROGRESS: { title: "已有进行中的部署", what: "同一应用同时只允许一个部署在执行。", steps: ["等待当前部署结束后重试", "在部署列表确认是否有卡住的任务", "不要重复点击确认部署"] },
  DEPLOY_BUSY: { title: "部署暂时繁忙", what: "同一应用或 namespace 的执行槽被占用。", steps: ["稍后重试", "确认没有其他成员并发部署同一应用"] },
  PLAN_USED: { title: "DeployPlan 已被使用", what: "该计划已执行过一次，不可重复部署。", steps: ["回到部署向导重新确认生成新计划", "核对摘要后再部署"] },
  PLAN_UNUSABLE: { title: "DeployPlan 不可用", what: "计划已过期、已失效或字段被修改。", steps: ["在向导第 4 步重新生成 DeployPlan", "生成后立即部署"] },
  PLAN_MISMATCH: { title: "DeployPlan 与当前内容不一致", what: "计划摘要与当前 spec / spec 版本不匹配。", steps: ["重新确认并生成计划", "不要在多处同时修改同一 spec"] },
  PLAN_INCOMPLETE: { title: "DeployPlan 信息不完整", what: "计划缺少必需字段（namespace、镜像 digest 等）。", steps: ["回到向导检查第 1–3 步字段", "重新生成计划"] },
  TARGET_MISMATCH: { title: "target 与项目不一致", what: "计划使用的 target 不是项目当前绑定的 target。", steps: ["确认项目绑定的 target", "重新生成 AppSpec 与计划"] },
  APP_NAME_MISMATCH: { title: "应用名与项目不一致", what: "spec 中的应用名被改动，与项目固定应用名不一致。", steps: ["应用名由后端固定，请勿修改（输入框已只读）", "重新生成 AppSpec", "再确认生成计划"] },
  APP_NAME_IMMUTABLE: { title: "应用名不可修改", what: "应用名在首次生成时固定，后续修改会被拒绝。", steps: ["应用名输入框已改为只读", "如确需改名，请新建项目", "重新生成 AppSpec 后再确认"] },
};

function errorTitle(code) {
  return (ERROR_HELP[code] && ERROR_HELP[code].title) || "操作未完成";
}

function helpQuickStart() {
  const steps = (state.onboarding && state.onboarding.steps) || [];
  return `<div class="notice info">最短路径是 3 次主动作：创建示例 → 开始构建 → 确认并部署。页面跳转与确认勾选不计入。</div>
    ${steps.map((step) => `<div class="start-step ${step.done ? "done" : ""}"><div class="idx">${step.done ? "✓" : ""}</div><div class="start-step-main"><b>${esc(step.title)}</b><span>${esc(step.hint)}</span></div><div class="start-step-actions"><a class="btn sm" href="${esc(step.href)}">打开</a></div></div>`).join("")}
    <div class="help-shortcut"><a class="btn sm" href="#/resources/credentials">连接代码源</a>${onboardingFinished(state.onboarding) ? "" : `<a class="btn sm" href="#/start">打开快速开始</a>`}</div>`;
}

function helpConcepts() {
  return HELP_CONCEPTS.map(([name, one, fill]) => `<details class="help-item"><summary>${esc(name)}</summary><div class="help-body"><p>${esc(one)}</p><p><b>我该填什么：</b>${esc(fill)}</p></div></details>`).join("");
}

function helpFAQ() {
  return HELP_FAQ.map(([q, a]) => `<details class="help-item"><summary>${esc(q)}</summary><div class="help-body"><p>${esc(a)}</p></div></details>`).join("");
}

function helpErrors(activeCode) {
  return Object.keys(ERROR_HELP).map((code) => {
    const item = ERROR_HELP[code];
    const open = code === activeCode ? " open" : "";
    return `<details class="help-item"${open}><summary><span class="help-code">${esc(code)}</span> · ${esc(item.title)}</summary>
      <div class="help-body"><p><b>这是什么：</b>${esc(item.what)}</p><p><b>怎么解决：</b></p><ol>${item.steps.map((step) => `<li>${esc(step)}</li>`).join("")}</ol></div>
    </details>`;
  }).join("");
}

function openHelp(tab = "start", code = "") {
  state.helpTab = ["start", "concept", "faq", "error"].includes(tab) ? tab : "start";
  const content = state.helpTab === "concept" ? helpConcepts()
    : state.helpTab === "faq" ? helpFAQ()
      : state.helpTab === "error" ? helpErrors(code)
        : helpQuickStart();
  openDrawer("帮助", "快速开始 / 概念 / FAQ / 排错；不含任何密钥", `
    <div class="help-tabs">
      ${[["start", "快速开始"], ["concept", "概念"], ["faq", "FAQ"], ["error", "排错"]].map(([key, label]) => `<button class="help-tab ${state.helpTab === key ? "active" : ""}" type="button" data-action="help-tab" data-tab="${key}">${label}</button>`).join("")}
    </div>
    ${content}`, `
    <button class="btn" type="button" data-action="copy-diag">复制诊断信息</button>
    <button class="btn primary" type="button" data-action="close-drawer">关闭</button>`);
}

async function copyDiagnostics() {
  const text = [
    `route=${location.hash || "#/overview"}`,
    `space=${state.space ? state.space.name + " (" + state.space.id + ")" : "none"}`,
    `role=${state.space ? state.space.role : "none"}`,
    `user_agent=${navigator.userAgent}`,
  ].join("\n");
  try {
    if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(text);
    else throw new Error("clipboard unavailable");
    toast("诊断信息已复制（不含密钥）", "ok");
  } catch {
    toast("复制失败，请手动记录路由与空间名", "err");
  }
}


function toast(message, tone = "ok") {
  const node = document.createElement("div");
  node.className = `toast ${tone}`;
  node.textContent = message;
  $("#toasts").append(node);
  setTimeout(() => node.remove(), tone === "err" ? 6500 : 4200);
}

function notice(tone, message) {
  return `<div class="notice ${tone}">${message}</div>`;
}

// 构建/部署详情的错误条：错误码 + 人话标题 + 就地「这是什么 / 怎么解决」+ 明确下一步。
function errorNotice(code, detail, actions = "") {
  const help = ERROR_HELP[code];
  const title = help ? help.title : "操作未完成";
  return `<div class="notice err error-notice">
    <div class="error-head"><span class="help-code">${esc(code)}</span> · <b>${esc(title)}</b></div>
    <div class="error-detail">${esc(detail || "详细信息见下方日志与事件。")}</div>
    ${help ? `<details class="error-help"><summary>这是什么 / 怎么解决</summary>
      <p><b>这是什么：</b>${esc(help.what)}</p>
      <p><b>怎么解决：</b></p><ol>${help.steps.map((step) => `<li>${esc(step)}</li>`).join("")}</ol>
    </details>` : `<p class="hint">暂无该错误码的内置说明，可打开帮助按错误码检索或联系空间 owner。</p>`}
    ${actions ? `<div class="error-actions">${actions}</div>` : ""}
  </div>`;
}

function helpErrorButton(code) {
  return `<button class="btn sm" type="button" data-action="open-help" data-tab="error" data-code="${esc(code)}">打开帮助 · 排错</button>`;
}

async function api(path, options = {}) {
  const method = options.method || "GET";
  const init = { method, credentials: "same-origin", headers: {} };
  if (options.body !== undefined) {
    init.headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(options.body);
  } else if (method !== "GET") {
    // 写操作统一要求 application/json，空请求体也发送 {}。
    init.headers["Content-Type"] = "application/json";
    init.body = "{}";
  }
  const res = await fetch(`/api/v1${path}`, init);
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch { data = { raw: text }; }
  }
  if (res.status === 401 && !options.silentAuth && !(data && data.error && data.error.code === "INVALID_CREDENTIALS")) {
    showLogin();
    throw new Error("登录已过期，请重新登录");
  }
  if (!res.ok) {
    const err = new Error((data && data.error && data.error.message) || `请求失败（HTTP ${res.status}）`);
    err.code = data && data.error && data.error.code;
    err.details = (data && data.error && data.error.details) || [];
    err.requiredPermissions = (data && data.error && data.error.required_permissions) || [];
    err.action = (data && data.error && data.error.action) || "";
    if (err.code === "FORBIDDEN_PERMISSION") err.message = forbiddenMessage(err);
    throw err;
  }
  return data;
}

const ROLE_LABELS = { owner: "owner（空间所有者）", admin: "admin（运营）", member: "member（成员）", viewer: "viewer（只读）" };

function roleLabel(name) {
  return ROLE_LABELS[name] || name || "未知角色";
}

function forbiddenMessage(err) {
  const perms = (err.requiredPermissions || []).join(" / ");
  let text = err.message || "当前角色无权执行该操作";
  if (perms) text += `；需要权限：${perms}`;
  text += "。可联系空间 owner 在「设置与审计 → 角色 / 成员」调整角色。";
  if (String(err.action || "").startsWith("credential.")) {
    text += " private 凭证仅创建者可见、可用、可测试；shared 凭证由具备 shared 权限的角色管理。";
  }
  return text;
}

const state = {
  user: null,
  spaces: [],
  space: null,
  permissions: new Set(),
  role: null,
  creds: [],
  targets: [],
  projects: [],
  members: [],
  roles: [],
  invitations: [],
  audit: [],
  errors: {},
  details: {},
  deps: {},
  projectImages: {},
  projectRefs: {},
  buildDrafts: {},
  dockerScan: null,
  loadedAt: { details: {}, deps: {} },
  route: { name: "overview" },
  seq: 0,
  events: null,
  buildData: null,
  deployment: null,
  depStatus: null,
  depDiagnostics: null,
  deploymentYaml: null,
  projectCluster: {},
  podLog: null,
  depTimer: null,
  depPolling: false,
  planTimer: null,
  spec: null,
  specRaw: null,
  evidence: null,
  validation: null,
  plan: null,
  planState: null,
  wizard: null,
  list: {},
  self: null,
  selfUpgrades: [],
  selfError: "",
  selfTimer: null,
  selfCountdown: null,
  system: null,
  systemError: "",
  systemTest: null,
  systemAITest: null,
  aiStatus: null,
  notifications: null,
  projectNotifications: null,
  reset: null,
  projectWebhooks: {},
  webhookSecret: null,
  runnerTokenSecret: null,
  agentTokens: null,
  agentTokenSecret: null,
  myAgentTokens: null,
  cliAuth: null,
  cliAuthCode: "",
  cliAuthError: "",
  cliAuthSpaceID: "",
  serverVersion: "",
  projectEnvironments: {},
  projectAutoDeployRules: {},
  dataTasks: {},
  projectApprovals: {},
  projectPreviews: {},
  adminUsers: null,
  runners: null,
  invite: null,
  onboarding: null,
  credentialTest: null,
  generatedSSH: null,
  demoBusy: false,
  detect: null,
  helpTab: "start",
};

function can(permission) {
  return Boolean(permission && state.permissions && state.permissions.has(permission));
}

function canAny(permissions) {
  return (permissions || []).some((p) => can(p));
}

function permissionTip(permission, extra = "") {
  return `需要 ${permission}${extra ? `；${extra}` : ""}；可联系空间 owner 调整角色。`;
}

function disabledAttr(allowed, permission, extra = "") {
  return allowed ? "" : `disabled title="${esc(permissionTip(permission, extra))}"`;
}

function listState(key) {
  if (!state.list[key]) state.list[key] = { page: 1, q: "", status: "", project: "", dense: false, size: 10 };
  return state.list[key];
}

function paginate(items, key, size) {
  const ls = listState(key);
  if (size) ls.size = size;
  const total = Math.max(1, Math.ceil(items.length / ls.size));
  if (ls.page > total) ls.page = total;
  const start = (ls.page - 1) * ls.size;
  return { rows: items.slice(start, start + ls.size), total, ls };
}

function pager(key, total, page, size, count) {
  const ls = listState(key);
  const safeSize = Number(size) || ls.size || 10;
  if (!(count > 0) && total <= 1) return "";
  const parts = [];
  if (typeof count === "number") {
    const from = count ? (page - 1) * safeSize + 1 : 0;
    const to = Math.min(count, page * safeSize);
    parts.push(`<span class="pager-info">第 ${from}–${to} 条 / 共 ${count} 条</span>`);
  } else {
    parts.push(`<span class="pager-info">共 ${total} 页</span>`);
  }
  const nav = [];
  nav.push(`<button type="button" class="btn sm" data-action="page" data-key="${esc(key)}" data-page="${page - 1}" ${page <= 1 ? "disabled" : ""}>上一页</button>`);
  nav.push(`<span class="current">${page} / ${total}</span>`);
  nav.push(`<button type="button" class="btn sm" data-action="page" data-key="${esc(key)}" data-page="${page + 1}" ${page >= total ? "disabled" : ""}>下一页</button>`);
  const sizes = [10, 20, 50];
  const options = sizes.map((n) => `<option value="${n}" ${safeSize === n ? "selected" : ""}>${n}</option>`).join("");
  parts.push(`<div class="pager-nav">${nav.join("")}</div>`);
  parts.push(`<label class="pager-size">每页 <select class="pager-select" data-pager-size data-key="${esc(key)}" aria-label="每页条数">${options}</select> 条</label>`);
  return `<div class="pager">${parts.join("")}</div>`;
}

// 帮助气泡：点击展开，避免常驻的蓝色说明条抢占视觉焦点。
function helpPop(html, label = "查看说明") {
  return `<details class="pop"><summary class="pop-btn" aria-label="${esc(label)}" title="${esc(label)}">?</summary><div class="pop-body">${html}</div></details>`;
}

function table(headers, rows, empty = "暂无数据", dense = false) {
  const head = headers.map((h) => (typeof h === "string" ? h : `<th scope="col" class="${h.cls || ""}">${h.label}</th>`)).join("");
  const body = rows.length
    ? rows.map((cells) => `<tr>${cells.join("")}</tr>`).join("")
    : `<tr><td colspan="${headers.length}">${esc(empty)}</td></tr>`;
  return `<div class="table-wrap"><table class="table ${dense ? "dense" : ""}"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table></div>`;
}

function td(content, cls = "") { return `<td class="${cls}">${content}</td>`; }
function th(label, cls = "") { return `<th scope="col" class="${cls}">${label}</th>`; }

function pageHead(title, sub, actions = "") {
  return `<div class="page-head">
    <div class="page-head-text"><div class="page-title">${title}</div><p class="page-sub">${sub}</p></div>
    ${actions ? `<div class="head-actions">${actions}</div>` : ""}
  </div>`;
}

function emptyState(title, hint, action = "") {
  return `<div class="empty">
    <div class="empty-icon" aria-hidden="true"><svg viewBox="0 0 24 24" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4 7h16v12H4z"/><path d="M4 11h16M9 7V5h6v2"/></svg></div>
    <b>${esc(title)}</b><span>${esc(hint)}</span>${action}
  </div>`;
}

// ---------- v3 引导层 ----------
function credentialProviderOf(cred) {
  return { git: "github", gitlab: "gitlab", ssh: "ssh" }[cred.type] || "";
}

function registryCredentials() {
  return state.creds.filter((cred) => cred.type === "registry" && !cred.revoked_at);
}

function demoProject() {
  if (state.onboarding && state.onboarding.demo) {
    const found = state.projects.find((project) => project.id === state.onboarding.demo.id);
    if (found) return found;
  }
  return state.projects.find((project) => project.source_kind === "demo") || null;
}

function sourceCredentials() {
  return state.creds.filter((cred) => ["git", "gitlab", "ssh"].includes(cred.type) && !cred.revoked_at);
}

// 首次部署前置条件：只读现有 state.targets / state.creds / can()，不新增后端接口。
// 没有对应 read 权限时标记为 unknown，既不谎报“已就绪”，也不在无权限时误禁用。
function deployPreflight() {
  const targetKnown = can("target.read");
  const credKnown = can("credential.read");
  const targets = targetKnown ? state.targets : [];
  const registries = credKnown ? registryCredentials() : [];
  const reasons = [];
  if (!targetKnown) reasons.push("当前角色没有 target.read，无法确认 Kubernetes 目标；请联系空间 owner 分配只读权限");
  else if (!targets.length) reasons.push("缺少 Kubernetes target：部署需要集群地址、namespace 与域名");
  if (!credKnown) reasons.push("当前角色没有 credential.read，无法确认镜像仓库凭证");
  else if (!registries.length) reasons.push("缺少 registry 凭证：构建会把镜像推送到你的镜像仓库");
  return {
    targetKnown,
    credKnown,
    targets,
    registries,
    targetReady: targetKnown && targets.length > 0,
    registryReady: credKnown && registries.length > 0,
    ready: targetKnown && targets.length > 0 && credKnown && registries.length > 0,
    reasons,
  };
}

function preflightRow(ok, label, detail, action = "") {
  const tone = ok ? "ok" : "warn";
  const mark = ok ? "✓" : "!";
  return `<div class="preflight-row ${tone}">
    <span class="preflight-dot ${tone}" aria-hidden="true">${mark}</span>
    <div class="preflight-main"><b>${esc(label)}</b><span>${detail}</span></div>
    ${action ? `<div class="preflight-action">${action}</div>` : ""}
  </div>`;
}

function preflightCard() {
  const pf = deployPreflight();
  const canAddTarget = can("target.create");
  const canAddRegistry = canAny(["credential.create_private", "credential.create_shared"]);
  const targetDetail = !pf.targetKnown
    ? "无 target.read 权限，无法读取 target 列表"
    : pf.targetReady
      ? `${pf.targets.length} 个可用：${pf.targets.slice(0, 2).map((target) => esc(target.name)).join("、")}${pf.targets.length > 2 ? " 等" : ""}${pf.targets[0] ? ` · 默认配额 ${esc(quotaBrief(pf.targets[0]))}` : ""}`
      : "还没有 Kubernetes target；部署前必须至少有一个，namespace 与域名可沿用推荐值";
  const registryDetail = !pf.credKnown
    ? "无 credential.read 权限，无法读取凭证列表"
    : pf.registryReady
      ? `${pf.registries.length} 个可用 registry 凭证，构建时可直接复用`
      : "还没有镜像仓库凭证；构建产物无处推送，部署也就无从谈起";
  const targetAction = pf.targetReady ? "" : canAddTarget
    ? `<button class="btn sm primary" type="button" data-action="target-drawer" data-preset="demo-node">添加 K8s 目标</button>`
    : `<span class="tip" title="${esc(permissionTip("target.create"))}">需要 target.create</span>`;
  const registryAction = pf.registryReady ? "" : canAddRegistry
    ? `<button class="btn sm primary" type="button" data-action="credential-drawer" data-type="registry">创建镜像仓库凭证</button>`
    : `<span class="tip" title="${esc(permissionTip("credential.create_private"))}">需要 credential.create_*</span>`;
  const deployAllowed = pf.ready && can("deployment.create");
  const deployReason = !pf.ready
    ? pf.reasons.join("；")
    : !can("deployment.create") ? permissionTip("deployment.create") : "";
  return `<section class="card preflight-card" aria-label="部署前置检查">
    <div class="card-head">
      <div><div class="card-title">部署前置检查</div><div class="card-sub">Kubernetes target 与 registry 凭证就绪后才能部署；不用等到生成 plan 才报错</div></div>
      <div class="right"><span class="badge ${pf.ready ? "ok" : "warn"}">${pf.ready ? "可部署" : "待补齐"}</span></div>
    </div>
    <div class="card-body">
      ${preflightRow(pf.targetReady, "Kubernetes target", targetDetail, targetAction)}
      ${preflightRow(pf.registryReady, "Registry 凭证", registryDetail, registryAction)}
      <div class="preflight-foot">
        <button class="btn primary" type="button" data-action="start-deploy" ${deployAllowed ? "" : `disabled title="${esc(deployReason)}"`}>去部署</button>
        <span class="preflight-reason" role="note">${deployAllowed ? "前置条件已满足，可进入部署向导。" : esc(deployReason)}</span>
      </div>
    </div>
  </section>`;
}

async function loadOnboarding() {
  if (!state.space) return;
  try {
    state.onboarding = await api(`/spaces/${state.space.id}/onboarding`);
  } catch (err) {
    state.errors.onboarding = err.message;
  }
}

function onboardingFinished(ob) {
  return !!(ob && (ob.completed || ob.done_count >= ob.total));
}

function renderOnboardingBadge() {
  const badge = $("#nav-start-badge");
  const navStart = $(".nav-item.nav-start");
  const ob = state.onboarding;
  if (navStart) navStart.hidden = !can("space.read") || onboardingFinished(ob);
  if (!badge) return;
  if (!ob || onboardingFinished(ob)) {
    badge.hidden = true;
    return;
  }
  badge.hidden = false;
  badge.textContent = ob.done_count ? `${ob.done_count}/${ob.total}` : "新";
}

function onboardingStep(key) {
  const ob = state.onboarding;
  return ob && Array.isArray(ob.steps) ? ob.steps.find((step) => step.key === key) : null;
}

function startPrimary(ob) {
  if (!ob) return { label: "重新加载", action: "start-reload" };
  if (ob.completed || ob.done_count >= ob.total) {
    const deploy = onboardingStep("deploy");
    return { label: "查看部署结果", href: deploy && deploy.href ? deploy.href : "#/deployments" };
  }
  if (ob.skipped_at) return { label: "继续第 " + (ob.done_count + 1) + " 步", action: "start-resume" };
  switch (ob.next_step) {
    case "source": return { label: "连接代码源", href: "#/resources/credentials" };
    case "project": return { label: "创建或导入项目", action: "start-project" };
    case "build": return { label: "开始首次构建", action: "start-build" };
    case "deploy": {
      const pf = deployPreflight();
      if (!pf.ready) return { label: "去部署", action: "start-deploy", disabled: true, reason: pf.reasons.join("；") };
      return { label: "去部署", action: "start-deploy" };
    }
    default: return { label: "查看概览", href: "#/overview" };
  }
}

function startActionButton(primary, cls = "btn primary") {
  if (primary.href && !primary.disabled) return `<a class="${cls}" href="${primary.href}">${esc(primary.label)}</a>`;
  const disabled = primary.disabled ? `disabled title="${esc(primary.reason || "")}" aria-describedby="start-primary-reason"` : "";
  return `<button class="${cls}" type="button" data-action="${primary.action}" ${disabled}>${esc(primary.label)}</button>`;
}

function stepAction(stepKey) {
  if (stepKey === "source") return { label: "连接代码源", href: "#/resources/credentials" };
  if (stepKey === "project") return { label: "创建项目", action: "start-project" };
  if (stepKey === "build") return { label: "开始构建", action: "start-build" };
  return { label: "去部署", action: "start-deploy" };
}

function startChecklist(ob) {
  if (!ob) return `<div class="empty-inline">引导状态加载失败，请刷新重试。</div>`;
  return ob.steps.map((step, index) => {
    const current = !step.done && ob.next_step === step.key;
    const cls = step.done ? "done" : current ? "current" : "";
    const pf = step.key === "deploy" ? deployPreflight() : null;
    const action = step.done
      ? `<a class="btn sm" href="${esc(step.href)}">查看</a>`
      : pf && !pf.ready
        ? `<button class="btn sm" type="button" disabled title="${esc(pf.reasons.join("；"))}">去部署</button>`
        : startActionButton(stepAction(step.key), "btn sm");
    return `<div class="start-step ${cls}">
      <div class="idx">${step.done ? "✓" : index + 1}</div>
      <div class="start-step-main">
        <b>${esc(step.title)}</b>
        <span>${esc(step.hint)}</span>
        ${step.meta ? `<div class="meta">${esc(step.meta)}</div>` : ""}
      </div>
      <div class="start-step-actions">${action}</div>
    </div>`;
  }).join("");
}

function demoCard() {
  const project = demoProject();
  const ob = state.onboarding;
  const targetCount = state.targets.length;
  if (!project) {
    const regs = registryCredentials();
    const warn = regs.length
      ? ""
      : notice("warn", `构建会把镜像推送到你的镜像仓库。还没有 <b>registry</b> 凭证，创建示例后需补一个。${canAny(["credential.create_private","credential.create_shared"]) ? `<button class="help-inline-link" type="button" data-action="credential-drawer" data-type="registry">添加镜像仓库凭证</button>` : ""}`);
    const targetHint = targetCount
      ? `<div class="demo-facts"><span>已有 ${targetCount} 个 Kubernetes target</span><span>可一键部署</span></div>`
      : notice("info", `还没有 Kubernetes target。可以先跑示例构建，部署前再添加；推荐 namespace <b>demo-node</b>、配额 1 vCPU / 1 GiB。`);
    return `<div class="demo-box">
      <h4>内置示例 demo-node</h4>
      <div class="demo-sub">Node.js 20 + Express，监听 3000，提供 /healthz。代码内置，不需要代码源凭证。</div>
      <div class="demo-facts"><span>Dockerfile 已内置</span><span>EXPOSE 3000</span><span>main</span></div>
      ${warn}
      <div class="demo-warn">${targetHint}</div>
      <div class="demo-actions">
        <button class="btn primary" type="button" data-action="demo-create" ${state.demoBusy ? "disabled" : disabledAttr(can("project.create"), "project.create")}>${state.demoBusy ? "创建中…" : "一键创建示例项目"}</button>
        ${targetCount ? "" : `${can("target.create") ? `<button class="btn" type="button" data-action="target-drawer" data-preset="demo-node">添加 K8s 目标</button>` : ""}`}
      </div>
    </div>`;
  }
  const buildStep = onboardingStep("build");
  const deployStep = onboardingStep("deploy");
  let primary;
  if (deployStep && deployStep.done) primary = `<a class="btn primary" href="${esc(deployStep.href)}">查看部署结果</a>`;
  else if (buildStep && buildStep.done) primary = `<button class="btn primary" type="button" data-action="demo-deploy" ${disabledAttr(can("deployment.create"), "deployment.create")}>一键部署</button>`;
  else if (buildStep && buildStep.href && (buildStep.meta || "").includes("进行中")) primary = `<a class="btn primary" href="${esc(buildStep.href)}">查看构建</a>`;
  else primary = `<button class="btn primary" type="button" data-action="demo-build" ${disabledAttr(can("build.trigger"), "build.trigger")}>开始构建</button>`;
  return `<div class="demo-box">
    <h4>${esc(project.name)} · 示例项目</h4>
    <div class="demo-sub">来源：平台内置 · 分支 main · Dockerfile · 端口 3000</div>
    <div class="demo-facts">
      <span>${project.registry_credential_id ? "已绑定镜像仓库" : registryCredentials().length ? "构建时复用 registry 凭证" : "缺少 registry 凭证"}</span>
      <span>${project.target_id ? "已绑定 target" : "尚未绑定 target"}</span>
    </div>
    ${!project.registry_credential_id && !registryCredentials().length ? notice("warn", `构建需要把镜像推送到 registry。还没有镜像仓库凭证，先补一个再开始。${canAny(["credential.create_private","credential.create_shared"]) ? `<button class="help-inline-link" type="button" data-action="credential-drawer" data-type="registry">添加镜像仓库凭证</button>` : ""}`) : ""}
    ${project.target_id ? "" : notice("info", `部署前需要 Kubernetes target。推荐 namespace <b>${esc(project.name)}</b>、配额 1 vCPU / 1 GiB。${can("target.create") ? `<button class="help-inline-link" type="button" data-action="target-drawer" data-preset="${esc(project.name)}" data-project="${project.id}">添加 K8s 目标</button>` : ""}`)}
    <div class="demo-actions">
      ${primary}
      <a class="btn" href="#/projects/${project.id}">项目详情</a>
      <button class="btn" type="button" data-action="demo-reset-confirm" data-id="${project.id}" ${disabledAttr(can("project.create"), "project.create")}>重置示例</button>
      <button class="btn danger" type="button" data-action="demo-delete" data-id="${project.id}" ${disabledAttr(can("project.create"), "project.create")}>删除示例</button>
    </div>
  </div>`;
}

function renderStart() {
  const ob = state.onboarding;
  const done = ob ? ob.done_count : 0;
  const total = ob ? ob.total : 4;
  const pct = Math.round((done / total) * 100);
  const primary = startPrimary(ob);
  const skipped = !!(ob && ob.skipped_at);
  const heroSub = ob && ob.completed
    ? "四步都已完成。可以回到示例项目查看 digest 与访问地址，或开始接入真实仓库。"
    : "先连接代码源或直接用内置示例跑通构建与部署；卡住时打开右下角帮助。";
  const clickCount = Number(sessionStorage.getItem("fc.flow.clicks") || 0);
  return `<div class="stack">
    <section class="start-hero">
      <div class="start-hero-grid">
        <div>
          <div class="start-eyebrow">first run · 3–4 clicks</div>
          <h2>从登录到<em>首次部署</em>，只需要一条最短路径。</h2>
          <p>${esc(heroSub)}</p>
          <div class="start-actions">
            ${startActionButton(primary)}
            ${ob && ob.done_count >= ob.total && !ob.completed_at ? `<button class="btn" type="button" data-action="start-complete">完成引导</button>` : ""}
            ${ob && !ob.completed ? (skipped
              ? `<button class="btn" type="button" data-action="start-resume">恢复引导</button>`
              : `<button class="btn" type="button" data-action="start-skip">跳过引导</button>`) : ""}
            <a class="btn" href="#/overview">先看看概览</a>
          </div>
          ${primary.disabled ? `<p id="start-primary-reason" class="start-blocked" role="note">去部署暂不可用：${esc(primary.reason)}</p>` : ""}
          <div class="start-count">本次引导已点击 ${clickCount} 次（只统计创建示例 / 开始构建 / 保存 target / 确认部署）</div>
        </div>
        <div class="start-progress">
          <svg class="progress-ring" viewBox="0 0 120 120" role="img" aria-label="已完成 ${done}/${total}">
            <circle class="ring-track" cx="60" cy="60" r="52" pathLength="100"></circle>
            <circle class="ring-value" cx="60" cy="60" r="52" pathLength="100" stroke-dasharray="${pct} 100"></circle>
          </svg>
          <div class="progress-ring-label"><b>${done}/${total}</b>${ob && ob.completed ? "全部完成" : "已完成"}</div>
          <div class="start-note">${ob && ob.completed ? "引导已完成" : `还剩 ${total - done} 步`}</div>
        </div>
      </div>
    </section>
    ${preflightCard()}
    <div class="split">
      <div class="card">
        <div class="card-head">
          <div><div class="card-title">首次使用清单</div><div class="card-sub">状态由真实凭证、项目、构建与部署记录推导</div></div>
          <div class="right"><span class="badge ${ob && ob.completed ? "ok" : "ai"}">快速开始 ${done}/${total}</span></div>
        </div>
        <div class="card-body">${startChecklist(ob)}</div>
      </div>
      <div class="stack">
        ${demoCard()}
        <div class="card">
          <div class="card-head"><div class="card-title">卡在哪一步？</div></div>
          <div class="card-body">
            <div class="summary-list">
              <div class="summary-row"><b>不知道 token 怎么建</b><span><button class="help-inline-link" type="button" data-action="open-help" data-tab="start">打开帮助 · 快速开始</button></span></div>
              <div class="summary-row"><b>看不懂概念</b><span><button class="help-inline-link" type="button" data-action="open-help" data-tab="concept">空间 / 项目 / target / digest</button></span></div>
              <div class="summary-row"><b>报错了</b><span><button class="help-inline-link" type="button" data-action="open-help" data-tab="error">按错误码查解决步骤</button></span></div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>`;
}


function showLogin() {
  cleanupView();
  state.user = null;
  $("#app-panel").hidden = true;
  $("#invite-panel").hidden = true;
  $("#reset-panel").hidden = true;
  $("#login-panel").hidden = false;
  $("#login-password").value = "";
  $("#logout").hidden = true;
  $("#change-password").hidden = true;
  state.reset = null;
}

function showApp() {
  $("#login-panel").hidden = true;
  $("#invite-panel").hidden = true;
  $("#reset-panel").hidden = true;
  $("#app-panel").hidden = false;
}

function setSpaceLabels() {
  const userLabel = state.user ? (state.user.display_name || state.user.email) : "fast-cicd";
  const spaceLabel = state.space ? `${state.space.name} · ${state.space.role || "member"}` : "未选择空间";
  const whoLabel = state.user ? `${state.user.display_name || ""} <${state.user.email}>` : "";
  for (const [id, label] of [["#side-user", userLabel], ["#side-space", spaceLabel], ["#who", whoLabel]]) {
    const node = $(id);
    node.textContent = label;
    node.dataset.full = label;
    node.removeAttribute("title");
  }
}

function renderSpaceSelect() {
  const select = $("#space-select");
  select.replaceChildren();
  for (const space of state.spaces) {
    const opt = document.createElement("option");
    opt.value = space.id;
    opt.textContent = `${space.name} · ${space.role || "member"}`;
    opt.selected = state.space && state.space.id === space.id;
    select.append(opt);
  }
  const selected = select.selectedOptions[0];
  if (selected) select.dataset.full = selected.textContent;
}

async function loadMe() {
  const me = await api("/me");
  state.user = me.user;
  state.spaces = me.spaces || [];
  $("#logout").hidden = false;
  $("#change-password").hidden = false;
  const version = await api("/version").catch(() => null);
  if (version && version.version) {
    state.serverVersion = version.version;
    $("#version").textContent = `v${version.version}`;
  }
  const navUsers = $("#nav-users");
  if (navUsers) navUsers.hidden = !(state.user && state.user.is_platform_admin);
  const navPlatform = $("#nav-platform");
  if (navPlatform) navPlatform.hidden = !(state.user && state.user.is_platform_admin);
  const navSystem = $("#nav-system");
  if (navSystem) navSystem.hidden = !(state.user && state.user.is_platform_admin);
  const saved = localStorage.getItem("fc.space");
  const space = state.spaces.find((item) => item.id === saved) || state.spaces[0];
  if (!space) {
    showApp();
    setSpaceLabels();
    renderSpaceSelect();
    $("#page").innerHTML = emptyState("没有可访问的空间", "请联系空间 owner 授予成员权限。");
    return;
  }
  await selectSpace(space);
}

async function selectSpace(space) {
  const me = await api(`/me?space_id=${encodeURIComponent(space.id)}`);
  state.user = me.user;
  state.role = me.role || null;
  state.permissions = new Set(me.permissions || []);
  state.space = { ...space, role: state.role ? state.role.name : space.role, permissions: me.permissions || [] };
  localStorage.setItem("fc.space", space.id);
  state.details = {};
  state.deps = {};
  state.projectImages = {};
  state.projectRefs = {};
  state.projectEnvironments = {};
  state.projectApprovals = {};
  state.projectPreviews = {};
  state.projectWebhooks = {};
  state.buildDrafts = {};
  state.dockerScan = null;
  state.loadedAt = { details: {}, deps: {} };
  state.spec = null;
  state.specRaw = null;
  state.evidence = null;
  state.validation = null;
  state.plan = null;
  state.planState = null;
  state.wizard = null;
  state.buildData = null;
  cleanupView();
  renderSpaceSelect();
  setSpaceLabels();
  applyNavPermissions();
  await loadBase();
}

async function refreshSpaceData() {
  if (!state.space) return;
  const current = state.spaces.find((item) => item.id === state.space.id) || state.space;
  await selectSpace(current);
  await route();
}

// 重新请求 /me?space_id，重建权限与导航；角色被调整后不能继续显示旧按钮。
async function reloadSpaceIdentity() {
  if (!state.space) return;
  const me = await api(`/me?space_id=${encodeURIComponent(state.space.id)}`);
  state.user = me.user;
  state.spaces = me.spaces || state.spaces;
  state.role = me.role || null;
  state.permissions = new Set(me.permissions || []);
  const entry = state.spaces.find((item) => item.id === state.space.id);
  state.space = { ...(entry || state.space), role: state.role ? state.role.name : entry && entry.role, permissions: me.permissions || [] };
  renderSpaceSelect();
  setSpaceLabels();
  applyNavPermissions();
}

async function loadBase() {
  if (!state.space) return;
  const sid = state.space.id;
  state.errors = {};
  const tasks = [];
  if (can("credential.read")) tasks.push({ name: "credentials", request: api(`/spaces/${sid}/credentials`), reset: () => { state.creds = []; }, set: (v) => { state.creds = v.items || []; } });
  if (can("target.read")) tasks.push({ name: "targets", request: api(`/spaces/${sid}/targets`), reset: () => { state.targets = []; }, set: (v) => { state.targets = v.items || []; } });
  if (can("project.read")) tasks.push({ name: "projects", request: api(`/spaces/${sid}/projects`), reset: () => { state.projects = []; }, set: (v) => { state.projects = v.items || []; } });
  if (can("member.read")) tasks.push({ name: "members", request: api(`/spaces/${sid}/members`), reset: () => { state.members = []; }, set: (v) => { state.members = v.items || []; } });
  if (can("role.read")) tasks.push({ name: "roles", request: api(`/spaces/${sid}/roles`), reset: () => { state.roles = []; }, set: (v) => { state.roles = v.items || []; } });
  if (can("audit.read")) tasks.push({ name: "audit", request: api(`/spaces/${sid}/audit-events?limit=20`), reset: () => { state.audit = []; }, set: (v) => { state.audit = v.items || []; } });
  if (can("space.read")) tasks.push({ name: "onboarding", request: api(`/spaces/${sid}/onboarding`), reset: () => { state.onboarding = null; }, set: (v) => { state.onboarding = v; } });
  if (can("member.read")) {
    tasks.push({ name: "invitations", request: api(`/spaces/${sid}/invitations`), reset: () => { state.invitations = []; }, set: (v) => { state.invitations = v.items || []; } });
  } else {
    state.invitations = [];
  }
  const results = await Promise.allSettled(tasks.map((task) => task.request));
  results.forEach((result, index) => {
    if (result.status === "fulfilled") {
      tasks[index].set(result.value);
    } else {
      state.errors[tasks[index].name] = result.reason.message;
      tasks[index].reset();
    }
  });
}

function cleanupView() {
  if (state.events) { state.events.close(); state.events = null; }
  if (state.depTimer) { clearTimeout(state.depTimer); state.depTimer = null; }
  if (state.planTimer) { clearInterval(state.planTimer); state.planTimer = null; }
  if (state.selfTimer) { clearTimeout(state.selfTimer); state.selfTimer = null; }
  if (state.selfCountdown) { clearInterval(state.selfCountdown); state.selfCountdown = null; }
  closeDrawer();
  closeModal();
}

// ---------- 路由 ----------
const ROUTE_PERMISSIONS = {
  overview: "space.read",
  start: "space.read",
  projects: "project.read",
  project: "project.read",
  builds: "build.read",
  build: "build.read",
  deployments: "deployment.read",
  deployment: "deployment.read",
  deploy: "deployment.create",
  resources: null,
  settings: null,
  credentialsNew: null,
};

function applyNavPermissions() {
  for (const item of $$(".nav-item[data-perm]")) {
    item.hidden = !can(item.dataset.perm) || (item.dataset.route === "start" && onboardingFinished(state.onboarding));
  }
  const groups = $$(".nav-group");
  groups.forEach((group) => {
    let node = group.nextElementSibling;
    let visible = false;
    while (node && !node.classList.contains("nav-group")) {
      if (node.classList.contains("nav-item") && !node.hidden) visible = true;
      node = node.nextElementSibling;
    }
    group.hidden = !visible;
  });
}

function requiredPermission(route) {
  if (route.name === "credentialsNew") return canAny(["credential.create_private", "credential.create_shared"]) ? null : "credential.create_private";
  if (route.name === "resources") return canAny(["credential.read", "target.read"]) ? null : (route.tab === "targets" ? "target.read" : "credential.read");
  if (route.name === "settings") {
    if (route.tab === "platform" || route.tab === "system" || route.tab === "users") return "__platform_admin__";
    if (route.tab === "cli") return null;
    return {
      members: "member.read", roles: "role.read", runners: "runner.read",
      audit: "audit.read", space: "space.read", notifications: "notification.read",
    }[route.tab] || "space.read";
  }
  if (route.name === "project") {
    if (route.tab === "builds") return "build.read";
    if (route.tab === "deployments") return "deployment.read";
    if (route.tab === "cluster") return "deployment.read";
    if (route.tab === "data_tasks") return "data_task.read";
    return "project.read";
  }
  return ROUTE_PERMISSIONS[route.name] || null;
}

function forbiddenPage(permission) {
  if (permission === "__platform_admin__") {
    return `<div class="stack">${notice("warn", "此页面仅平台管理员可见。")}${emptyState("403 · 需要平台管理员", "系统配置与平台升级不属于空间角色权限，请联系平台管理员。", `<a class="btn" href="#/overview">返回概览</a>`)}</div>`;
  }
  return `<div class="stack">${emptyState("403 · 权限不足", permissionTip(permission), `<a class="btn" href="#/overview">返回概览</a>`)}${notice("info", "页面不会发起该页 API 请求；服务端仍会独立校验权限，隐藏入口不等于安全边界。")}</div>`;
}

function parseRoute() {
  const raw = (location.hash || "#/overview").slice(1);
  const [path, queryString] = raw.split("?");
  const segments = path.split("/").filter(Boolean);
  const query = new URLSearchParams(queryString || "");
  const [first, second, third] = segments;
  if (!first || first === "overview") return { name: "overview", query };
  if (first === "start") return { name: "start", query };
  if (first === "credentials" && second === "new") return { name: "credentialsNew", provider: third || "", query };
  if (first === "projects") {
    if (!second) return { name: "projects", query };
    return { name: "project", id: second, tab: third || "overview", query };
  }
  if (first === "builds") {
    if (!second) return { name: "builds", query };
    return { name: "build", id: second, query };
  }
  if (first === "deployments") {
    if (!second) return { name: "deployments", query };
    return { name: "deployment", id: second, query };
  }
  if (first === "deploy") return { name: "deploy", query };
  if (first === "cli" && second === "authorize") return { name: "cliAuthorize", code: query.get("code") || "", query };
  if (first === "invite" && second) return { name: "invite", token: second, query };
  if (first === "reset-password" && second) return { name: "reset-password", token: second, query };
  if (first === "resources") return { name: "resources", tab: second || "credentials", query };
  if (first === "settings") return { name: "settings", tab: second || "members", query };
  return { name: "overview", unknown: true, query };
}

function navigate(hash) {
  if (location.hash === hash) {
    route();
  } else {
    location.hash = hash;
  }
}

function setCrumbs(route) {
  const crumb = (parts) => parts
    .map((part, i) => (i === parts.length - 1 ? `<span class="current">${esc(part)}</span>` : `<b>${esc(part)}</b>`))
    .join('<span class="sep">/</span>');
  let parts = ["工作台", "概览"];
  if (route.name === "start") parts = ["工作台", "快速开始"];
  if (route.name === "credentialsNew") parts = ["资源", "凭证与仓库", "连接代码源"];
  if (route.name === "projects") parts = ["工作台", "项目"];
  if (route.name === "project") {
    const project = projectOf(route.id);
    parts = ["项目", project ? project.name : "项目", { overview: "概览", builds: "构建", deployments: "部署", cluster: "YAML / 日志", data_tasks: "数据任务", settings: "设置" }[route.tab] || route.tab];
  }
  if (route.name === "builds") parts = ["工作台", "构建"];
  if (route.name === "build") parts = ["构建", route.id.slice(0, 8)];
  if (route.name === "deployments") parts = ["工作台", "部署"];
  if (route.name === "deployment") parts = ["部署", route.id.slice(0, 8)];
  if (route.name === "deploy") parts = ["部署", "新建部署"];
  if (route.name === "cliAuthorize") parts = ["CLI 授权"];
  if (route.name === "resources") parts = ["资源", route.tab === "targets" ? "K8s 目标" : "凭证与仓库"];
  if (route.name === "settings") parts = ["设置与审计", { members: "成员", roles: "角色", runners: "执行器", cli: "CLI 接入", audit: "审计", notifications: "通知", space: "空间设置", users: "用户", platform: "平台升级", system: "系统配置" }[route.tab] || route.tab];
  $("#crumbs").innerHTML = crumb(parts);
  const current = $("#crumbs .current");
  if (current) {
    current.removeAttribute("title");
    if (route.name === "build" || route.name === "deployment") current.dataset.full = route.id;
    else delete current.dataset.full;
  }
}

function setActiveNav(route) {
  const group = { start: "start", overview: "overview", projects: "projects", project: "projects", builds: "builds", build: "builds", deployments: "deployments", deployment: "deployments", deploy: "deployments", resources: "resources", credentialsNew: "resources", settings: "settings" }[route.name];
  for (const item of $$(".nav-item")) {
    const target = item.dataset.route;
    const exact = route.name === "resources" ? item.getAttribute("href").endsWith(`/${route.tab}`) : route.name === "settings" ? item.getAttribute("href").endsWith(`/${route.tab}`) : true;
    const active = target === group && exact;
    item.classList.toggle("active", active);
    if (active) item.setAttribute("aria-current", "page");
    else item.removeAttribute("aria-current");
  }
}

function loadingPage() {
  return `<div class="stack"><div class="skeleton"></div><div class="skeleton"></div><div class="skeleton"></div></div>`;
}

async function route() {
  let parsed = parseRoute();
  if (parsed.unknown) {
    history.replaceState(null, "", "#/overview");
    parsed = { name: "overview", query: new URLSearchParams() };
  }
  if (parsed.name === "invite") {
    await openInvite(parsed.token);
    return;
  }
  if (parsed.name === "reset-password") {
    openResetPassword(parsed.token);
    return;
  }
  if (!state.user) return;
  state.route = parsed;
  const seq = ++state.seq;
  cleanupView();
  setCrumbs(parsed);
  setActiveNav(parsed);
  closeNav();
  const required = requiredPermission(parsed);
  if (required === "__platform_admin__" && !(state.user && state.user.is_platform_admin)) {
    $("#page").innerHTML = forbiddenPage(required);
    return;
  }
  if (required && required !== "__platform_admin__" && !can(required)) {
    $("#page").innerHTML = forbiddenPage(required);
    return;
  }
  $("#page").innerHTML = loadingPage();
  try {
    await loadRouteData(parsed);
  } catch (err) {
    if (seq === state.seq) toast(err.message, "err");
  }
  if (seq !== state.seq) return;
  renderCurrent();
}

async function loadRouteData(route) {
  if (route.name === "cliAuthorize") { await loadCliAuthRequest(route.code || ""); return; }
  if (route.name === "start" || route.name === "credentialsNew") { await loadOnboarding(); return; }
  if (route.name === "overview") { await loadRecent(); return; }
  if (route.name === "project") {
    await loadProjectDetail(route.id);
    const tasks = [loadProjectDeps(route.id), loadProjectImages(route.id)];
    if (route.tab === "builds" || route.tab === "settings") tasks.push(loadProjectRefs(route.id));
    if (route.tab === "settings" && can("project.read")) tasks.push(loadProjectWebhook(route.id).catch(() => {}));
    if (can("project.read")) tasks.push(loadProjectEnvironments(route.id).catch(() => {}));
    if (route.tab === "settings" && can("project.read")) tasks.push(loadProjectAutoDeployRules(route.id).catch(() => {}));
    if (route.tab === "settings" && can("notification.read")) tasks.push(loadProjectNotifications(route.id).catch(() => {}));
    if (can("project.read")) tasks.push(loadProjectPreviews(route.id).catch(() => {}));
    if (route.tab === "data_tasks" && can("data_task.read")) tasks.push(loadProjectDataTasks(route.id).catch(() => {}));
    if (can("deployment.read")) tasks.push(loadProjectApprovals(route.id).catch(() => {}));
    await Promise.all(tasks);
    return;
  }
  if (route.name === "builds") { await loadAllBuilds(); return; }
  if (route.name === "build") { await loadBuild(route.id); return; }
  if (route.name === "deployments") { await loadAllDeps(); return; }
  if (route.name === "deployment") {
    const loaded = await loadDeployment(route.id);
    // 实时状态读集群可能较慢或失败；详情先渲染，状态由 afterRender 异步补全。
    if (loaded && loaded.deployment && loaded.deployment.status === "FAILED") {
      loadDeploymentDiagnostics(route.id, false).catch(() => {});
    }
    return;
  }
  if (route.name === "deploy") {
    await Promise.all([initWizard(route.query), loadAIStatus()]);
    if (route.query.get("demo") === "1" && state.wizard && state.wizard.buildId && !state.wizard.raw) {
      await autoDemoWizard();
    }
  }
  if (route.name === "settings" && route.tab === "platform") { await loadSelf(); }
  if (route.name === "settings" && route.tab === "system" && state.user && state.user.is_platform_admin) { await loadSystemSettings(); }
  if (route.name === "settings" && route.tab === "users" && state.user && state.user.is_platform_admin) { await loadAdminUsers(); }
  if (route.name === "settings" && route.tab === "runners" && can("runner.read")) { await loadRunners(); }
  if (route.name === "settings" && route.tab === "notifications" && can("notification.read")) { await loadNotifications(); }
  if (route.name === "settings" && route.tab === "cli") {
    await Promise.allSettled([
      loadMyAgentTokens(),
      can("agent_token.read") ? loadAgentTokens() : Promise.resolve(),
    ]);
  }
}

function renderCurrent() {
  if (!state.user) return;
  const route = state.route;
  let html = "";
  switch (route.name) {
    case "start": html = renderStart(); break;
    case "credentialsNew": html = renderStart(); break;
    case "overview": html = renderOverview(); break;
    case "projects": html = renderProjects(); break;
    case "project": html = renderProject(route); break;
    case "builds": html = renderBuilds(); break;
    case "build": html = renderBuild(route); break;
    case "deployments": html = renderDeployments(); break;
    case "deployment": html = renderDeployment(route); break;
    case "deploy": html = renderWizard(); break;
    case "resources": html = renderResources(route); break;
    case "cliAuthorize": html = renderCliAuthorize(); break;
    case "settings": html = renderSettings(route); break;
    default: html = renderOverview();
  }
  $("#page").innerHTML = html;
  document.body.dataset.route = route.name;
  afterRender(route);
}

// ---------- 数据加载 ----------
function projectOf(id) {
  return state.projects.find((project) => project.id === id) || null;
}

function detailOf(id) {
  const entry = state.details[id];
  return entry ? entry.data : null;
}

async function loadProjectDetail(id, force = false) {
  const at = state.loadedAt.details[id] || 0;
  if (!force && state.details[id] && Date.now() - at < 8000) return state.details[id].data;
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${id}`);
    state.details[id] = { data, at: Date.now() };
    state.loadedAt.details[id] = Date.now();
    return data;
  } catch (err) {
    state.errors[`project:${id}`] = err.message;
    throw err;
  }
}

function projectImagesOf(id) {
  const entry = state.projectImages[id];
  return (entry && entry.items) || [];
}

async function loadProjectImages(id, force = false) {
  const entry = state.projectImages[id];
  if (!force && entry && Date.now() - entry.at < 8000) return entry;
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${id}/images`);
    const next = { items: data.items || [], at: Date.now() };
    state.projectImages[id] = next;
    return next;
  } catch (err) {
    const next = { items: [], at: Date.now(), error: err.message };
    state.projectImages[id] = next;
    return next;
  }
}

async function loadProjectDeps(id, force = false) {
  const at = state.loadedAt.deps[id] || 0;
  if (!force && state.deps[id] && Date.now() - at < 8000) return state.deps[id];
  const data = await api(`/spaces/${state.space.id}/projects/${id}/deployments`);
  const entry = { items: data.items || [], at: Date.now() };
  state.deps[id] = entry;
  state.loadedAt.deps[id] = Date.now();
  return entry;
}

async function loadProjectRefs(id, force = false) {
  const entry = state.projectRefs[id];
  if (!force && entry && Date.now() - entry.at < 60000) return entry;
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${id}/refs`);
    const next = {
      items: data.items || [],
      tags: data.tags || [],
      default_branch: data.default_branch || "",
      error: "",
      at: Date.now(),
    };
    state.projectRefs[id] = next;
    return next;
  } catch (err) {
    const next = {
      items: (entry && entry.items) || [],
      tags: (entry && entry.tags) || [],
      default_branch: (entry && entry.default_branch) || "",
      error: err.message || "加载分支列表失败",
      at: Date.now(),
    };
    state.projectRefs[id] = next;
    return next;
  }
}

async function loadRecent() {
  const projects = state.projects.slice(0, 6);
  await Promise.allSettled(projects.map((project) => loadProjectDetail(project.id)));
  await Promise.allSettled(projects.map((project) => loadProjectDeps(project.id)));
}

async function loadAllBuilds(force = false) {
  await Promise.allSettled(state.projects.map((project) => loadProjectDetail(project.id, force)));
}

async function loadAllDeps(force = false) {
  await Promise.allSettled(state.projects.map((project) => loadProjectDeps(project.id, force)));
}

function allBuilds() {
  const rows = [];
  for (const project of state.projects) {
    const data = detailOf(project.id);
    for (const build of (data && data.builds) || []) {
      rows.push({ ...build, _project: project, _source_connection: (data && data.source_connection) || null });
    }
  }
  return rows.sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
}

function allDeps() {
  const rows = [];
  for (const project of state.projects) {
    const entry = state.deps[project.id];
    for (const dep of (entry && entry.items) || []) {
      rows.push({ ...dep, _project: project });
    }
  }
  return rows.sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
}

async function loadBuild(id, force = false) {
  if (!force && state.buildData && state.buildData.id === id && Date.now() - state.buildData.at < 4000) return state.buildData.data;
  const data = await api(`/builds/${id}`);
  state.buildData = { id, data, at: Date.now() };
  return data;
}

async function loadDeployment(id, force = false) {
  if (!force && state.deployment && state.deployment.id === id && Date.now() - state.deployment.at < 2000) return state.deployment.data;
  const data = await api(`/deployments/${id}`);
  state.deployment = { id, data, at: Date.now() };
  return data;
}

// 集群实时状态：Deployment 副本/就绪、Pod 列表与 namespace 事件。
function depStatusFor(id) {
  return state.depStatus && state.depStatus.id === id ? state.depStatus : null;
}

async function loadDeploymentStatus(id, force = false) {
  const cur = depStatusFor(id);
  if (!force && cur && cur.at && Date.now() - cur.at < 5000) return cur.data;
  if (!force && cur && cur.pending) return cur.data;
  state.depStatus = { id, data: cur ? cur.data : null, error: "", pending: true, at: cur ? cur.at : 0 };
  renderCurrent();
  try {
    const data = await api(`/deployments/${id}/status`);
    if (depStatusFor(id)) state.depStatus = { id, data, error: "", pending: false, at: Date.now() };
    return data;
  } catch (err) {
    if (depStatusFor(id)) state.depStatus = { id, data: cur ? cur.data : null, error: err.message || "读取实时状态失败", pending: false, at: Date.now() };
    throw err;
  } finally {
    if (isDeploymentContext(id)) renderCurrent();
  }
}

async function refreshDeploymentStatus(id) {
  try {
    await loadDeploymentStatus(id, true);
  } catch { /* 错误在运行状态卡片内展示 */ }
}

function ensureDeploymentStatus(id) {
  const cur = depStatusFor(id);
  if (cur && (cur.pending || (cur.at && Date.now() - cur.at < 5000))) return;
  loadDeploymentStatus(id, false).catch(() => {});
}

// 故障诊断：实时状态 + 事件 + 问题 Pod 日志与启发式建议。
function depDiagnosticsFor(id) {
  return state.depDiagnostics && state.depDiagnostics.id === id ? state.depDiagnostics : null;
}

async function loadDeploymentDiagnostics(id, force = false) {
  const cur = depDiagnosticsFor(id);
  if (!force && cur && cur.pending) return cur.data;
  if (!force && cur && cur.at && Date.now() - cur.at < 15000) return cur.data;
  state.depDiagnostics = { id, data: cur ? cur.data : null, error: "", pending: true, at: cur ? cur.at : 0 };
  renderCurrent();
  try {
    const data = await api(`/deployments/${id}/diagnostics`);
    if (depDiagnosticsFor(id)) state.depDiagnostics = { id, data, error: "", pending: false, at: Date.now() };
    return data;
  } catch (err) {
    if (depDiagnosticsFor(id)) state.depDiagnostics = { id, data: cur ? cur.data : null, error: err.message || "生成诊断失败", pending: false, at: Date.now() };
    throw err;
  } finally {
    if (state.route && state.route.name === "deployment" && state.route.id === id) renderCurrent();
  }
}

// 单个 Pod 的日志是纯文本，走独立的 fetch（api() 只解析 JSON）。
async function fetchPodLogs(id, pod, container, previous) {
  const query = new URLSearchParams();
  if (container) query.set("container", container);
  if (previous) query.set("previous", "1");
  query.set("tail", "500");
  const res = await fetch(`/api/v1/deployments/${encodeURIComponent(id)}/pods/${encodeURIComponent(pod)}/logs?${query.toString()}`, { credentials: "same-origin" });
  const text = await res.text();
  if (!res.ok) {
    let message = `读取日志失败（HTTP ${res.status}）`;
    try {
      const data = JSON.parse(text);
      if (data && data.error && data.error.message) message = data.error.message;
    } catch { /* 纯文本错误体 */ }
    throw new Error(message);
  }
  return text;
}

// 读取纯文本接口（YAML 等），失败时解析 JSON 错误体。
async function fetchText(path) {
  const res = await fetch(`/api/v1${path}`, { credentials: "same-origin" });
  const text = await res.text();
  if (res.status === 401) {
    showLogin();
    throw new Error("登录已过期，请重新登录");
  }
  if (!res.ok) {
    let message = `请求失败（HTTP ${res.status}）`;
    try {
      const data = JSON.parse(text);
      if (data && data.error && data.error.message) message = data.error.message;
    } catch { /* 纯文本错误体 */ }
    throw new Error(message);
  }
  return text;
}

function isDeploymentContext(id) {
  if (!state.route) return false;
  if (state.route.name === "deployment" && state.route.id === id) return true;
  if (state.route.name === "project" && state.route.tab === "cluster") {
    const selected = state.projectCluster[state.route.id];
    return Boolean(selected && selected.deploymentId === id);
  }
  return false;
}

function deploymentYamlFor(id) {
  return state.deploymentYaml && state.deploymentYaml.id === id ? state.deploymentYaml : null;
}

function liveManifestUrl(id) {
  return `/api/v1/deployments/${encodeURIComponent(id)}/live-manifest`;
}

// 读取部署 YAML：live 为集群当前对象（/live-manifest），manifest 为部署时保存的渲染清单（/manifest）。
async function loadDeploymentYaml(id, mode, force = false) {
  const cur = deploymentYamlFor(id);
  const nextMode = mode || (cur && cur.mode) || "live";
  if (!force && cur && cur.mode === nextMode && cur.pending) return cur.text;
  if (!force && cur && cur.mode === nextMode && cur.at && Date.now() - cur.at < 10000) return cur.text;
  const keepText = cur && cur.mode === nextMode ? cur.text : "";
  state.deploymentYaml = { id, mode: nextMode, text: keepText, error: "", pending: true, at: cur ? cur.at : 0 };
  renderCurrent();
  try {
    const path = nextMode === "live"
      ? `/deployments/${encodeURIComponent(id)}/live-manifest`
      : `/deployments/${encodeURIComponent(id)}/manifest`;
    const text = await fetchText(path);
    if (deploymentYamlFor(id)) state.deploymentYaml = { id, mode: nextMode, text, error: "", pending: false, at: Date.now() };
    return text;
  } catch (err) {
    if (deploymentYamlFor(id)) {
      state.deploymentYaml = { id, mode: nextMode, text: keepText, error: err.message || "读取 YAML 失败", pending: false, at: Date.now() };
    }
    throw err;
  } finally {
    if (isDeploymentContext(id)) renderCurrent();
  }
}

function ensureDeploymentYaml(id, mode) {
  const cur = deploymentYamlFor(id);
  const nextMode = mode || (cur && cur.mode) || "live";
  if (cur && cur.id === id && cur.mode === nextMode && (cur.pending || (cur.at && Date.now() - cur.at < 10000))) return;
  loadDeploymentYaml(id, nextMode, false).catch(() => {});
}

// showArtifactAttestation 展示镜像产物的平台签名证明、验签结果与 SBOM。
// 证明可用于审计追溯与外部离线验签（公钥由 /api/v1/supply-chain/public-key 提供）。
async function showArtifactAttestation(buildId, artifactId) {
  const data = await api(`/builds/${buildId}/artifacts/${artifactId}/attestation`);
  const att = data.attestation || {};
  const sbom = data.sbom;
  const statusLabel = att.status === "VERIFIED" ? "验签通过" : att.status === "INVALID" ? "验签失败" : "尚未签名";
  const status = att.status === "VERIFIED" ? "ok" : att.status === "INVALID" ? "err" : "warn";
  const payloadText = att.payload ? JSON.stringify(att.payload, null, 2) : "—";
  const sbomText = sbom && sbom.content ? JSON.stringify(sbom.content, null, 2) : "";
  openModal("供应链证明", `
    <div class="stack">
      ${notice(status, `${statusLabel}${att.reason ? `：${esc(att.reason)}` : ""}`)}
      <div class="meta-grid">
        <div class="meta-item"><div class="m-label">签名算法</div><div class="m-value">${esc(att.algorithm || "—")}</div></div>
        <div class="meta-item"><div class="m-label">密钥 ID</div><div class="m-value mono-wrap">${esc(att.key_id || "—")}</div></div>
        <div class="meta-item"><div class="m-label">签名时间</div><div class="m-value">${esc(fmtTime(att.signed_at))}</div></div>
        <div class="meta-item"><div class="m-label">载荷摘要</div><div class="m-value mono-wrap">${esc(att.payload_digest || "—")}</div></div>
        <div class="meta-item"><div class="m-label">公钥指纹</div><div class="m-value mono-wrap">${esc(att.fingerprint || "—")}</div></div>
        <div class="meta-item"><div class="m-label">SBOM</div><div class="m-value">${sbom ? `${esc(sbom.format || "cyclonedx-json")} · ${esc(sbom.component_count || 0)} 个组件` : "未生成"}</div></div>
      </div>
      <details class="advanced" open><summary>签名载荷</summary><div class="advanced-body"><pre class="log">${esc(payloadText)}</pre></div></details>
      ${att.signature ? `<details class="advanced"><summary>签名值（Base64）</summary><div class="advanced-body"><pre class="log">${esc(att.signature)}</pre></div></details>` : ""}
      ${att.public_key ? `<details class="advanced"><summary>验证公钥（Ed25519 / Base64）</summary><div class="advanced-body"><pre class="log">${esc(att.public_key)}</pre></div></details>` : ""}
      ${sbom ? `<details class="advanced"><summary>SBOM 内容（${esc(sbom.digest || "无摘要")}）</summary><div class="advanced-body"><pre class="log">${esc(sbomText)}</pre></div></details>` : ""}
    </div>`, `<button class="btn" type="button" data-action="close-modal">关闭</button>`);
}

async function showPodLogs(id, pod, container, previous) {
  try {
    const text = await fetchPodLogs(id, pod, container, previous);
    state.podLog = { deploymentId: id, pod, container, previous, error: "", text: text || "（该容器当前没有日志输出）", at: Date.now() };
  } catch (err) {
    state.podLog = { deploymentId: id, pod, container, previous, error: err.message || "读取日志失败", text: "", at: Date.now() };
  }
  renderCurrent();
}

// 共用：每个 Pod 的日志入口按钮（按容器分别提供，重启过的 Pod 可看上一次崩溃日志）。
function podLogButtons(depId, pod) {
  const buttons = (pod.containers || []).map((c) => `<button class="btn sm primary" type="button" data-action="pod-logs" data-id="${esc(depId)}" data-pod="${esc(pod.name)}" data-container="${esc(c.name)}">查看日志 · ${esc(c.name)}</button>`);
  if ((pod.restarts || 0) > 0 && (pod.containers || []).length) {
    const first = pod.containers[0];
    buttons.push(`<button class="btn sm" type="button" data-action="pod-logs" data-id="${esc(depId)}" data-pod="${esc(pod.name)}" data-container="${esc(first.name)}" data-previous="1">上次崩溃 · ${esc(first.name)}</button>`);
  }
  if (!buttons.length && pod.name) {
    buttons.push(`<button class="btn sm primary" type="button" data-action="pod-logs" data-id="${esc(depId)}" data-pod="${esc(pod.name)}">查看日志</button>`);
  }
  return buttons.join(" ") || `<span class="hint">等待容器启动</span>`;
}

// 共用：集群 YAML 卡片（集群实时对象 / 部署时保存的渲染清单，可切换、刷新、复制、新窗口打开）。
function deploymentYamlCard(dep) {
  const yaml = deploymentYamlFor(dep.id);
  const mode = (yaml && yaml.mode) || "live";
  const pending = !!(yaml && yaml.pending);
  const error = yaml && yaml.error ? yaml.error : "";
  const text = yaml && yaml.text ? yaml.text : "";
  const isLive = mode === "live";
  const openUrl = isLive ? liveManifestUrl(dep.id) : `/api/v1/deployments/${encodeURIComponent(dep.id)}/manifest`;
  const body = pending
    ? `<p class="hint">正在读取${isLive ? "集群中的对象" : "部署时保存的渲染清单"}…</p>`
    : error
      ? `${notice("warn", `读取 YAML 失败：${esc(error)}`)}${text ? `<pre class="log tall">${esc(text)}</pre>` : ""}`
      : text
        ? `<pre class="log tall">${esc(text)}</pre>`
        : `<p class="hint">点击「刷新」读取 YAML。</p>`;
  return `<div class="card" id="dep-yaml">
      <div class="card-head">
        <div><div class="card-title">集群 YAML</div><div class="card-sub">${isLive ? "来自集群当前对象：已隐藏 status / metadata.managedFields，Secret 值脱敏只保留键名" : "部署时保存并应用的渲染清单（applied manifest）"}</div></div>
        <div class="right">
          <button class="btn sm ${isLive ? "primary" : ""}" type="button" data-action="dep-yaml-mode" data-id="${esc(dep.id)}" data-mode="live">集群实时</button>
          <button class="btn sm ${!isLive ? "primary" : ""}" type="button" data-action="dep-yaml-mode" data-id="${esc(dep.id)}" data-mode="manifest">部署清单</button>
          <button class="btn sm" type="button" data-action="dep-yaml-refresh" data-id="${esc(dep.id)}" ${pending ? "disabled" : ""}>${pending ? "读取中…" : "刷新"}</button>
          <button class="btn sm" type="button" data-action="dep-yaml-copy" data-id="${esc(dep.id)}" ${text ? "" : "disabled"}>复制</button>
          <a class="btn sm" href="${openUrl}" target="_blank" rel="noreferrer">新窗口打开</a>
        </div>
      </div>
      <div class="card-body">${body}</div>
    </div>`;
}

// 共用：Pod 表格 + 清晰日志入口 + 日志查看器。
function deploymentPodsLogCard(dep, opts = {}) {
  const statusState = depStatusFor(dep.id);
  const live = statusState && statusState.data ? (statusState.data.status || null) : null;
  const statusDryRun = Boolean(statusState && statusState.data && statusState.data.dry_run);
  const statusPending = !!(statusState && statusState.pending);
  const statusError = statusState && statusState.error ? statusState.error : "";
  const pods = live && live.pods && live.pods.length ? live.pods : (dep.pods || []);
  const rows = pods.map((pod) => [
    td(esc(pod.name), "mono"),
    td(esc(pod.phase || "—")),
    td(pod.ready ? `<span class="badge ok">Ready</span>` : `<span class="badge muted">NotReady</span>`),
    td(esc(String(pod.restarts || 0)), "col-optional"),
    td(esc(pod.node || "—"), "col-optional"),
    td(esc((pod.containers || []).map((c) => `${c.name}:${c.ready ? "ready" : (c.reason || "waiting")}${c.restart_count ? ` (重启 ${c.restart_count})` : ""}`).join(" · ") || "—"), "col-optional"),
    td(`<div class="actions">${podLogButtons(dep.id, pod)}</div>`, "right"),
  ]);
  const empty = statusPending
    ? "正在读取集群 Pod…"
    : live && !live.found
      ? "集群中还没有该 Deployment 的 Pod（可能尚未 apply 或已被删除）。"
      : "暂无 Pod 信息。可点击「刷新 Pod」重新读取集群状态。";
  const podLog = state.podLog && state.podLog.deploymentId === dep.id ? state.podLog : null;
  const logCard = podLog ? `<div class="card" id="pod-log-viewer">
      <div class="card-head">
        <div><div class="card-title">Pod 日志 · <span class="mono">${esc(podLog.pod)}</span>${podLog.container ? ` / ${esc(podLog.container)}` : ""}</div><div class="card-sub">最近 500 行${podLog.previous ? " · 上一次容器实例" : ""} · ${esc(fmtTime(podLog.at))}</div></div>
        <div class="right">
          <button class="btn sm" type="button" data-action="pod-log-copy" data-id="${esc(dep.id)}" ${podLog.error || !podLog.text ? "disabled" : ""}>复制</button>
          <button class="btn sm" type="button" data-action="pod-logs-close">关闭</button>
        </div>
      </div>
      <div class="card-body">${podLog.error ? notice("warn", `读取日志失败：${esc(podLog.error)}`) : `<pre class="log tall">${esc(podLog.text)}</pre>`}</div>
    </div>` : "";
  return `<div class="card" id="dep-pod-logs-card">
      <div class="card-head">
        <div><div class="card-title">${esc(opts.title || "Pod 与日志")}</div><div class="card-sub">${esc(opts.subtitle || "当前集群 Pod；点每行右侧「查看日志」读取最近 500 行，重启过的 Pod 还可查看上次崩溃日志")}</div></div>
        <div class="right">
          ${live ? `<span class="badge outline">${esc(live.namespace || dep.namespace || "")}</span>` : ""}
          <button class="btn sm" type="button" data-action="dep-status" data-id="${esc(dep.id)}" ${statusPending ? "disabled" : ""}>${statusPending ? "读取中…" : "刷新 Pod"}</button>
        </div>
      </div>
      <div class="card-body tight">
        ${statusDryRun ? notice("info", "dry-run 模式未访问集群，下面展示部署记录里的 Pod 快照。") : ""}
        ${statusError ? notice("warn", `读取集群实时状态失败：${esc(statusError)}。下方展示部署记录里的历史快照。`) : ""}
        ${table([th("Pod"), th("Phase"), th("Ready"), th("重启", "col-optional"), th("节点", "col-optional"), th("容器状态", "col-optional"), th("日志", "right")], rows, empty)}
      </div>
    </div>${logCard}`;
}

// ---------- 概览 ----------
function renderOverview() {
  const builds = allBuilds();
  const deps = allDeps();
  const succeeded = builds.filter((build) => build.status === "SUCCEEDED");
  const done = [
    state.targets.length > 0,
    state.projects.length > 0,
    succeeded.length > 0,
    deps.length > 0,
  ].filter(Boolean).length;

  const kpis = `<div class="kpis">
    <div class="kpi accent"><div class="k-label">项目</div><div class="k-value">${state.projects.length}</div><div class="k-note">当前空间可部署项目</div></div>
    <div class="kpi"><div class="k-label">K8s 目标</div><div class="k-value">${state.targets.length}</div><div class="k-note">namespace 级凭证</div></div>
    <div class="kpi"><div class="k-label">成功构建</div><div class="k-value">${succeeded.length}</div><div class="k-note">最近 ${builds.length} 次构建</div></div>
    <div class="kpi"><div class="k-label">部署记录</div><div class="k-value">${deps.length}</div><div class="k-note">含回滚产生的新 revision</div></div>
  </div>`;

  const buildRows = builds.slice(0, 6).map((build) => {
    const commitLink = sourceCommitLinkHtml(build._project, build._source_connection, build.commit_sha, "cell-title");
    const commitCell = commitLink
      ? `${commitLink}<div class="cell-sub">${esc(build._project.name)} · <a href="#/builds/${build.id}" data-full="${esc(build.id)}">${esc(build.id.slice(0, 8))}</a></div>`
      : `<a class="cell-title" href="#/builds/${build.id}" data-full="${esc(build.commit_sha || build.id)}">${esc(build.commit_sha ? build.commit_sha.slice(0, 8) : build.id.slice(0, 8))}</a><div class="cell-sub">${esc(build._project.name)}</div>`;
    return [
      td(commitCell),
      td(badge(build.status)),
      td(esc(build.ref || "—"), "mono col-optional"),
      td(esc(fmtDuration(build.started_at || build.created_at, build.finished_at)), "col-optional"),
      td(esc(fmtTime(build.created_at)), "col-optional"),
    ];
  });
  const depRows = deps.slice(0, 6).map((dep) => [
    td(`<a class="cell-title" href="#/deployments/${dep.id}">revision ${dep.revision}</a><div class="cell-sub">${esc(dep._project.name)}</div>`),
    td(badge(dep.status)),
    td(truncHtml(dep.image_digest, 19), "col-optional"),
    td(esc(fmtTime(dep.created_at)), "col-optional"),
  ]);

  const checklist = `<div class="checklist">
    ${checkItem(done >= 1, "创建 K8s 目标", "使用 namespace 级 SA token 或 kubeconfig，平台会做权限自检。", "#/resources/targets")}
    ${checkItem(done >= 2, "接入项目", "GitHub、自建 GitLab 或 SSH 路径，平台只读取源码快照。", "#/projects")}
    ${checkItem(done >= 3, "完成一次构建", "rootless BuildKit 构建并推送镜像，digest 以仓库回读为准。", "#/builds")}
    ${checkItem(done >= 4, "确认 AppSpec 并部署", "AI 补全字段，人工确认后生成不可变 DeployPlan。", "#/deploy")}
  </div>`;

  return `${pageHead(`概览`, `空间 <b>${esc(state.space ? state.space.name : "")}</b> 的资源与最近活动`, `
      <button class="btn" type="button" data-action="refresh">刷新</button>
      <button class="btn primary" type="button" data-action="deploy-new" ${disabledAttr(can("deployment.create"), "deployment.create")}>新建部署</button>
    `)}
    ${state.errors.projects ? notice("err", esc(state.errors.projects)) : ""}
    <div class="stack">
      ${kpis}
      <div class="grid g2">
        <div class="card">
          <div class="card-head"><div><div class="card-title">首次部署检查</div><div class="card-sub">按顺序完成即可跑通全链路</div></div><div class="right"><span class="badge ai">${done}/4</span></div></div>
          <div class="card-body">${checklist}</div>
        </div>
        <div class="card">
          <div class="card-head"><div><div class="card-title">快捷操作</div><div class="card-sub">常用入口</div></div></div>
          <div class="card-body">
            <div class="summary-list">
              <div class="summary-row"><b>接入项目</b><span><a href="#/projects">项目列表</a> · 创建并校验仓库与 Dockerfile</span></div>
              <div class="summary-row"><b>触发构建</b><span><a href="#/builds">构建列表</a> · 查看 SSE 日志与镜像 digest</span></div>
              <div class="summary-row"><b>生成部署</b><span><a href="#/deploy">部署向导</a> · AppSpec → 4 步确认 → DeployPlan</span></div>
              <div class="summary-row"><b>资源与权限</b><span><a href="#/resources/credentials">凭证</a> · <a href="#/resources/targets">K8s 目标</a></span></div>
              <div class="summary-row"><b>团队</b><span><a href="#/settings/members">成员与角色</a> · <a href="#/settings/audit">审计事件</a></span></div>
            </div>
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-head"><div><div class="card-title">最近部署</div><div class="card-sub">按创建时间倒序</div></div><div class="right"><a class="btn sm" href="#/deployments">全部部署</a></div></div>
        <div class="card-body tight">
          ${table([th("Revision"), th("状态"), th("镜像 digest", "col-optional"), th("时间", "col-optional")], depRows, "暂无部署记录，先完成一次构建与确认。")}
        </div>
      </div>

      <div class="card">
        <div class="card-head"><div><div class="card-title">最近构建</div><div class="card-sub">日志与产物在构建详情中查看</div></div><div class="right"><a class="btn sm" href="#/builds">全部构建</a></div></div>
        <div class="card-body tight">
          ${table([th("构建"), th("状态"), th("分支", "col-optional"), th("耗时", "col-optional"), th("时间", "col-optional")], buildRows, "暂无构建记录。")}
        </div>
      </div>
    </div>`;
}

function checkItem(done, title, hint, href) {
  return `<div class="check-item ${done ? "done" : ""}">
    <div class="check-dot">${done ? "✓" : "·"}</div>
    <div><b>${esc(title)}</b><span>${esc(hint)}</span></div>
    <a class="btn sm" href="${href}">前往</a>
  </div>`;
}

// ---------- 项目列表 ----------
function targetById(id) {
  if (!id) return null;
  return state.targets.find((target) => target.id === id) || null;
}

function targetLabel(id) {
  if (!id) return "未绑定";
  const target = targetById(id);
  return target ? `${target.name} · ${target.namespace || "—"}` : `目标 ${String(id).slice(0, 8)}（详情未读取）`;
}

function projectTargetOf(project) {
  return project ? targetById(project.target_id) : null;
}

function targetMeta(project) {
  const target = projectTargetOf(project);
  if (target) return `${target.name} · ${target.namespace || "—"}`;
  return project && project.target_id ? `目标 ${project.target_id.slice(0, 8)}（详情未读取）` : "未绑定";
}

function projectTags(project) {
  const tags = [];
  if (project.auto_deploy_enabled) tags.push("自动发布");
  if (project.webhook_enabled) tags.push("Webhook");
  if (project.preview_enabled) tags.push("PR 预览");
  if (project.deploy_window_enabled) tags.push("发布窗口");
  return tags;
}

function renderProjects() {
  const ls = listState("projects");
  const query = ls.q.trim().toLowerCase();
  const flag = ls.flag || "";
  const targetText = (project) => {
    const target = projectTargetOf(project);
    return target ? [target.name, target.namespace, target.api_server].join(" ") : "";
  };
  let items = state.projects.filter((project) => {
    const haystack = [project.name, project.image_repository, project.source_kind, project.repo_ref, project.dockerfile_path, targetText(project)].join(" ").toLowerCase();
    if (query && !haystack.includes(query)) return false;
    if (ls.status && project.status !== ls.status) return false;
    if (flag === "ready" && project.status !== "READY") return false;
    if (flag === "unbound" && project.target_id) return false;
    if (flag === "auto" && !project.auto_deploy_enabled) return false;
    if (flag === "webhook" && !project.webhook_enabled) return false;
    if (flag === "preview" && !project.preview_enabled) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(items, "projects");
  const statuses = [...new Set(state.projects.map((project) => project.status))];
  const readyCount = state.projects.filter((project) => project.status === "READY").length;
  const boundCount = state.projects.filter((project) => project.target_id).length;
  const autoCount = state.projects.filter((project) => project.auto_deploy_enabled).length;
  const webhookCount = state.projects.filter((project) => project.webhook_enabled).length;
  const previewCount = state.projects.filter((project) => project.preview_enabled).length;
  const kpis = `<div class="kpis">
    <div class="kpi accent"><div class="k-label">项目</div><div class="k-value">${state.projects.length}</div><div class="k-note">当前空间项目</div></div>
    <div class="kpi"><div class="k-label">已就绪</div><div class="k-value">${readyCount}</div><div class="k-note">${readyCount === state.projects.length ? "全部项目状态为 READY" : `${state.projects.length - readyCount} 个项目尚未就绪`}</div></div>
    <div class="kpi"><div class="k-label">已绑定目标</div><div class="k-value">${boundCount}</div><div class="k-note">${state.projects.length - boundCount ? `${state.projects.length - boundCount} 个项目未绑定 K8s 目标` : "全部项目已绑定 K8s 目标"}</div></div>
    <div class="kpi"><div class="k-label">自动发布</div><div class="k-value">${autoCount}</div><div class="k-note">Webhook ${webhookCount} · PR 预览 ${previewCount}</div></div>
  </div>`;
  const body = rows.map((project) => {
    const target = projectTargetOf(project);
    const tags = projectTags(project);
    const targetCell = project.target_id
      ? `<span class="cell-title">${esc(target ? target.name : project.target_id.slice(0, 8))}</span><div class="cell-sub mono">${esc(target ? (target.namespace || "—") : "namespace 未读取")}</div>`
      : `<span class="badge warn">未绑定目标</span>`;
    const deployAction = !can("deployment.create")
      ? `<button class="btn sm" type="button" disabled title="${esc(permissionTip("deployment.create"))}">部署</button>`
      : project.status === "READY" && project.target_id
        ? `<a class="btn sm primary" href="#/deploy?project=${project.id}">部署</a>`
        : `<button class="btn sm" type="button" disabled title="${esc(project.status !== "READY" ? "项目状态不是 READY，请先校验项目" : "请先在项目设置中绑定 K8s 目标")}">部署</button>`;
    return [
      td(`<a class="cell-title" href="#/projects/${project.id}">${esc(project.name)}</a><div class="cell-sub">${esc(project.repo_ref || project.id.slice(0, 8))}</div>`),
      td(targetCell),
      td(badge(project.status) + (tags.length ? `<div class="cell-sub">${tags.map((tag) => `<span class="badge outline">${esc(tag)}</span>`).join(" ")}</div>` : "")),
      td(`<span class="cell-title">${esc(sourceLabel(project.source_kind))}</span><div class="cell-sub mono">${esc(project.dockerfile_path || "Dockerfile")}</div>`, "col-optional"),
      td(`<span class="mono">${esc(project.image_repository || "—")}</span>`, "col-optional"),
      td(esc(fmtTime(project.updated_at)), "col-optional"),
      td(`<div class="actions">${can("build.read") ? `<a class="btn sm" href="#/projects/${project.id}/builds">构建</a>` : ""}<a class="btn sm" href="#/projects/${project.id}">详情</a>${deployAction}</div>`, "right"),
    ];
  });
  const filteredNote = items.length !== state.projects.length ? ` · 筛选命中 ${items.length} 个` : "";

  return `${pageHead("项目", "源码接入、Dockerfile 与镜像仓库配置", `
      <button class="btn" type="button" data-action="refresh">刷新</button>
      ${can("project.create") ? `<button class="btn primary" type="button" data-action="project-drawer">新建项目</button>` : `<span class="tip" title="${esc(permissionTip("project.create"))}">新建项目需要 project.create</span>`}
    `)}
    ${state.errors.projects ? notice("err", esc(state.errors.projects)) : ""}
    ${state.projects.length === 0 ? emptyState("还没有项目", "项目把「一个仓库、一个 Dockerfile、一个部署目标」绑在一起；也可以先试用内置示例。", `${can("project.create") ? `<button class="btn primary" type="button" data-action="project-drawer">创建第一个项目</button>` : `<span class="tip" title="${esc(permissionTip("project.create"))}">创建项目需要 project.create</span>`}<div class="hint">或到「快速开始」用示例项目试用</div>`) : `<div class="stack">
      ${kpis}
      <div class="card">
        <div class="card-head">
          <div><div class="card-title">全部项目</div><div class="card-sub">共 ${state.projects.length} 个${filteredNote}</div></div>
          <div class="right">
            <input class="search" type="search" placeholder="搜索项目 / 仓库 / 目标" value="${esc(current.q)}" data-filter="projects.q">
            <select class="filter-select" data-filter="projects.flag">
              <option value="" ${!current.flag ? "selected" : ""}>全部范围</option>
              <option value="ready" ${current.flag === "ready" ? "selected" : ""}>仅 READY</option>
              <option value="unbound" ${current.flag === "unbound" ? "selected" : ""}>未绑定目标</option>
              <option value="auto" ${current.flag === "auto" ? "selected" : ""}>自动发布</option>
              <option value="webhook" ${current.flag === "webhook" ? "selected" : ""}>Webhook</option>
              <option value="preview" ${current.flag === "preview" ? "selected" : ""}>PR 预览</option>
            </select>
            <select class="filter-select" data-filter="projects.status">
              <option value="">全部状态</option>
              ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
            </select>
            <button class="btn sm" type="button" data-action="dense" data-key="projects">${current.dense ? "标准" : "紧凑"}</button>
          </div>
        </div>
        <div class="card-body tight">
          ${table([th("项目"), th("部署目标"), th("状态"), th("来源", "col-optional"), th("镜像仓库", "col-optional"), th("更新时间", "col-optional"), th("", "right")], body, "没有符合筛选条件的项目，可调整搜索或范围。", current.dense)}
          ${pager("projects", total, current.page, current.size, items.length)}
        </div>
      </div>
    </div>`}`;
}

// ---------- 项目详情 ----------
function renderProject(route) {
  const detail = detailOf(route.id);
  const project = detail ? detail.project : projectOf(route.id);
  if (!project) {
    return `${pageHead("项目", "无法加载项目")}${notice("err", "项目不存在或无权访问。")}<a class="btn" href="#/projects">返回项目列表</a>`;
  }
  const tab = route.tab;
  const deps = state.deps[route.id] ? state.deps[route.id].items : [];
  const builds = (detail && detail.builds) || [];
  const tabs = `<div class="tabs">
    ${projectTab(route.id, "overview", "概览", tab)}
    ${can("build.read") ? projectTab(route.id, "builds", `构建 ${builds.length ? `(${builds.length})` : ""}`, tab) : ""}
    ${can("deployment.read") ? projectTab(route.id, "deployments", `部署 ${deps.length ? `(${deps.length})` : ""}`, tab) : ""}
    ${can("deployment.read") ? projectTab(route.id, "cluster", "YAML / 日志", tab) : ""}
    ${can("data_task.read") ? projectTab(route.id, "data_tasks", "数据任务", tab) : ""}
    ${projectTab(route.id, "settings", "设置", tab)}
  </div>`;
  let body = "";
  if (tab === "builds") body = projectBuildsTab(route.id, builds, project, detail);
  else if (tab === "deployments") body = projectDepsTab(route.id, deps);
  else if (tab === "cluster") body = projectClusterTab(project, deps, ensureProjectClusterSelection(project, deps, route.query));
  else if (tab === "data_tasks") body = projectDataTasksTab(route.id, project);
  else if (tab === "settings") body = projectSettingsTab(project, route.id, detail);
  else body = projectOverviewTab(project, detail, builds, deps);

  const pendingApprovals = ((state.projectApprovals[route.id] && state.projectApprovals[route.id].items) || [])
    .filter((item) => item.status === "PENDING").length;
  const approvalBanner = pendingApprovals && tab !== "deployments"
    ? notice("warn", `有 ${pendingApprovals} 个环境审批请求等待处理，<a class="help-inline-link" href="#/projects/${route.id}/deployments">去部署页查看并审批</a>。`)
    : "";
  return `${pageHead(esc(project.name), `${esc(sourceLabel(project.source_kind))} · <span class="mono">${esc(project.image_repository || "未设置镜像仓库")}</span>`, `
      <span class="badge ${statusTone(project.status)}">${esc(project.status)}</span>
      <button class="btn" type="button" data-action="refresh">刷新</button>
      <button class="btn primary" type="button" data-action="deploy-new" data-project="${project.id}" ${disabledAttr(can("deployment.create"), "deployment.create")}>新建部署</button>
    `)}
    ${tabs}
    <div class="stack" data-tab-panel>${approvalBanner}${body}</div>`;
}

function projectTab(id, tab, label, active) {
  return `<a class="tab ${active === tab ? "active" : ""}" href="#/projects/${id}/${tab}" ${active === tab ? 'aria-current="page"' : ""}>${esc(label)}</a>`;
}

function projectOverviewTab(project, detail, builds, deps) {
  const sc = (detail && detail.source_connection) || {};
  const currentIds = currentDeploymentIds(project, deps);
  const recentBuilds = builds.slice(0, 5).map((build) => {
    const used = currentDeploymentsForBuild(project, deps, build);
    const deployCell = used.length
      ? used.map((item) => `<a class="badge ok" href="#/deployments/${item.dep.id}">${esc(item.env)} · rev ${item.dep.revision}</a>`).join(" ")
      : build.status === "SUCCEEDED"
        ? `<span class="hint">未被当前部署使用</span>`
        : `<span class="hint">—</span>`;
    const commitLink = sourceCommitLinkHtml(project, sc, build.commit_sha, "cell-title");
    const commitCell = commitLink
      ? `${commitLink}<div class="cell-sub">${esc(build.ref || "—")} · <a href="#/builds/${build.id}" data-full="${esc(build.id)}">${esc(build.id.slice(0, 8))}</a></div>`
      : `<a class="cell-title" href="#/builds/${build.id}" data-full="${esc(build.commit_sha || build.id)}">${esc(build.commit_sha ? build.commit_sha.slice(0, 8) : build.id.slice(0, 8))}</a><div class="cell-sub">${esc(build.ref || "—")}</div>`;
    return [
      td(commitCell),
      td(`${badge(build.status)}<div class="cell-sub">${esc(fmtTime(build.created_at))}</div>`),
      td(deployCell),
    ];
  });
  const recentDeps = deps.slice(0, 5).map((dep) => [
    td(`<a class="cell-title" href="#/deployments/${dep.id}">revision ${dep.revision}</a>${currentIds.has(dep.id) ? ` <span class="badge ok">当前生效</span>` : ""}<div class="cell-sub">${esc(deploymentEnvName(project, dep))} · ${truncHtml(dep.image_digest, 19, "")}</div>`),
    td(`${badge(dep.status)}<div class="cell-sub">${esc(fmtTime(dep.created_at))}</div>`),
    td(deploymentBuildText(dep)),
  ]);
  const images = projectImagesOf(project.id);
  const imageDeployReady = can("deployment.create") && project.status === "READY" && Boolean(project.target_id);
  const imageDeployHint = !can("deployment.create") ? permissionTip("deployment.create") : project.status !== "READY" ? "项目尚未通过校验（READY），请先重新校验" : "请先在项目设置中绑定部署目标";
  const envEntries = currentDeploymentsByEnv(project, deps);
  const imageRows = images.map((img) => {
    const usedBy = envEntries.filter((item) => item.current && (item.current.image_digest === img.digest || (img.build_id && deploymentBuildId(item.current) === img.build_id)));
    const commit = (img.commit_sha || "").slice(0, 8);
    const commitFull = img.commit_sha || img.build_id || "";
    return [
      td(`<span class="cell-title mono">${esc(img.repository || "—")}</span><div class="cell-sub">Dockerfile ${esc(img.dockerfile_path || project.dockerfile_path || "—")}</div>`),
      td(truncHtml(img.digest, 22)),
      td(img.build_id ? `<a href="#/builds/${esc(img.build_id)}" data-full="${esc(commitFull)}">${esc(commit || img.build_id.slice(0, 8))}</a>` : esc(commit || "—"), "col-optional"),
      td(usedBy.length ? usedBy.map((item) => `<a class="badge ok" href="#/deployments/${item.current.id}">${esc(item.env)} · rev ${item.current.revision}</a>`).join(" ") : `<span class="hint">未被当前部署使用</span>`, "col-optional"),
      td(esc(fmtTime(img.build_created_at || img.created_at)), "col-optional"),
      td(`<div class="actions">${imageDeployReady ? `<a class="btn sm primary" href="#/deploy?project=${project.id}&build=${img.build_id}&artifact=${img.id}">部署此镜像</a>` : `<button class="btn sm" type="button" disabled title="${esc(imageDeployHint)}">部署此镜像</button>`}</div>`, "right"),
    ];
  });
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">项目信息</div><div class="card-sub">创建于 ${esc(fmtTime(project.created_at))}</div></div><div class="right"><span class="badge outline">${esc(project.id)}</span></div></div>
      <div class="card-body">
        <div class="meta-grid">
          <div class="meta-item"><div class="m-label">来源</div><div class="m-value">${esc(sourceLabel(project.source_kind))}</div></div>
          <div class="meta-item"><div class="m-label">默认分支</div><div class="m-value">${esc(sc.default_branch || "—")}</div></div>
          <div class="meta-item"><div class="m-label">Dockerfile</div><div class="m-value">${esc(project.dockerfile_path)}</div></div>
          <div class="meta-item"><div class="m-label">镜像仓库</div><div class="m-value">${esc(project.image_repository || "—")}</div></div>
          <div class="meta-item"><div class="m-label">仓库 / 路径</div><div class="m-value">${esc(project.repo_ref || sc.path || "—")}</div></div>
          <div class="meta-item"><div class="m-label">Endpoint</div><div class="m-value">${esc(sc.endpoint || "—")}</div></div>
          <div class="meta-item"><div class="m-label">目标</div><div class="m-value">${esc(targetMeta(project))}</div></div>
          <div class="meta-item"><div class="m-label">最近校验</div><div class="m-value">${esc(fmtTime(sc.last_validated_at))}</div></div>
        </div>
      </div>
    </div>
    ${projectEnvironmentsOverviewCard(project, deps)}
    <div class="card">
      <div class="card-head"><div><div class="card-title">项目镜像</div><div class="card-sub">每个仓库 / Dockerfile 组合最近一次成功构建；部署时可直接按镜像选择</div></div><div class="right"><span class="badge outline">${images.length} 个</span></div></div>
      <div class="card-body tight">${table([th("仓库 / Dockerfile"), th("Digest"), th("Commit", "col-optional"), th("当前部署", "col-optional"), th("构建时间", "col-optional"), th("", "right")], imageRows, "暂无成功构建的镜像。")}</div>
    </div>
    <div class="grid g2">
      <div class="card">
        <div class="card-head"><div><div class="card-title">最近构建</div><div class="card-sub">「当前部署」列出正在运行该构建镜像的环境与 revision</div></div><div class="right"><a class="btn sm" href="#/projects/${project.id}/builds">全部构建</a></div></div>
        <div class="card-body tight">${table([th("构建"), th("状态"), th("当前部署")], recentBuilds, "暂无构建，先去构建页触发。")}</div>
      </div>
      <div class="card">
        <div class="card-head"><div><div class="card-title">最近部署</div><div class="card-sub">标注环境与对应的来源构建</div></div><div class="right"><a class="btn sm" href="#/projects/${project.id}/deployments">全部部署</a></div></div>
        <div class="card-body tight">${table([th("部署"), th("状态"), th("来源构建")], recentDeps, "暂无部署记录。")}</div>
      </div>
    </div>`;
}

// latestEnvDeployment 按环境名匹配最近一次部署；旧记录 environment 为空时按 target 归属。
function latestEnvDeployment(deps, env) {
  let best = null;
  for (const dep of deps || []) {
    const matched = dep.environment === env.name || (!dep.environment && dep.target_id === env.target_id);
    if (!matched) continue;
    if (!best || dep.revision > best.revision || (dep.revision === best.revision && new Date(dep.created_at) > new Date(best.created_at))) best = dep;
  }
  return best;
}

// 部署所属环境：优先使用显式 environment；旧记录为空时按 target_id 归属到已配置环境。
function deploymentEnvName(project, dep) {
  const name = String((dep && dep.environment) || "").trim();
  if (name) return name;
  const envs = projectEnvList(project && project.id);
  const targetID = dep && dep.target_id;
  if (targetID) {
    const matched = envs.find((env) => env.target_id === targetID);
    if (matched && matched.name) return matched.name;
    if (project && project.target_id === targetID) {
      const fallback = envs.find((env) => env.name === "default") || (envs.length === 1 ? envs[0] : null);
      if (fallback && fallback.name) return fallback.name;
    }
  }
  return "默认";
}

// 环境当前生效部署：最近一次 SUCCEEDED 的部署（失败/进行中的尝试不会改变线上版本）。
function latestSucceededEnvDeployment(deps, env) {
  let best = null;
  for (const dep of deps || []) {
    if (dep.status !== "SUCCEEDED") continue;
    const matched = dep.environment === env.name || (!dep.environment && dep.target_id === env.target_id);
    if (!matched) continue;
    if (!best || dep.revision > best.revision || (dep.revision === best.revision && new Date(dep.created_at) > new Date(best.created_at))) best = dep;
  }
  return best;
}

function projectEnvList(projectId) {
  return ((state.projectEnvironments[projectId] || {}).items) || [];
}

// 部署对应的来源构建：优先后端补充的 build_id，其次自动发布触发构建，再用 digest 匹配最近镜像。
function deploymentBuildId(dep) {
  if (!dep) return "";
  if (dep.build_id) return dep.build_id;
  if (dep.trigger_build_id) return dep.trigger_build_id;
  const image = projectImagesOf(dep.project_id).find((img) => img.digest && img.digest === dep.image_digest);
  return image ? image.build_id : "";
}

function deploymentBuildCommit(dep) {
  if (!dep) return "";
  if (dep.build_commit) return dep.build_commit;
  const image = projectImagesOf(dep.project_id).find((img) => img.digest && img.digest === dep.image_digest);
  return image ? image.commit_sha : "";
}

// 构建 ↔ 部署的展示文本：构建可点击，并标注晋级 / 回滚 / 自动发布 / 手动部署。
function deploymentBuildText(dep) {
  if (!dep) return "—";
  const buildId = deploymentBuildId(dep);
  const commit = (deploymentBuildCommit(dep) || "").slice(0, 8);
  if (buildId) {
    const label = commit || buildId.slice(0, 8);
    const fullCommit = deploymentBuildCommit(dep) || "";
    const source = dep.promoted_from ? "晋级" : dep.rollback_of ? "回滚" : dep.trigger_build_id ? "自动发布" : "手动部署";
    const title = [fullCommit ? `commit ${fullCommit}` : "", `build ${buildId}`].filter(Boolean).join(" · ");
    return `<a href="#/builds/${esc(buildId)}" data-full="${esc(title)}"><span class="mono">构建 ${esc(label)}</span></a>${dep.build_ref ? ` <span class="cell-sub">${esc(dep.build_ref)}</span>` : ""} <span class="cell-sub">· ${source}</span>`;
  }
  if (dep.promoted_from) return `<span class="hint">晋级部署（未关联到构建）</span>`;
  if (dep.rollback_of) return `<span class="hint">回滚部署（未关联到构建）</span>`;
  return `<span class="hint">手工部署（未关联到构建）</span>`;
}

// 每个环境的当前生效部署与最近尝试。
function currentDeploymentsByEnv(project, deps) {
  const out = [];
  const seen = new Set();
  const envs = projectEnvList(project.id);
  for (const env of envs) {
    const current = latestSucceededEnvDeployment(deps, env);
    const latest = latestEnvDeployment(deps, env);
    const name = env.name || (latest && deploymentEnvName(project, latest)) || "默认";
    seen.add(name);
    out.push({ env: name, current, latest });
  }
  const sorted = [...(deps || [])].sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
  const extra = new Map();
  for (const dep of sorted) {
    let name = deploymentEnvName(project, dep);
    if (name === "默认" && (seen.has("default") || extra.has("default"))) name = "default";
    if (seen.has(name)) continue;
    // 已配置明确环境时，无法归属到任何环境的历史空环境记录不再单独算作当前生效环境。
    if (!dep.environment && envs.length) continue;
    if (!extra.has(name)) extra.set(name, { env: name, current: null, latest: dep });
    const entry = extra.get(name);
    if (dep.status === "SUCCEEDED" && (!entry.current || dep.revision > entry.current.revision)) entry.current = dep;
  }
  return out.concat([...extra.values()]);
}

function currentDeploymentIds(project, deps) {
  const ids = new Set();
  for (const entry of currentDeploymentsByEnv(project, deps)) {
    if (entry.current) ids.add(entry.current.id);
  }
  return ids;
}

// 某构建当前被哪些环境使用（按当前生效部署匹配）。
function currentDeploymentsForBuild(project, deps, build) {
  const rows = [];
  for (const entry of currentDeploymentsByEnv(project, deps)) {
    const dep = entry.current;
    if (!dep) continue;
    if (dep.trigger_build_id === build.id || deploymentBuildId(dep) === build.id) rows.push({ env: entry.env, dep });
  }
  return rows;
}

// 项目概览里的环境与晋级链卡片：每个环境展示 target、当前生效部署与来源构建、发布策略，直接进入对应环境部署或配置。
function projectEnvironmentsOverviewCard(project, deps) {
  const entry = state.projectEnvironments[project.id];
  if (!entry) return "";
  const envs = entry.items || [];
  const canDeploy = can("deployment.create") && project.status === "READY";
  const rows = envs.map((env, index) => {
    const target = targetById(env.target_id);
    const latest = latestEnvDeployment(deps, env);
    const current = latestSucceededEnvDeployment(deps, env);
    const policies = [];
    if (index === 0) policies.push(`<span class="badge outline">主环境</span>`);
    if (env.virtual) policies.push(`<span class="badge outline">默认</span>`);
    if (env.auto_promote) policies.push(`<span class="badge ai">自动晋级</span>`);
    if (env.approval_required) policies.push(`<span class="badge warn">审批 ${esc(String(env.approval_count || 1))} 人</span>`);
    const deployAction = canDeploy
      ? `<a class="btn sm primary" href="#/deploy?project=${project.id}&env=${encodeURIComponent(env.name)}">部署</a>`
      : `<button class="btn sm" type="button" disabled title="${esc(!can("deployment.create") ? permissionTip("deployment.create") : "项目尚未通过校验（READY），请先重新校验")}">部署</button>`;
    const logDep = current || latest;
    const logAction = logDep && can("deployment.read") ? `<a class="btn sm" href="#/projects/${project.id}/cluster?dep=${logDep.id}">YAML / 日志</a>` : "";
    const currentCell = current
      ? `<a class="cell-title" href="#/deployments/${current.id}">revision ${current.revision}</a> ${badge(current.status)} <span class="badge ok">当前生效</span><div class="cell-sub">${deploymentBuildText(current)} · ${esc(fmtTime(current.created_at))}</div>`
      : `<span class="hint">还没有成功的部署</span>`;
    const latestAttempt = latest && (!current || latest.id !== current.id)
      ? `<div class="cell-sub">最近尝试：<a href="#/deployments/${latest.id}">revision ${latest.revision}</a> ${badge(latest.status)}${latest.error_code ? ` <span class="mono">${esc(latest.error_code)}</span>` : ""}${latest.created_at ? ` · ${esc(fmtTime(latest.created_at))}` : ""}</div>`
      : "";
    return [
      td(`<span class="cell-title">${index + 1}. ${esc(env.name)}</span>${policies.length ? `<div class="cell-sub">${policies.join(" ")}</div>` : ""}`),
      td(`<span class="cell-title">${esc(target ? target.name : targetLabel(env.target_id))}</span><div class="cell-sub mono">${esc(target ? (target.namespace || "—") : "namespace 未读取")}</div>`, "col-optional"),
      td(`${currentCell}${latestAttempt}`, "col-optional"),
      td(`<div class="actions">${logAction}${deployAction}<a class="btn sm" href="#/projects/${project.id}/settings">配置</a></div>`, "right"),
    ];
  });
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">部署环境与晋级链</div><div class="card-sub">每个环境以最近一次 SUCCEEDED 部署为「当前生效」；失败或进行中的尝试单独标注来源构建。可进入「YAML / 日志」查看集群实际对象与 Pod 日志</div></div><div class="right"><span class="badge ${envs.length ? "ok" : "muted"}">${envs.length} 个环境</span></div></div>
      <div class="card-body tight">${table([th("环境 / 策略"), th("部署目标", "col-optional"), th("当前生效部署 / 来源构建", "col-optional"), th("", "right")], rows, "还没有配置部署环境；到项目设置绑定 target 或添加 dev / staging / prod 晋级链。")}</div>
    </div>`;
}

function dockerfileTargetSuffix(dockerfilePath) {
  const parts = String(dockerfilePath || "").split("/").filter(Boolean);
  const base = parts.pop() || "";
  let leaf = "";
  if (base === "Dockerfile") leaf = "";
  else if (base.startsWith("Dockerfile.")) leaf = base.slice("Dockerfile.".length);
  else if (base.endsWith(".Dockerfile")) leaf = base.slice(0, -".Dockerfile".length);
  else leaf = base;
  const raw = [...parts, leaf].filter(Boolean).join("-").toLowerCase();
  let out = "";
  let prevDash = false;
  for (const ch of raw) {
    if ((ch >= "a" && ch <= "z") || (ch >= "0" && ch <= "9") || ch === "." || ch === "_") {
      out += ch;
      prevDash = false;
    } else if (!prevDash && out.length) {
      out += "-";
      prevDash = true;
    }
  }
  return out.replace(/^[-.]+|[-.]+$/g, "") || "image";
}

function buildTargetRepos(base, paths) {
  const root = String(base || "").replace(/\/+$/, "") || "image";
  const used = new Set();
  return paths.map((dockerfilePath, index) => {
    let repo = index === 0 ? root : `${root}-${dockerfileTargetSuffix(dockerfilePath)}`;
    if (used.has(repo)) {
      let n = 2;
      while (used.has(`${repo}-${n}`)) n += 1;
      repo = `${repo}-${n}`;
    }
    used.add(repo);
    return repo;
  });
}

function dockerScanHTML(projectId, project) {
  const scan = state.dockerScan;
  if (!scan || scan.projectId !== projectId) return "";
  if (scan.error) return `<div class="notice err" style="margin-top:12px">${esc(scan.error)}</div>`;
  const selected = scan.items.filter((item) => scan.selected.includes(item));
  const preview = buildTargetRepos(project && project.image_repository, selected);
  const rows = scan.items.map((item) => {
    const idx = selected.indexOf(item);
    const repo = idx >= 0 ? preview[idx] : "";
    return `<label class="check-field"><input type="checkbox" data-dockerfile-pick value="${esc(item)}" ${idx >= 0 ? "checked" : ""}><span class="mono">${esc(item)}</span>${item === scan.current ? ` <span class="badge outline">项目默认</span>` : ""}${idx >= 0 ? ` <span class="cell-sub">→ ${esc(repo)}</span>` : ""}</label>`;
  }).join("");
  return `<div class="notice info" style="margin-top:12px">分支 <span class="mono">${esc(scan.ref || "默认分支")}</span> 扫描到 ${scan.items.length} 个 Dockerfile；未勾选时按项目默认 Dockerfile 构建。</div>
    <div class="stack" style="margin-top:8px;gap:8px">${rows || `<p class="hint">未找到 Dockerfile。</p>`}</div>`;
}

function parseBuildArgsObject(raw) {
  if (!raw) return {};
  if (typeof raw === "string") {
    try { raw = JSON.parse(raw); } catch { return {}; }
  }
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const out = {};
  for (const [key, value] of Object.entries(raw)) {
    if (!key) continue;
    out[key] = value == null ? "" : String(value);
  }
  return out;
}

function parseJSONMaybe(raw) {
  if (!raw) return null;
  if (typeof raw === "object") return raw;
  try { return JSON.parse(raw); } catch { return null; }
}

function parseVersionToken(raw) {
  const value = String(raw == null ? "" : raw).trim();
  const match = value.match(/^([vV]?)(\d+)\.(\d+)\.(\d+)(?:([.\-+_])([A-Za-z]+)([.\-_]?)(\d*)?)?$/);
  if (!match) return null;
  return {
    prefix: match[1] || "",
    major: Number(match[2]),
    minor: Number(match[3]),
    patch: Number(match[4]),
    sep: match[5] || "",
    pre: match[6] || "",
    preSep: match[7] || "",
    preNum: match[8] === undefined || match[8] === "" ? null : Number(match[8]),
  };
}

function formatVersionToken(v) {
  let out = `${v.prefix}${v.major}.${v.minor}.${v.patch}`;
  if (v.pre) out += `${v.sep || "-"}${v.pre}${v.preSep}${v.preNum == null ? "" : String(v.preNum)}`;
  return out;
}

function versionKey(value) {
  return String(value == null ? "" : value).trim().toLowerCase().replace(/^v/, "");
}

function compareVersionTokens(a, b) {
  if (a.major !== b.major) return a.major - b.major;
  if (a.minor !== b.minor) return a.minor - b.minor;
  if (a.patch !== b.patch) return a.patch - b.patch;
  const aStable = !a.pre;
  const bStable = !b.pre;
  if (aStable !== bStable) return aStable ? 1 : -1;
  if (a.pre !== b.pre) return a.pre.localeCompare(b.pre);
  return (a.preNum || 0) - (b.preNum || 0);
}

function semverTagCandidates(tags, max = 5) {
  const seen = new Set();
  return (tags || [])
    .map((tag) => ({ tag: String(tag || "").trim(), parsed: parseVersionToken(tag) }))
    .filter((item) => item.tag && item.parsed)
    .sort((a, b) => compareVersionTokens(b.parsed, a.parsed))
    .filter((item) => {
      const key = versionKey(item.tag);
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    })
    .slice(0, max);
}

function buildHistoryVersions(detail, max = 4) {
  const out = [];
  const seen = new Set();
  for (const build of (detail && detail.builds) || []) {
    const picked = pickVersionArg(parseBuildArgsObject(build && build.build_args));
    if (!picked.version) continue;
    const key = versionKey(picked.version);
    if (seen.has(key)) continue;
    seen.add(key);
    out.push({ value: picked.version, commit: String((build && build.commit_sha) || "").slice(0, 8) });
    if (out.length >= max) break;
  }
  return out;
}

function versionSuggestions(raw) {
  const base = parseVersionToken(raw);
  if (!base) return [];
  const out = [];
  const add = (label, patch, minor, major, pre, preNum) => {
    const value = formatVersionToken({
      ...base,
      major: major == null ? base.major : major,
      minor: minor == null ? base.minor : minor,
      patch: patch == null ? base.patch : patch,
      pre: pre == null ? base.pre : pre,
      preNum: preNum == null ? null : preNum,
    });
    if (value === String(raw).trim() || out.some((item) => item.value === value)) return;
    out.push({ value, label });
  };
  if (!base.pre) {
    add("补丁 +1（推荐）", base.patch + 1);
    add("次版本 +1", 0, base.minor + 1);
    add("主版本 +1", 0, 0, base.major + 1);
  } else {
    const nextPre = base.preNum == null ? 1 : base.preNum + 1;
    add(`同版本下个 ${base.pre}（推荐）`, base.patch, null, null, null, nextPre);
    add(`下一补丁首个 ${base.pre}`, base.patch + 1, null, null, null, 1);
    add("转为正式版", base.patch, null, null, "", null);
  }
  return out;
}

function pickVersionArg(args) {
  const obj = args || {};
  const keys = Object.keys(obj);
  const preferred = ["VERSION", "APP_VERSION", "IMAGE_VERSION", "BUILD_VERSION", "RELEASE"];
  for (const name of preferred) {
    const key = keys.find((item) => item.toUpperCase() === name);
    if (key && String(obj[key] || "").trim()) return { key, version: String(obj[key]).trim() };
  }
  for (const key of keys) {
    if (parseVersionToken(obj[key])) return { key, version: String(obj[key]).trim() };
  }
  return { key: "", version: "" };
}

function buildArgsStorageKey(projectId) {
  return `fc.build-args.v1.${state.space ? state.space.id : "none"}.${projectId}`;
}

function readSavedBuildArgs(projectId) {
  try {
    const raw = localStorage.getItem(buildArgsStorageKey(projectId));
    if (raw === null) return null;
    const parsed = JSON.parse(raw);
    const rows = parsed && Array.isArray(parsed.args) ? parsed.args : Array.isArray(parsed) ? parsed : [];
    return rows.map((row) => ({
      key: String((row && row.key) || ""),
      value: row && row.value != null ? String(row.value) : "",
      enabled: !row || row.enabled !== false,
    })).filter((row) => row.key.trim());
  } catch {
    return null;
  }
}

function saveBuildArgs(projectId, rows) {
  if (!state.space) return;
  try {
    const clean = (rows || []).filter((row) => String(row.key || "").trim() || String(row.value || "").trim());
    localStorage.setItem(buildArgsStorageKey(projectId), JSON.stringify({ args: clean }));
  } catch {
    /* localStorage 不可用时静默降级为仅当前会话生效 */
  }
}

function buildArgsFromHistory(detail) {
  for (const build of (detail && detail.builds) || []) {
    const obj = parseBuildArgsObject(build && build.build_args);
    const rows = Object.keys(obj).map((key) => ({ key, value: obj[key], enabled: true }));
    if (rows.length) return rows;
  }
  return [];
}

function buildDraftOf(projectId, detail) {
  let draft = state.buildDrafts[projectId];
  if (!draft) {
    const saved = readSavedBuildArgs(projectId);
    draft = {
      ref: "",
      args: saved !== null ? saved : buildArgsFromHistory(detail),
    };
    state.buildDrafts[projectId] = draft;
  }
  return draft;
}

function syncBuildDraftFromForm(form) {
  const projectId = form.dataset.project;
  const draft = buildDraftOf(projectId, detailOf(projectId));
  const refInput = field(form, "ref");
  draft.ref = refInput ? refInput.value.trim() : draft.ref || "";
  const rows = [];
  for (const row of form.querySelectorAll("[data-build-arg-row]")) {
    const keyInput = row.querySelector("[data-build-arg-key]");
    const valueInput = row.querySelector("[data-build-arg-value]");
    const enabledInput = row.querySelector("[data-build-arg-enabled]");
    rows.push({
      key: keyInput ? keyInput.value : "",
      value: valueInput ? valueInput.value : "",
      enabled: enabledInput ? enabledInput.checked : true,
    });
  }
  draft.args = rows;
  saveBuildArgs(projectId, rows);
  return draft;
}

function deployedVersionInfo(projectId, detail) {
  const items = (((state.deps[projectId] && state.deps[projectId].items) || []).slice())
    .sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
  const dep = items.find((item) => item.status === "SUCCEEDED");
  if (!dep) return { version: "", key: "", deployment: null, hasDeployment: items.length > 0 };
  const img = projectImagesOf(projectId).find((item) => item.digest === dep.image_digest);
  if (img) {
    const build = ((detail && detail.builds) || []).find((item) => item.id === img.build_id);
    const picked = pickVersionArg(parseBuildArgsObject(build && build.build_args));
    if (picked.version) return { ...picked, deployment: dep };
  }
  const spec = parseJSONMaybe(dep.app_spec);
  if (spec && Array.isArray(spec.env)) {
    const env = spec.env.find((item) => ["APP_VERSION", "VERSION", "IMAGE_VERSION"].includes(String(item.name || "").toUpperCase()) && item.value);
    if (env) return { version: String(env.value), key: env.name, deployment: dep };
  }
  return { version: "", key: "", deployment: dep };
}

function latestBuildVersion(detail) {
  for (const build of (detail && detail.builds) || []) {
    const picked = pickVersionArg(parseBuildArgsObject(build && build.build_args));
    if (picked.version) return { ...picked, build };
  }
  return { key: "", version: "" };
}

function buildBranchField(projectId, detail, defaultRef) {
  const entry = state.projectRefs[projectId];
  const draft = state.buildDrafts[projectId];
  const preferred = (draft && draft.ref) || defaultRef || "main";
  const items = (entry && entry.items) || [];
  const options = [];
  const push = (ref, suffix = "") => {
    if (ref && !options.some((item) => item.ref === ref)) options.push({ ref, label: `${ref}${suffix}` });
  };
  push(preferred, preferred === defaultRef ? "（项目默认）" : "");
  push(defaultRef, "（项目默认）");
  for (const item of items) push(item);
  if (entry && !entry.error && items.length) {
    return `<label class="field grow">分支<select name="ref" class="input">${options.map((item) => `<option value="${esc(item.ref)}" ${item.ref === preferred ? "selected" : ""}>${esc(item.label)}</option>`).join("")}</select><span class="hint">来自仓库分支列表，默认使用项目分支 <span class="mono">${esc(defaultRef)}</span></span></label>`;
  }
  const errorHint = entry && entry.error
    ? `<span class="hint">分支列表加载失败（${esc(entry.error)}）；可手动输入 <button class="help-inline-link" type="button" data-action="refresh-project-refs" data-project="${projectId}">重试</button></span>`
    : `<span class="hint">暂未获取到分支列表，可手动输入；默认 <span class="mono">${esc(defaultRef)}</span></span>`;
  const listID = `build-refs-${projectId}`;
  const datalist = items.length
    ? `<datalist id="${esc(listID)}">${items.map((item) => `<option value="${esc(item)}"></option>`).join("")}</datalist>`
    : "";
  return `<label class="field grow">分支<input name="ref" class="input" value="${esc(preferred)}" list="${esc(listID)}" placeholder="${esc(defaultRef)}">${datalist}${errorHint}</label>`;
}

function buildArgRowsHTML(rows) {
  if (!rows.length) {
    return `<div class="hint">暂无构建参数；可从历史构建自动带入，或点击「添加参数」。</div>`;
  }
  return rows.map((row, index) => `<div class="build-arg-row ${row.enabled ? "" : "disabled"}" data-build-arg-row>
      <input type="checkbox" class="build-arg-checkbox" data-build-arg-enabled ${row.enabled ? "checked" : ""} aria-label="本次构建启用该参数" title="本次构建是否传入该参数">
      <input class="input build-arg-key" data-build-arg-key value="${esc(row.key)}" placeholder="参数名（如 VERSION）" aria-label="参数名">
      <span class="build-arg-eq">=</span>
      <input class="input build-arg-value" data-build-arg-value value="${esc(row.value)}" placeholder="参数值" aria-label="参数值">
      <button class="icon-btn" type="button" data-action="remove-build-arg" data-index="${index}" aria-label="删除参数" title="删除参数">×</button>
    </div>`).join("");
}

function buildVersionAdvisorHTML(projectId, detail) {
  const deployed = deployedVersionInfo(projectId, detail);
  const history = latestBuildVersion(detail);
  const draft = state.buildDrafts[projectId];
  const draftArgs = draft ? Object.fromEntries(draft.args.filter((row) => row.key.trim()).map((row) => [row.key.trim(), row.value])) : {};
  const draftVersion = pickVersionArg(draftArgs);
  const baseVersion = deployed.version || history.version || draftVersion.version || "";
  const argKey = draftVersion.key || history.key || deployed.key || "VERSION";
  const used = new Set();
  if (baseVersion) used.add(versionKey(baseVersion));
  const suggestions = versionSuggestions(baseVersion).filter((item) => !used.has(versionKey(item.value)));
  suggestions.forEach((item) => used.add(versionKey(item.value)));
  const tagRefs = (state.projectRefs[projectId] && state.projectRefs[projectId].tags) || [];
  const tagItems = semverTagCandidates(tagRefs).filter((item) => !used.has(versionKey(item.tag)));
  tagItems.forEach((item) => used.add(versionKey(item.tag)));
  const historyItems = buildHistoryVersions(detail).filter((item) => !used.has(versionKey(item.value)));
  if (!deployed.version && !history.version && !baseVersion && !tagItems.length && !historyItems.length) return "";
  const current = deployed.version
    ? `当前已部署：<b class="mono">${esc(deployed.version)}</b>${deployed.deployment ? ` · ${esc(fmtTime(deployed.deployment.created_at))}` : ""}`
    : deployed.hasDeployment ? "已有部署记录，但未识别到版本号" : "尚未部署";
  const basis = deployed.version ? "" : history.version ? "（基于最近构建版本）" : draftVersion.version ? "（基于当前参数值）" : "";
  const selectedKey = versionKey(draftVersion.version || "");
  const chip = (value, label) => {
    const selected = Boolean(selectedKey) && versionKey(value) === selectedKey;
    return `<button class="version-chip ${selected ? "primary" : ""}" type="button" aria-pressed="${selected}" data-action="fill-build-arg" data-arg-key="${esc(argKey)}" data-value="${esc(value)}"><b class="mono">${esc(value)}</b><span>${esc(label)}</span></button>`;
  };
  const groups = [
    suggestions.length ? `<div class="version-group"><span class="version-group-title">推荐升级</span><div class="version-chips">${suggestions.map((item) => chip(item.value, item.label)).join("")}</div></div>` : "",
    tagItems.length ? `<div class="version-group"><span class="version-group-title">Git tag</span><div class="version-chips">${tagItems.map((item) => chip(item.tag, "仓库标签")).join("")}</div></div>` : "",
    historyItems.length ? `<div class="version-group"><span class="version-group-title">最近构建版本</span><div class="version-chips">${historyItems.map((item) => chip(item.value, item.commit ? `commit ${item.commit}` : "历史构建")).join("")}</div></div>` : "",
  ].filter(Boolean).join("");
  return `<div class="version-advisor" data-version-advisor>
    <div class="version-advisor-head"><b>版本建议</b><span class="hint">${current}${basis}${baseVersion ? ` · 基于 <span class="mono">${esc(baseVersion)}</span>` : ""} · 点击填入 <span class="mono">${esc(argKey)}</span></span></div>
    ${groups || `<div class="hint">当前版本格式不是 x.y.z（如 1.2.3 / 1.2.3-beta.1），也未发现 semver 标签或历史版本，可直接编辑参数值。</div>`}
  </div>`;
}

function refreshBuildVersionAdvisor(form) {
  const slot = form && form.querySelector("[data-version-advisor]");
  if (!slot) return;
  const projectId = form.dataset.project;
  const html = buildVersionAdvisorHTML(projectId, detailOf(projectId));
  if (!html) {
    slot.remove();
    return;
  }
  const tpl = document.createElement("template");
  tpl.innerHTML = html.trim();
  const next = tpl.content.firstElementChild;
  if (next) slot.replaceWith(next);
}

function projectBuildsTab(projectId, builds, project, detail) {
  const key = `pbuilds:${projectId}`;
  const ls = listState(key);
  const query = (ls.q || "").trim().toLowerCase();
  const projectDeps = (state.deps[projectId] && state.deps[projectId].items) || [];
  const statuses = [...new Set(builds.map((build) => build.status))];
  const filtered = builds.filter((build) => {
    if (ls.status && build.status !== ls.status) return false;
    if (!query) return true;
    const version = pickVersionArg(parseBuildArgsObject(build.build_args)).version;
    return [build.id, build.commit_sha, build.ref, build.error_code, version].join(" ").toLowerCase().includes(query);
  });
  const { rows, total, ls: current } = paginate(filtered, key);
  const body = rows.map((build) => {
    const version = pickVersionArg(parseBuildArgsObject(build.build_args)).version;
    const active = ["QUEUED", "BUILDING", "PUSHING"].includes(build.status);
    const cancelAction = active && can("build.cancel")
      ? `<button class="btn sm danger" type="button" data-action="cancel-build" data-id="${build.id}">取消</button>`
      : "";
    const deployAction = build.status === "SUCCEEDED"
      ? can("deployment.create")
        ? `<a class="btn sm primary" href="#/deploy?project=${projectId}&build=${build.id}">部署</a>`
        : `<button class="btn sm" type="button" disabled title="${esc(permissionTip("deployment.create"))}">部署</button>`
      : "";
    const used = currentDeploymentsForBuild({ id: projectId }, projectDeps, build);
    const usedCell = used.length
      ? used.map((item) => `<a class="badge ok" href="#/deployments/${item.dep.id}">${esc(item.env)} · rev ${item.dep.revision}</a>`).join(" ")
      : build.status === "SUCCEEDED"
        ? `<span class="hint">未被当前部署使用</span>`
        : `<span class="hint">—</span>`;
    const commitLink = sourceCommitLinkHtml(project, detail && detail.source_connection, build.commit_sha, "cell-title");
    const commitCell = commitLink
      ? `${commitLink}<div class="cell-sub"><a href="#/builds/${build.id}">${esc(build.id)}</a></div>`
      : `<a class="cell-title" href="#/builds/${build.id}" data-full="${esc(build.commit_sha || build.id)}">${esc(build.commit_sha ? build.commit_sha.slice(0, 8) : build.id.slice(0, 8))}</a><div class="cell-sub">${esc(build.id)}</div>`;
    return [
      td(commitCell),
      td(esc(build.ref || "—"), "mono"),
      td(version ? `<span class="mono">${esc(version)}</span>` : "—", "col-optional"),
      td(`${badge(build.status)}${build.error_code ? `<div class="cell-sub mono">${esc(build.error_code)}</div>` : ""}`),
      td(usedCell),
      td(esc(fmtDuration(build.started_at || build.created_at, build.finished_at)), "col-optional"),
      td(esc(fmtTime(build.created_at)), "col-optional"),
      td(`<div class="actions">${cancelAction}<a class="btn sm" href="#/builds/${build.id}">日志</a>${deployAction}</div>`, "right"),
    ];
  });
  const credKnown = can("credential.read");
  const registries = credKnown ? registryCredentials() : [];
  const boundRegistry = Boolean(project && project.registry_credential_id);
  const boundCred = boundRegistry ? state.creds.find((cred) => cred.id === project.registry_credential_id) : null;
  const registryReady = boundRegistry || registries.length > 0;
  const canCreateCred = canAny(["credential.create_private", "credential.create_shared"]);
  const registryDetail = !credKnown
    ? (boundRegistry ? "项目已绑定镜像仓库凭证" : "无 credential.read 权限，无法确认或选择镜像仓库凭证")
    : boundRegistry
      ? `项目已绑定：${boundCred ? `${esc(credentialProviderLabel(boundCred))} · ${truncHtml(boundCred.fingerprint, 10, "")}` : truncHtml(project.registry_credential_id, 12, "")}`
      : registries.length
        ? `项目未绑定；构建时可从 ${registries.length} 个可用凭证中选择`
        : "还没有镜像仓库凭证；构建无法推送镜像";
  const registryAction = registryReady
    ? ""
    : canCreateCred
      ? `<button class="btn sm primary" type="button" data-action="credential-drawer" data-type="registry">创建镜像仓库凭证</button>`
      : `<a class="btn sm" href="#/resources/credentials">查看凭证</a>`;
  const statusReady = Boolean(project && project.status === "READY");
  const statusDetail = statusReady
    ? "项目已通过校验，可以触发构建"
    : `项目当前状态 ${esc((project && project.status) || "未知")}，构建前需要重新校验仓库与 Dockerfile`;
  const statusAction = statusReady
    ? ""
    : can("project.update")
      ? `<button class="btn sm primary" type="button" data-action="validate-project" data-project="${projectId}">重新校验项目</button>`
      : `<a class="btn sm" href="#/projects/${projectId}/settings">去项目设置</a>`;
  let blocked = "";
  if (!statusReady) blocked = "项目尚未通过校验，请先重新校验通过";
  else if (!registryReady) blocked = credKnown ? "缺少镜像仓库凭证，先创建或绑定后再构建" : "无 credential.read 权限，且项目未绑定镜像仓库凭证";
  const buildDisabled = blocked || (!can("build.trigger") ? permissionTip("build.trigger") : "");
  const registryOptions = credKnown && registries.length
    ? `<label class="field credential-field">镜像仓库凭证<select name="registry_credential_id" class="input">${registries.map((cred, index) => {
        const selected = project && project.registry_credential_id ? project.registry_credential_id === cred.id : index === 0;
        return `<option value="${cred.id}" ${selected ? "selected" : ""}>${esc(credentialOptionLabel(cred, Boolean(project && project.registry_credential_id === cred.id)))}</option>`;
      }).join("")}</select></label>`
    : "";
  const draft = buildDraftOf(projectId, detail);
  const defaultRef = (detail && detail.source_connection && detail.source_connection.default_branch) || (state.projectRefs[projectId] && state.projectRefs[projectId].default_branch) || "main";
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">触发构建</div><div class="card-sub">rootless BuildKit；分支来自仓库默认与分支列表；构建参数按勾选传入并自动记住</div></div></div>
      <div class="card-body">
        <div class="preflight-inline">
          ${preflightRow(statusReady, "项目校验", statusDetail, statusAction)}
          ${preflightRow(registryReady, "镜像仓库凭证", registryDetail, registryAction)}
        </div>
        <form class="build-form" data-form="build" data-project="${projectId}">
          <div class="inline-form">
            ${buildBranchField(projectId, detail, defaultRef)}
            ${registryOptions}
            <div class="inline-form-actions">
              <button class="btn" type="button" data-action="scan-dockerfiles" data-project="${projectId}" ${disabledAttr(can("project.read"), "project.read")}>扫描 Dockerfile</button>
              <button class="btn primary" type="submit" ${buildDisabled ? `disabled title="${esc(buildDisabled)}"` : ""}>开始构建</button>
            </div>
          </div>
          <div class="build-args-panel">
            <div class="build-args-head">
              <div><b>构建参数</b><span class="hint">勾选表示本次传给 Dockerfile ARG；修改会自动记住到当前浏览器</span></div>
              <button class="btn sm" type="button" data-action="add-build-arg" data-project="${projectId}">+ 添加参数</button>
            </div>
            <div class="build-arg-rows">${buildArgRowsHTML(draft.args)}</div>
          </div>
          ${buildVersionAdvisorHTML(projectId, detail)}
        </form>
        ${blocked ? `<p class="preflight-reason" role="note">构建暂不可用：${esc(blocked)}</p>` : ""}
        <div id="build-dockerfiles" data-project="${projectId}">${dockerScanHTML(projectId, project)}</div>
      </div>
    </div>
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">构建历史</div><div class="card-sub">共 ${builds.length} 条${filtered.length !== builds.length ? ` · 筛选命中 ${filtered.length} 条` : ""}${project && project.max_concurrent_builds > 0 ? ` · 并发上限 ${esc(String(project.max_concurrent_builds))}，超额构建保持 QUEUED 排队` : ""}</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索 commit / 分支 / 构建 ID" value="${esc(current.q || "")}" data-filter="${esc(key)}.q">
          <select class="filter-select" data-filter="${esc(key)}.status">
            <option value="">全部状态</option>
            ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="${esc(key)}">${current.dense ? "标准" : "紧凑"}</button>
          <button class="btn sm" type="button" data-action="refresh">刷新</button>
        </div>
      </div>
      <div class="card-body tight">
        ${table([th("构建"), th("分支"), th("版本", "col-optional"), th("状态"), th("当前部署"), th("耗时", "col-optional"), th("时间", "col-optional"), th("", "right")], body, builds.length ? "没有符合筛选条件的构建，可调整搜索或状态。" : "暂无构建记录。", current.dense)}
        ${pager(key, total, current.page, current.size, filtered.length)}
      </div>
    </div>`;
}

async function loadProjectApprovals(projectId, force = false) {
  const cached = state.projectApprovals[projectId];
  if (!force && cached && Date.now() - (cached.loadedAt || 0) < 5000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/approvals`);
  state.projectApprovals[projectId] = { items: data.items || [], loadedAt: Date.now() };
  return state.projectApprovals[projectId];
}

function approvalBadge(status) {
  const tone = { PENDING: "warn", APPROVED: "ok", REJECTED: "err", CANCELED: "muted", EXPIRED: "muted" }[status] || "muted";
  const label = { PENDING: "待审批", APPROVED: "已通过", REJECTED: "已拒绝", CANCELED: "已取消", EXPIRED: "已过期" }[status] || status;
  return `<span class="badge ${tone}">${esc(label)}</span>`;
}

async function loadProjectPreviews(projectId, force = false) {
  const cached = state.projectPreviews[projectId];
  if (!force && cached && Date.now() - (cached.loadedAt || 0) < 5000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/previews`);
  state.projectPreviews[projectId] = { items: data.items || [], loadedAt: Date.now() };
  return state.projectPreviews[projectId];
}

function previewBadge(status) {
  const tone = { PENDING: "warn", DEPLOYING: "ai", ACTIVE: "ok", FAILED: "err", CLOSED: "muted", EXPIRED: "muted" }[status] || "muted";
  const label = { PENDING: "等待构建", DEPLOYING: "部署中", ACTIVE: "运行中", FAILED: "失败", CLOSED: "已关闭", EXPIRED: "已过期" }[status] || status;
  return `<span class="badge ${tone}">${esc(label)}</span>`;
}

function projectPreviewsCard(projectId) {
  const project = projectOf(projectId);
  const entry = state.projectPreviews[projectId];
  const items = (entry && entry.items) || [];
  if (!project || (!project.preview_enabled && items.length === 0)) return "";
  const editable = can("project.update");
  const gateEnabled = !!project.pr_gate_enabled;
  const gateLabels = { PENDING: "等待中", SUCCESS: "已通过", FAILURE: "未通过" };
  const gateTones = { PENDING: "warn", SUCCESS: "ok", FAILURE: "danger" };
  const rows = items.map((item) => {
    const open = !["CLOSED", "EXPIRED"].includes(item.status);
    const provider = item.provider === "github" ? "PR" : "MR";
    const branch = item.source_branch ? `${item.source_branch}${item.target_branch ? ` → ${item.target_branch}` : ""}` : (item.commit_sha ? item.commit_sha.slice(0, 8) : "—");
    const build = item.build_id ? `<a class="mono" href="#/builds/${esc(item.build_id)}" data-full="${esc(item.build_id)}">${esc(String(item.build_id).slice(0, 8))}</a>` : "—";
    const deployment = item.deployment_id ? `<a class="mono" href="#/deployments/${esc(item.deployment_id)}" data-full="${esc(item.deployment_id)}">${esc(String(item.deployment_id).slice(0, 8))}</a>` : "—";
    const url = item.url ? `<a class="mono" href="${esc(item.url)}" target="_blank" rel="noreferrer">${esc(item.host || item.url)}</a>` : (item.host ? `<span class="mono">${esc(item.host)}</span>` : "—");
    const gate = gateEnabled
      ? td(item.gate_status ? `<span class="badge ${gateTones[item.gate_status] || "muted"}">${esc(gateLabels[item.gate_status] || item.gate_status)}</span><div class="cell-sub">审批 ${esc(String(item.gate_approvals || 0))}/${esc(String(item.gate_required || 0))}</div>${item.gate_detail ? `<div class="cell-sub" data-full="${esc(item.gate_detail)}">${esc(shortDigest(item.gate_detail, 34))}</div>` : ""}` : `<span class="badge muted">未评估</span>`, "col-optional")
      : null;
    const actions = [];
    if (open && editable) {
      actions.push(`<button class="btn sm" type="button" data-action="preview-renew" data-id="${esc(item.id)}" data-project="${esc(projectId)}" data-pr="${esc(String(item.pr_number))}" data-ttl="${esc(String(project.preview_ttl_minutes || 1440))}">续期</button>`);
      if (gateEnabled) actions.push(`<button class="btn sm" type="button" data-action="preview-gate-refresh" data-id="${esc(item.id)}" data-project="${esc(projectId)}">刷新门禁</button>`);
      actions.push(`<button class="btn sm danger" type="button" data-action="preview-close" data-id="${esc(item.id)}" data-project="${esc(projectId)}" data-pr="${esc(String(item.pr_number))}">关闭清理</button>`);
    }
    const cells = [
      td(`<span class="cell-title">${esc(provider)} #${esc(String(item.pr_number))}</span><div class="cell-sub">${esc(item.provider === "github" ? "GitHub" : "GitLab")}</div>`),
      td(`${esc(item.title || "—")}<div class="cell-sub">${esc(branch)}${item.commit_sha ? ` · <span class="mono" data-full="${esc(item.commit_sha)}">${esc(item.commit_sha.slice(0, 8))}</span>` : ""}</div>`),
      td(`${previewBadge(item.status)}${item.error_code ? `<div class="cell-sub mono">${esc(item.error_code)}</div>` : ""}${item.error_detail ? `<div class="cell-sub" data-full="${esc(item.error_detail)}">${esc(shortDigest(item.error_detail, 40))}</div>` : ""}`),
      td(build),
      td(deployment, "col-optional"),
    ];
    if (gate) cells.push(gate);
    cells.push(
      td(url, "col-optional"),
      td(`${esc(fmtTime(item.expires_at))}${item.expires_reminded_at ? `<div class="cell-sub">已发送到期提醒</div>` : ""}${item.closed_at ? `<div class="cell-sub">关闭 ${esc(fmtTime(item.closed_at))}</div>` : ""}`, "col-optional"),
      td(`<div class="actions">${actions.length ? actions.join("") : "—"}</div>`, "right"),
    );
    return cells;
  });
  const heads = [th("PR / MR"), th("标题 / 分支"), th("状态"), th("构建"), th("部署", "col-optional")];
  if (gateEnabled) heads.push(th("门禁", "col-optional"));
  heads.push(th("访问地址", "col-optional"), th("有效期", "col-optional"), th("", "right"));
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">PR / MR 预览环境</div><div class="card-sub">每个 PR/MR 使用独立应用名与域名；关闭/合并或到期后自动清理集群资源</div></div><div class="right"><span class="badge ${items.some((item) => !["CLOSED", "EXPIRED"].includes(item.status)) ? "warn" : "muted"}">活跃 ${items.filter((item) => !["CLOSED", "EXPIRED"].includes(item.status)).length}</span></div></div>
      <div class="card-body tight">${table(heads, rows, project.preview_enabled ? "尚未收到 PR/MR 事件。在 GitHub/GitLab Webhook 中勾选 Pull request / Merge request 事件即可自动触发。" : "PR/MR 预览环境已关闭。")}</div>
    </div>`;
}

function confirmRenewPreview(projectId, previewId, prNumber, defaultMinutes) {
  const ttl = Number(defaultMinutes) || 1440;
  openModal(`续期预览环境 #${prNumber || ""}`, `
    <form id="preview-renew-form" data-form="preview-renew" data-project="${esc(projectId)}" data-preview="${esc(previewId)}" class="stack-form">
      <label class="field">延长时长（分钟）<input name="extend_minutes" type="number" min="15" max="10080" step="5" value="${esc(String(Math.min(ttl, 10080)))}" required></label>
      ${notice("info", "在原到期时间上叠加延长；续期后会清空到期提醒标记，最多保留 10080 分钟。")}
    </form>`, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="submit" form="preview-renew-form">确认续期</button>`);
}

async function submitPreviewRenew(form) {
  const projectId = form.dataset.project;
  const previewId = form.dataset.preview;
  const extendMinutes = Number(field(form, "extend_minutes").value) || 0;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/previews/${previewId}/renew`, {
    method: "POST",
    body: { extend_minutes: extendMinutes },
  });
  closeModal();
  toast(`预览环境已续期至 ${fmtTime(data.preview && data.preview.expires_at)}`, "ok");
  await loadProjectPreviews(projectId, true).catch(() => {});
  renderCurrent();
}

async function refreshPreviewGate(projectId, previewId, button) {
  if (button) setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/previews/${previewId}/gate/refresh`, { method: "POST", body: {} });
    const status = data.preview && data.preview.gate_status;
    const labels = { PENDING: "等待中", SUCCESS: "已通过", FAILURE: "未通过" };
    toast(`门禁状态：${labels[status] || status || "已刷新"}`, status === "SUCCESS" ? "ok" : status === "FAILURE" ? "warn" : "info");
    await loadProjectPreviews(projectId, true).catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    if (button) setBusy(button, false);
  }
}

function confirmClosePreview(projectId, previewId, prNumber) {
  openModal(`关闭预览环境 #${prNumber || ""}`, `
    <p>将删除该 PR/MR 在目标 namespace 中的 Deployment / Service / Ingress 及平台托管的 ConfigMap / Secret。</p>
    ${notice("warn", "关闭后该预览链接失效；重新打开 PR/MR 或推送新提交会重新创建。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-close-preview" data-id="${esc(previewId)}" data-project="${esc(projectId)}">确认关闭并清理</button>`);
}

async function closeProjectPreview(projectId, previewId, button) {
  if (button) setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/previews/${previewId}/close`, { method: "POST", body: {} });
    closeModal();
    toast(data.warning ? `预览已关闭（${data.warning}）` : "预览环境已关闭并清理集群资源", data.warning ? "warn" : "ok");
    await loadProjectPreviews(projectId, true).catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    if (button) setBusy(button, false);
  }
}

function projectApprovalsCard(projectId) {
  if (!can("deployment.read")) return "";
  const entry = state.projectApprovals[projectId];
  const items = (entry && entry.items) || [];
  const sorted = items.slice().sort((a, b) => {
    const pa = a.status === "PENDING" ? 0 : 1;
    const pb = b.status === "PENDING" ? 0 : 1;
    if (pa !== pb) return pa - pb;
    return new Date(b.created_at) - new Date(a.created_at);
  });
  const canApprove = can("deployment.approve");
  const canCreate = can("deployment.create");
  const canConfirm = can("deployment.confirm");
  const rows = sorted.map((item) => {
    const votes = item.votes || [];
    const approves = votes.filter((vote) => vote.decision === "APPROVE").length;
    const rejects = votes.filter((vote) => vote.decision === "REJECT").length;
    const self = item.requested_by && state.user && item.requested_by === state.user.id;
    const progress = `同意 ${approves}/${item.required_approvals || 1}${rejects ? ` · 拒绝 ${rejects}` : ""}`;
    const voteNames = votes.map((vote) => `${vote.approver_display_name || vote.approver_email || String(vote.user_id).slice(0, 8)}:${vote.decision === "APPROVE" ? "同意" : "拒绝"}`).join(" · ");
    const source = item.source_deployment_id
      ? `${esc(item.from_environment || "上一环境")} → <a class="mono" href="#/deployments/${esc(item.source_deployment_id)}" data-full="${esc(item.source_deployment_id)}">${esc(String(item.source_deployment_id).slice(0, 8))}</a>`
      : "直接部署";
    const requester = item.requested_by ? `<span class="mono" data-full="${esc(item.requested_by)}">${esc(String(item.requested_by).slice(0, 8))}</span>` : "系统 / 自动晋级";
    let actions = "";
    if (item.status === "PENDING") {
      if (canApprove && !self) {
        actions += `<button class="btn sm primary" type="button" data-action="approval-decide" data-decision="APPROVE" data-id="${item.id}" data-project="${projectId}">同意</button>
          <button class="btn sm danger" type="button" data-action="approval-decide" data-decision="REJECT" data-id="${item.id}" data-project="${projectId}">拒绝</button>`;
      } else if (canApprove && self) {
        actions += `<span class="tip" title="发起人不能审批自己的请求">发起人不可审批</span>`;
      }
      if (canCreate) actions += `<button class="btn sm" type="button" data-action="approval-remind" data-id="${item.id}" data-project="${projectId}">催办</button>
        <button class="btn sm" type="button" data-action="approval-cancel" data-id="${item.id}" data-project="${projectId}">取消</button>`;
    } else if (item.status === "APPROVED") {
      if (item.deployment_id) actions += `<a class="btn sm" href="#/deployments/${esc(item.deployment_id)}">查看部署</a>`;
      else if (canConfirm) actions += `<button class="btn sm primary" type="button" data-action="approval-execute" data-id="${item.id}" data-project="${projectId}">重试执行</button>`;
      if (item.execution_error) actions += `<div class="hint" data-full="${esc(item.execution_error)}">执行失败：${esc(shortDigest(item.execution_error, 40))}</div>`;
    }
    return [
      td(`${approvalBadge(item.status)}${item.decision_note ? `<div class="cell-sub">${esc(item.decision_note)}</div>` : ""}`),
      td(`<b>${esc(item.target_environment || "—")}</b>`),
      td(source, "col-optional"),
      td(truncHtml(item.image_digest, 19), "col-optional"),
      td(`${esc(progress)}${voteNames ? `<div class="cell-sub">${esc(voteNames)}</div>` : ""}`, "col-optional"),
      td(requester, "col-optional"),
      td(`${esc(fmtTime(item.created_at))}${item.status === "PENDING" && item.expires_at ? `<div class="cell-sub">至 ${esc(fmtTime(item.expires_at))}</div>` : ""}${item.reminder_count ? `<div class="cell-sub">已催办 ${esc(String(item.reminder_count))} 次</div>` : ""}`, "col-optional"),
      td(`<div class="actions">${actions || "—"}</div>`, "right"),
    ];
  });
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">环境审批</div><div class="card-sub">受审批保护的环境在审批通过后才会部署；发起人不能审批自己的请求</div></div><div class="right"><span class="badge ${sorted.some((item) => item.status === "PENDING") ? "warn" : "muted"}">待审批 ${sorted.filter((item) => item.status === "PENDING").length}</span></div></div>
      <div class="card-body tight">${table([th("状态"), th("目标环境"), th("来源", "col-optional"), th("镜像 digest", "col-optional"), th("审批进度", "col-optional"), th("发起人", "col-optional"), th("创建时间", "col-optional"), th("", "right")], rows, "暂无环境审批请求。")}</div>
    </div>`;
}

function projectDepsTab(projectId, deps) {
  const key = `pdeps:${projectId}`;
  const ls = listState(key);
  const query = (ls.q || "").trim().toLowerCase();
  const project = projectOf(projectId) || { id: projectId };
  const envName = (dep) => deploymentEnvName(project, dep);
  const currentIds = currentDeploymentIds(project, deps);
  const statuses = [...new Set(deps.map((dep) => dep.status))];
  const envs = [...new Set(deps.map(envName))];
  const filtered = deps.filter((dep) => {
    if (ls.status && dep.status !== ls.status) return false;
    if (ls.env && envName(dep) !== ls.env) return false;
    if (!query) return true;
    return [dep.id, dep.revision, dep.environment, dep.namespace, dep.app_name, dep.image_digest, dep.error_code, dep.build_commit, dep.build_ref].join(" ").toLowerCase().includes(query);
  });
  const { rows, total, ls: current } = paginate(filtered, key);
  const body = rows.map((dep) => [
    td(`<a class="cell-title" href="#/deployments/${dep.id}">revision ${dep.revision}</a>${currentIds.has(dep.id) ? ` <span class="badge ok">当前生效</span>` : ""}<div class="cell-sub mono" data-full="${esc(dep.id)}">${esc(dep.id.slice(0, 8))}</div>`),
    td(badge(dep.status)),
    td(`<span class="cell-title">${esc(envName(dep))}</span><div class="cell-sub mono">${esc(dep.namespace || "—")}</div>`),
    td(deploymentBuildText(dep)),
    td(truncHtml(dep.image_digest, 19), "col-optional"),
    td(esc(dep.error_code || "—"), "col-optional"),
    td(esc(fmtTime(dep.created_at)), "col-optional"),
    td(`<div class="actions"><a class="btn sm" href="#/deployments/${dep.id}">详情</a></div>`, "right"),
  ]);
  return `<div class="stack">
      ${projectPreviewsCard(projectId)}
      ${projectApprovalsCard(projectId)}
      <div class="card">
      <div class="card-head">
        <div><div class="card-title">部署记录</div><div class="card-sub">共 ${deps.length} 条${filtered.length !== deps.length ? ` · 筛选命中 ${filtered.length} 条` : ""} · 回滚会生成新的 revision，不重新构建；打开部署详情可查看该环境的 ConfigMap / Secret 实时列表</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索 revision / 环境 / namespace" value="${esc(current.q || "")}" data-filter="${esc(key)}.q">
          <select class="filter-select" data-filter="${esc(key)}.env">
            <option value="">全部环境</option>
            ${envs.map((name) => `<option value="${esc(name)}" ${current.env === name ? "selected" : ""}>${esc(name)}</option>`).join("")}
          </select>
          <select class="filter-select" data-filter="${esc(key)}.status">
            <option value="">全部状态</option>
            ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="${esc(key)}">${current.dense ? "标准" : "紧凑"}</button>
          <button class="btn primary sm" type="button" data-action="deploy-new" data-project="${projectId}" ${disabledAttr(can("deployment.create"), "deployment.create")}>新建部署</button>
        </div>
      </div>
      <div class="card-body tight">
        ${table([th("Revision"), th("状态"), th("环境 / Namespace"), th("来源构建"), th("镜像 digest", "col-optional"), th("错误码", "col-optional"), th("时间", "col-optional"), th("", "right")], body, deps.length ? "没有符合筛选条件的部署记录。" : "暂无部署记录。", current.dense)}
        ${pager(key, total, current.page, current.size, filtered.length)}
      </div>
    </div>
    </div>`;
}

// projectClusterTab：项目级“集群 YAML + Pod 日志”入口。
// 按环境取最新一次部署，展示集群当前 YAML（可切到部署清单）与 Pod 列表/日志。
function clusterDeploymentChoices(project, deps) {
  // 优先选该环境的当前生效部署（最近一次 SUCCEEDED），没有成功记录时回退到最近一次尝试。
  return currentDeploymentsByEnv(project, deps)
    .filter((item) => item.current || item.latest)
    .map((item) => ({ env: item.env, dep: item.current || item.latest, current: Boolean(item.current) }));
}

function ensureProjectClusterSelection(project, deps, query) {
  const choices = clusterDeploymentChoices(project, deps);
  if (!choices.length) return null;
  const queryDep = query ? query.get("dep") : "";
  const current = state.projectCluster[project.id] || {};
  let id = current.deploymentId;
  if (queryDep && choices.some((item) => item.dep.id === queryDep)) id = queryDep;
  if (!choices.some((item) => item.dep.id === id)) id = choices[0].dep.id;
  if (id !== current.deploymentId) state.projectCluster[project.id] = { ...current, deploymentId: id };
  return choices.find((item) => item.dep.id === id).dep;
}

function projectClusterTab(project, deps, dep) {
  if (!dep) {
    return `<div class="card">
        <div class="card-head"><div><div class="card-title">集群 YAML 与 Pod 日志</div><div class="card-sub">部署后在这里查看该项目在集群中的实际 YAML 与 Pod 日志</div></div></div>
        <div class="card-body">${emptyState("还没有部署记录", "完成一次部署后，这里会展示该环境在集群中的 YAML、Pod 状态与日志入口。", `<a class="btn primary" href="#/deploy?project=${project.id}">新建部署</a>`)}</div>
      </div>`;
  }
  const choices = clusterDeploymentChoices(project, deps);
  const options = choices.map((item) => `<option value="${item.dep.id}" ${item.dep.id === dep.id ? "selected" : ""}>${esc(item.env)} · revision ${item.dep.revision} · ${esc(item.dep.status)}${item.current ? " · 当前生效" : ""}</option>`).join("");
  return `<div class="stack">
      <div class="card">
        <div class="card-head">
          <div><div class="card-title">集群 YAML 与 Pod 日志</div><div class="card-sub">按环境查看该项目当前生效部署在集群中的 YAML 与 Pod 日志；切换环境可查看对应 target / namespace</div></div>
          <div class="right"><span class="badge outline">${esc(dep.namespace || "—")}</span></div>
        </div>
        <div class="card-body">
          <div class="inline-form">
            <label class="field grow">环境 / 部署
              <select data-cluster-dep="${project.id}">${options}</select>
            </label>
            <div class="inline-form-actions">
              <a class="btn" href="#/deployments/${dep.id}">部署详情</a>
              <button class="btn" type="button" data-action="cluster-refresh">刷新</button>
            </div>
          </div>
          <div class="summary-list" style="margin-top:12px">
            <div class="summary-row"><b>当前部署</b><span><a class="mono" href="#/deployments/${dep.id}">revision ${dep.revision}</a> · ${badge(dep.status)}${dep.status === "SUCCEEDED" ? ` <span class="badge ok">当前生效</span>` : ""} · ${esc(fmtTime(dep.created_at))}</span></div>
            <div class="summary-row"><b>来源构建</b><span>${deploymentBuildText(dep)}</span></div>
            <div class="summary-row"><b>应用 / namespace</b><span><span class="mono">${esc(dep.app_name || "—")}</span> / <span class="mono">${esc(dep.namespace || "—")}</span></span></div>
            <div class="summary-row"><b>镜像 digest</b><span class="mono">${esc(dep.image_digest || "—")}</span></div>
          </div>
        </div>
      </div>
      ${deploymentYamlCard(dep)}
      ${deploymentPodsLogCard(dep)}
    </div>`;
}

function projectSettingsTab(project, projectId, detail) {
  const sc = (detail && detail.source_connection) || {};
  const editable = can("project.update");
  const refsEntry = state.projectRefs[project.id];
  const branches = (refsEntry && refsEntry.items) || [];
  const branchListID = `project-branches-${project.id}`;
  const branchDatalist = branches.length
    ? `<datalist id="${esc(branchListID)}">${branches.map((item) => `<option value="${esc(item)}"></option>`).join("")}</datalist>`
    : "";
  const branchHint = refsEntry && refsEntry.error
    ? `<span class="hint">分支列表加载失败，可手动输入默认分支</span>`
    : `<span class="hint">可从仓库分支列表选择；变更保存后会重新校验仓库</span>`;
  const targets = state.targets || [];
  const targetOptions = `<option value="">不绑定</option>` + targets.map((target) => `<option value="${target.id}" ${project.target_id === target.id ? "selected" : ""}>${esc(target.name)} · ${esc(target.namespace)}</option>`).join("");
  const registryOptions = `<option value="">不绑定（构建时选择）</option>` + registryCredentials().map((cred) => `<option value="${cred.id}" ${project.registry_credential_id === cred.id ? "selected" : ""}>${esc(credentialOptionLabel(cred, project.registry_credential_id === cred.id))}</option>`).join("");
  const targetField = can("target.read")
    ? `<label class="field">绑定目标<select name="target_id">${targetOptions}</select>${targets.length ? "" : `<span class="hint">还没有 Kubernetes target。${can("target.create") ? `<button class="help-inline-link" type="button" data-action="target-drawer" data-preset="${esc(project.name)}" data-project="${project.id}">添加并绑定 K8s 集群</button>` : "请让有权限的成员添加"}</span>`}</label>`
    : `<div class="field">绑定目标<div class="input">${esc(project.target_id || "未绑定")}</div></div>`;
  const registryField = can("credential.read")
    ? `<label class="field">镜像仓库凭证<select name="registry_credential_id">${registryOptions}</select>${registryCredentials().length ? "" : `<span class="hint">还没有镜像仓库凭证。${canAny(["credential.create_private", "credential.create_shared"]) ? `<button class="help-inline-link" type="button" data-action="credential-drawer" data-type="registry">创建镜像仓库凭证</button>` : "请让有权限的成员创建"}</span>`}</label>`
    : `<div class="field">镜像仓库凭证<div class="input">${esc(project.registry_credential_id || "未绑定")}</div></div>`;
  const windowDays = new Set(((project.deploy_window_days || "").split(",")).map((item) => item.trim()).filter(Boolean));
  const dayBoxes = ["日", "一", "二", "三", "四", "五", "六"].map((label, day) => `
            <label class="check-field"><input type="checkbox" data-deploy-window-day value="${day}" ${windowDays.has(String(day)) ? "checked" : ""}><span>周${label}</span></label>`).join("");
  const windowSummary = project.deploy_window_enabled
    ? `每天 ${project.deploy_window_start}–${project.deploy_window_end}${project.deploy_window_days ? "（限指定星期）" : ""}${project.deploy_window_tz ? ` · ${project.deploy_window_tz}` : ""}`
    : "未启用";
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">项目设置</div><div class="card-sub">修改基础字段；变更分支或 Dockerfile 会重新校验仓库</div></div><div class="right"><span class="badge outline">${editable ? "可编辑" : "只读"}</span></div></div>
      <div class="card-body">
        ${editable ? "" : notice("warn", esc(permissionTip("project.update")))}
        <form data-form="project-edit" data-project="${project.id}" class="stack-form">
          <div class="form-section">
            <div class="form-section-title">基础</div>
            <div class="form-grid">
              <label class="field"><span class="label">项目名称<span class="req-badge">必填</span></span><input name="name" value="${esc(project.name)}" required></label>
              <label class="field">默认分支<input name="default_branch" value="${esc(sc.default_branch || "")}" list="${esc(branchListID)}" placeholder="main">${branchDatalist}${branchHint}</label>
              <label class="field">Dockerfile 路径<input name="dockerfile_path" value="${esc(project.dockerfile_path || "Dockerfile")}" placeholder="Dockerfile"></label>
              <label class="field">镜像仓库<input name="image_repository" value="${esc(project.image_repository || "")}" placeholder="namespace/app"></label>
              <label class="field">构建超时（秒）<input name="build_timeout_seconds" type="number" min="60" max="14400" step="60" value="${esc(project.build_timeout_seconds || "")}" placeholder="留空使用全局默认"><span class="hint">留空回退全局 runtime.build_timeout；范围 60-14400 秒</span></label>
              <label class="field">构建并发上限<input name="max_concurrent_builds" type="number" min="0" max="20" step="1" value="${esc(project.max_concurrent_builds || 0)}"><span class="hint">同一项目同时 BUILDING/PUSHING 的构建数；0 表示不限制，超出后新构建保持 QUEUED 排队</span></label>
              ${targetField}
              ${registryField}
            </div>
          </div>
          <div class="form-section">
            <div class="form-section-title">发布自动化</div>
            <div class="form-grid">
              <label class="check-field"><input type="checkbox" name="auto_deploy_enabled" ${project.auto_deploy_enabled ? "checked" : ""}><span>构建成功后立即自动发布</span></label>
              <label class="field">自动发布分支 / tag<input name="auto_deploy_refs" value="${esc((project.auto_deploy_refs || []).join(", "))}" placeholder="留空表示所有分支"><span class="hint">逗号分隔、精确匹配；留空表示任意分支或 tag 的构建成功都自动发布</span></label>
              <label class="check-field"><input type="checkbox" name="deploy_window_enabled" ${project.deploy_window_enabled ? "checked" : ""}><span>启用定时发布窗口</span></label>
              <div class="field"><span class="label-hint">每天时间窗口（服务器每分钟检查一次）</span>
                <div class="row">
                  <input name="deploy_window_start" type="time" value="${esc(project.deploy_window_start || "02:00")}" aria-label="窗口开始">
                  <span class="hint">至</span>
                  <input name="deploy_window_end" type="time" value="${esc(project.deploy_window_end || "05:00")}" aria-label="窗口结束">
                </div>
                <span class="hint">窗口内自动发布最近一次成功构建的镜像；已在运行的镜像不重复发布</span>
              </div>
              <div class="field wide"><span class="label-hint">限定星期（不勾选表示每天）</span>
                <div class="row">${dayBoxes}</div>
              </div>
              <label class="field">时区<input name="deploy_window_tz" value="${esc(project.deploy_window_tz || "")}" placeholder="留空使用服务器时区，如 Asia/Shanghai"><span class="hint">IANA 时区名；留空按控制面所在时区判断窗口</span></label>
            </div>
          </div>
          <div class="summary-list">
            <div class="summary-row"><b>来源类型</b><span>${esc(sourceLabel(project.source_kind))}</span></div>
            <div class="summary-row"><b>仓库 / 路径</b><span>${esc(project.repo_ref || "—")}</span></div>
            <div class="summary-row"><b>最近校验</b><span>${esc(fmtTime(sc.last_validated_at))}</span></div>
            <div class="summary-row"><b>定时发布窗口</b><span>${esc(windowSummary)}${project.deploy_window_last_run ? ` · 上次触发 ${esc(fmtTime(project.deploy_window_last_run))}` : ""}</span></div>
          </div>
          <div class="form-actions">
            <button class="btn primary" type="submit" ${editable ? "" : `disabled title="${esc(permissionTip("project.update"))}"`}>保存修改</button>
            <button class="btn" type="button" data-action="validate-project" data-project="${project.id}" ${disabledAttr(can("project.update"), "project.update")}>重新校验项目</button>
            <button class="btn danger" type="button" disabled title="${esc(can("project.delete") ? "项目删除 API 尚未开放" : permissionTip("project.delete"))}">删除项目（未开放）</button>
          </div>
        </form>
      </div>
    </div>
    ${projectEnvironmentsCard(project)}
    ${projectAutoDeployRulesCard(project)}
    ${projectWebhookCard(project)}
    ${projectNotifyCard(project)}`;
}

// 项目设置里的部署环境与晋级链：有序环境列表，每个环境绑定一个 target。
function projectEnvironmentsCard(project) {
  const editable = can("project.update");
  const disabled = disabledAttr(editable, "project.update");
  const entry = state.projectEnvironments[project.id];
  if (!entry) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">部署环境与晋级链</div><div class="card-sub">dev / staging / prod 等有序环境</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">部署环境暂未加载或不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const draft = entry.draft || [];
  const targets = state.targets || [];
  const targetName = (id) => {
    const t = targets.find((item) => item.id === id);
    return t ? `${t.name} · ${t.namespace}` : id;
  };
  const targetOptions = (selected) => `<option value="">选择 target</option>${targets.map((t) => `<option value="${t.id}" ${t.id === selected ? "selected" : ""}>${esc(t.name)} · ${esc(t.namespace)}${t.base_domain ? ` · ${esc(t.base_domain)}` : ""}</option>`).join("")}`;
  const rows = draft.length
    ? draft.map((env, index) => `<div class="env-row" data-env-row data-index="${index}">
        <span class="env-index">${index + 1}</span>
        <input data-env-name value="${esc(env.name || "")}" placeholder="dev" ${editable ? "" : "disabled"} aria-label="环境名称">
        <select data-env-target ${editable ? "" : "disabled"} aria-label="目标 target">${targetOptions(env.target_id)}</select>
        <label class="check-field env-auto" title="当前环境部署成功后自动晋级到下一个环境"><input type="checkbox" data-env-auto ${env.auto_promote ? "checked" : ""} ${!editable || index === draft.length - 1 ? "disabled" : ""}><span>自动晋级</span></label>
        <label class="check-field env-approval" title="进入该环境的部署/晋级需要其他审批人同意"><input type="checkbox" data-env-approval ${env.approval_required ? "checked" : ""} ${editable ? "" : "disabled"}><span>需审批</span></label>
        <label class="field env-approval-count" title="需要多少个不同审批人同意（发起人不能审批自己的请求）"><select data-env-approval-count ${!editable || !env.approval_required ? "disabled" : ""}>
          ${[1, 2, 3, 4, 5].map((n) => `<option value="${n}" ${Number(env.approval_count || 1) === n ? "selected" : ""}>${n} 人</option>`).join("")}
        </select></label>
        <label class="field env-approval-ttl" title="审批有效期（分钟），过期自动标记 EXPIRED"><input type="number" data-env-approval-ttl min="5" max="10080" step="5" value="${esc(String(Number(env.approval_ttl_minutes) || 1440))}" ${!editable || !env.approval_required ? "disabled" : ""} aria-label="审批有效期分钟"></label>
        <div class="actions">
          <button class="btn sm" type="button" data-action="env-move-up" data-project="${project.id}" data-index="${index}" ${disabled || index === 0 ? "disabled" : ""} title="上移">↑</button>
          <button class="btn sm" type="button" data-action="env-move-down" data-project="${project.id}" data-index="${index}" ${disabled || index === draft.length - 1 ? "disabled" : ""} title="下移">↓</button>
          <button class="btn sm danger" type="button" data-action="env-remove" data-project="${project.id}" data-index="${index}" ${disabled}>移除</button>
        </div>
      </div>`).join("")
    : `<div class="empty-inline">还没有配置部署环境。添加环境并按顺序绑定 target；只配置一个环境时也可用于显式选择部署目标。</div>`;
  const targetHint = targets.length
    ? ""
    : `<p class="hint">还没有 Kubernetes target。${can("target.create") ? `<button class="help-inline-link" type="button" data-action="target-drawer" data-preset="${esc(project.name)}" data-project="${project.id}">添加 K8s 目标</button>` : "请让有权限的成员添加"}</p>`;
  const primary = draft[0] ? ` · 当前主环境 <b>${esc(draft[0].name || "未命名")}</b>（${esc(targetName(draft[0].target_id))}）` : "";
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">部署环境与晋级链</div><div class="card-sub">按顺序形成晋级链：第一个环境是主环境/自动发布目标；后续环境可从上一环境最近一次成功部署晋级，不重新构建${primary}</div></div><div class="right"><span class="badge outline">${draft.length} 个环境</span></div></div>
      <div class="card-body">
        ${editable ? "" : notice("warn", esc(permissionTip("project.update")))}
        ${notice("info", "保存后项目默认 target 会同步为第一个环境的目标；部署向导步骤 1 可选择环境，部署详情可将成功部署晋级到下一环境。「自动晋级」开启后，该环境部署成功会自动晋级到下一环境（最后一个环境不可开启，默认关闭）。「需审批」开启后，进入该环境的部署/晋级（含自动晋级）需审批人数同意（1-5 人，发起人不能审批自己的请求；关闭则立即部署），审批有效期默认 1440 分钟，过期自动失效并通知。")}
        ${targetHint}
        <form data-form="project-environments" data-project="${project.id}" class="stack-form">
          <div class="env-list">${rows}</div>
          <div class="form-actions">
            <button class="btn" type="button" data-action="env-add" data-project="${project.id}" ${disabled}>+ 添加环境</button>
            <button class="btn primary" type="submit" ${disabled}>保存环境与晋级链</button>
          </div>
        </form>
      </div>
    </div>`;
}

async function loadProjectEnvironments(projectId, force = false) {
  const cached = state.projectEnvironments[projectId];
  if (!force && cached && Date.now() - (cached.loadedAt || 0) < 8000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/environments`);
  const items = data.items || [];
  state.projectEnvironments[projectId] = {
    items,
    draft: items.map((env) => ({
      name: env.name || "", target_id: env.target_id || "", auto_promote: !!env.auto_promote,
      approval_required: !!env.approval_required, approval_count: Number(env.approval_count) || 1,
      approval_ttl_minutes: Number(env.approval_ttl_minutes) || 1440,
    })),
    loadedAt: Date.now(),
  };
  return state.projectEnvironments[projectId];
}

function syncEnvironmentDraft(projectId) {
  const entry = state.projectEnvironments[projectId];
  if (!entry) return;
  const form = document.querySelector(`[data-form="project-environments"][data-project="${projectId}"]`);
  if (form) {
    entry.draft = Array.from(form.querySelectorAll("[data-env-row]")).map((row) => ({
      name: (row.querySelector("[data-env-name]") || {}).value || "",
      target_id: (row.querySelector("[data-env-target]") || {}).value || "",
      auto_promote: !!((row.querySelector("[data-env-auto]") || {}).checked),
      approval_required: !!((row.querySelector("[data-env-approval]") || {}).checked),
      approval_count: Number((row.querySelector("[data-env-approval-count]") || {}).value) || 1,
      approval_ttl_minutes: Number((row.querySelector("[data-env-approval-ttl]") || {}).value) || 1440,
    }));
  } else if (!entry.draft) {
    entry.draft = (entry.items || []).map((env) => ({
      name: env.name || "", target_id: env.target_id || "", auto_promote: !!env.auto_promote,
      approval_required: !!env.approval_required, approval_count: Number(env.approval_count) || 1,
      approval_ttl_minutes: Number(env.approval_ttl_minutes) || 1440,
    }));
  }
}

async function submitProjectEnvironments(form) {
  const projectId = form.dataset.project;
  const rows = Array.from(form.querySelectorAll("[data-env-row]")).map((row) => ({
    name: ((row.querySelector("[data-env-name]") || {}).value || "").trim(),
    target_id: (row.querySelector("[data-env-target]") || {}).value || "",
    auto_promote: !!((row.querySelector("[data-env-auto]") || {}).checked),
    approval_required: !!((row.querySelector("[data-env-approval]") || {}).checked),
    approval_count: Number((row.querySelector("[data-env-approval-count]") || {}).value) || 1,
    approval_ttl_minutes: Number((row.querySelector("[data-env-approval-ttl]") || {}).value) || 1440,
  }));
  for (const row of rows) {
    if (!row.name) throw new Error("每个部署环境都需要填写名称");
    if (!row.target_id) throw new Error(`环境 ${row.name} 还没有选择 target`);
    if (row.approval_count < 1 || row.approval_count > 5) throw new Error(`环境 ${row.name} 的审批人数必须在 1-5 之间`);
    if (row.approval_ttl_minutes < 5 || row.approval_ttl_minutes > 10080) throw new Error(`环境 ${row.name} 的审批有效期必须在 5-10080 分钟之间`);
  }
  if (rows.some((row) => row.auto_promote) && rows[rows.length - 1].auto_promote) {
    throw new Error("最后一个环境没有下一环境，不能开启自动晋级");
  }
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/environments`, {
    method: "PUT",
    body: { environments: rows },
  });
  const items = data.items || [];
  state.projectEnvironments[projectId] = {
    items,
    draft: items.map((env) => ({
      name: env.name || "", target_id: env.target_id || "", auto_promote: !!env.auto_promote,
      approval_required: !!env.approval_required, approval_count: Number(env.approval_count) || 1,
      approval_ttl_minutes: Number(env.approval_ttl_minutes) || 1440,
    })),
    loadedAt: Date.now(),
  };
  if (data.project) {
    const idx = state.projects.findIndex((item) => item.id === projectId);
    if (idx >= 0) state.projects[idx] = data.project;
    if (state.details[projectId] && state.details[projectId].data) state.details[projectId].data.project = data.project;
  }
  toast("部署环境与晋级链已保存", "ok");
  renderCurrent();
}

// 项目设置里的自动发布规则：按 ref 类型与模式匹配，并决定自动发布到哪个环境。
function projectAutoDeployRulesCard(project) {
  const editable = can("project.update");
  const disabled = disabledAttr(editable, "project.update");
  const entry = state.projectAutoDeployRules[project.id];
  if (!entry) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">自动发布规则</div><div class="card-sub">按分支 / Tag 匹配并选择部署环境</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">自动发布规则暂未加载或不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const items = entry.items || [];
  const maxRules = Number(entry.max_rules) || 50;
  const envs = (state.projectEnvironments[project.id] && state.projectEnvironments[project.id].items) || [];
  const envLabel = (name) => name ? esc(name) : `主环境${envs[0] ? `（${esc(envs[0].name)}）` : ""}`;
  const refKindLabel = { any: "任意", branch: "分支", tag: "Tag" };
  const matchLabel = { glob: "通配符", exact: "精确", regex: "正则" };
  const heads = ["规则", "Ref 类型", "匹配方式", "部署环境", "优先级", "状态", "操作"];
  const rows = items.map((rule) => [
    td(`<span class="cell-title">${esc(rule.name)}</span><div class="cell-sub mono">${esc(rule.pattern)}</div>`),
    td(esc(refKindLabel[rule.ref_kind] || rule.ref_kind)),
    td(esc(matchLabel[rule.match_mode] || rule.match_mode)),
    td(envLabel(rule.environment)),
    td(esc(String(rule.priority))),
    td(rule.enabled ? `<span class="badge ok">启用</span>` : `<span class="badge muted">停用</span>`),
    td(`<div class="actions">
      <button class="btn sm" type="button" data-action="auto-deploy-rule-edit" data-project="${project.id}" data-rule="${rule.id}" ${disabled}>编辑</button>
      <button class="btn sm danger" type="button" data-action="auto-deploy-rule-delete" data-project="${project.id}" data-rule="${rule.id}" ${disabled}>删除</button>
    </div>`),
  ]);
  const addDisabled = !editable || items.length >= maxRules;
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">自动发布规则</div><div class="card-sub">按构建的 ref 类型与模式匹配，选择对应部署环境；优先级数字越小越先匹配</div></div><div class="right"><span class="badge outline">${items.length}/${maxRules} 条</span></div></div>
      <div class="card-body">
        ${editable ? "" : notice("warn", esc(permissionTip("project.update")))}
        ${notice("info", "配置任意规则后由规则接管自动发布：全部停用即不自动发布；未配置规则时沿用「构建成功后立即自动发布」开关与精确白名单。规则命中的分支或 Tag 也会放行 Webhook 精确白名单，以触发构建。")}
        ${table(heads, rows, "还没有配置自动发布规则。点击「新增规则」按分支或 Tag 自动发布到指定环境。")}
        <div class="form-actions">
          <button class="btn primary" type="button" data-action="auto-deploy-rule-add" data-project="${project.id}" ${addDisabled ? "disabled" : ""}>+ 新增规则</button>
          <button class="btn" type="button" data-action="auto-deploy-rule-preview" data-project="${project.id}" ${can("project.read") ? "" : "disabled"}>测试匹配</button>
        </div>
      </div>
    </div>`;
}

async function loadProjectAutoDeployRules(projectId, force = false) {
  const cached = state.projectAutoDeployRules[projectId];
  if (!force && cached && Date.now() - (cached.loadedAt || 0) < 8000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/auto-deploy-rules`);
  state.projectAutoDeployRules[projectId] = {
    items: data.items || [],
    max_rules: data.max_rules || 50,
    loadedAt: Date.now(),
  };
  return state.projectAutoDeployRules[projectId];
}

function openAutoDeployRuleModal(projectId, ruleId = "") {
  const entry = state.projectAutoDeployRules[projectId];
  const rule = ((entry && entry.items) || []).find((item) => item.id === ruleId) || {
    name: "", ref_kind: "branch", match_mode: "glob", pattern: "", environment: "", priority: 100, enabled: true,
  };
  const envs = (state.projectEnvironments[projectId] && state.projectEnvironments[projectId].items) || [];
  const primaryLabel = envs[0] ? `主环境（${envs[0].name}）` : "主环境";
  const envOptions = `<option value="">${esc(primaryLabel)}</option>${envs.map((env) => `<option value="${esc(env.name)}" ${env.name === rule.environment ? "selected" : ""}>${esc(env.name)}</option>`).join("")}`;
  openModal(ruleId ? "编辑自动发布规则" : "新增自动发布规则", `
    <form id="auto-deploy-rule-form" data-form="auto-deploy-rule" data-project="${projectId}" data-rule="${ruleId}" class="stack-form">
      <div class="form-grid">
        <label class="field">规则名称<input name="name" required maxlength="80" value="${esc(rule.name || "")}" placeholder="例如：生产 Tag 发布"></label>
        <label class="field">Ref 类型<select name="ref_kind">
          <option value="any" ${rule.ref_kind === "any" ? "selected" : ""}>任意分支或 Tag</option>
          <option value="branch" ${rule.ref_kind === "branch" ? "selected" : ""}>分支</option>
          <option value="tag" ${rule.ref_kind === "tag" ? "selected" : ""}>Tag</option>
        </select></label>
        <label class="field">匹配方式<select name="match_mode">
          <option value="glob" ${rule.match_mode === "glob" ? "selected" : ""}>通配符（* 和 ?）</option>
          <option value="exact" ${rule.match_mode === "exact" ? "selected" : ""}>精确匹配</option>
          <option value="regex" ${rule.match_mode === "regex" ? "selected" : ""}>正则表达式</option>
        </select></label>
        <label class="field">匹配模式<input name="pattern" required maxlength="255" value="${esc(rule.pattern || "")}" placeholder="release/* 或 v*"></label>
        <label class="field">部署环境<select name="environment">${envOptions}</select></label>
        <label class="field">优先级<input name="priority" type="number" min="0" max="9999" value="${esc(String(rule.priority == null ? 100 : rule.priority))}"><span class="hint">数字越小越先匹配</span></label>
        <label class="check-field"><input type="checkbox" name="enabled" ${rule.enabled ? "checked" : ""}><span>启用规则</span></label>
      </div>
      <p class="hint">通配符模式锚定匹配整个 ref 名称，* 匹配任意字符（含 /），? 匹配单个字符。规则命中的 ref 会在 Webhook 白名单之外额外放行构建。</p>
    </form>`, `<button class="btn" type="button" data-action="close-modal">取消</button><button class="btn primary" type="submit" form="auto-deploy-rule-form">保存规则</button>`);
}

async function submitAutoDeployRule(form) {
  const projectId = form.dataset.project;
  const ruleId = form.dataset.rule || "";
  const fd = new FormData(form);
  const body = {
    name: String(fd.get("name") || "").trim(),
    ref_kind: String(fd.get("ref_kind") || "any"),
    match_mode: String(fd.get("match_mode") || "glob"),
    pattern: String(fd.get("pattern") || "").trim(),
    environment: String(fd.get("environment") || ""),
    priority: Number(fd.get("priority") || 100),
    enabled: !!(form.querySelector('[name="enabled"]') || {}).checked,
  };
  const base = `/spaces/${state.space.id}/projects/${projectId}/auto-deploy-rules`;
  await api(ruleId ? `${base}/${ruleId}` : base, { method: ruleId ? "PUT" : "POST", body });
  closeModal();
  await loadProjectAutoDeployRules(projectId, true);
  renderCurrent();
  toast(ruleId ? "自动发布规则已更新" : "自动发布规则已创建", "ok");
}

function confirmDeleteAutoDeployRule(projectId, ruleId) {
  const entry = state.projectAutoDeployRules[projectId];
  const rule = ((entry && entry.items) || []).find((item) => item.id === ruleId);
  if (!rule) return;
  openModal("删除自动发布规则", `<p>确认删除规则「${esc(rule.name)}」？删除后命中的 ref 将不再自动发布。</p>`,
    `<button class="btn" type="button" data-action="close-modal">取消</button><button class="btn danger" type="button" data-action="auto-deploy-rule-delete-confirm" data-project="${projectId}" data-rule="${ruleId}">删除</button>`);
}

async function deleteAutoDeployRule(projectId, ruleId) {
  await api(`/spaces/${state.space.id}/projects/${projectId}/auto-deploy-rules/${ruleId}`, { method: "DELETE" });
  closeModal();
  await loadProjectAutoDeployRules(projectId, true);
  renderCurrent();
  toast("自动发布规则已删除", "ok");
}

function openAutoDeployRulePreviewModal(projectId) {
  openModal("测试自动发布规则", `
    <form id="auto-deploy-rule-preview-form" data-form="auto-deploy-rule-preview" data-project="${projectId}" class="stack-form">
      <p class="hint">输入分支或 Tag 名称，查看当前会命中哪条规则或旧版自动发布配置；不会创建构建或部署。</p>
      <div class="form-grid">
        <label class="field">Ref 名称<input name="ref" required placeholder="release/1.0 或 v1.2.3"></label>
        <label class="field">Ref 类型<select name="ref_kind">
          <option value="branch">分支</option>
          <option value="tag">Tag</option>
        </select></label>
      </div>
      <div id="auto-deploy-rule-preview-result"></div>
    </form>`, `<button class="btn" type="button" data-action="close-modal">关闭</button><button class="btn primary" type="submit" form="auto-deploy-rule-preview-form">测试匹配</button>`);
}

async function submitAutoDeployRulePreview(form) {
  const projectId = form.dataset.project;
  const fd = new FormData(form);
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/auto-deploy-rules/preview`, {
    method: "POST",
    body: { ref: String(fd.get("ref") || "").trim(), ref_kind: String(fd.get("ref_kind") || "branch") },
  });
  const slot = $("#auto-deploy-rule-preview-result");
  if (!slot) return;
  const matched = data.matched_rule;
  const modeLabel = data.mode === "rules" ? "规则模式" : "旧版自动发布";
  const details = matched
    ? `<div class="cell-sub">命中规则：${esc(matched.name)} · ${esc(matched.pattern)} · ${matched.environment ? `环境 ${esc(matched.environment)}` : "主环境"}</div>`
    : "";
  slot.innerHTML = notice(data.would_auto_deploy ? "info" : "warn",
    `<b>${data.would_auto_deploy ? "会触发自动发布" : "不会触发自动发布"}</b>（${modeLabel}）：${esc(data.reason || "")}${details}`);
}

// ---------- 数据任务：与工作负载发布解耦的一次性任务编排与回滚 ----------
async function loadProjectDataTasks(projectId, force = false) {
  const cached = state.dataTasks[projectId];
  if (!force && cached && Date.now() - (cached.loadedAt || 0) < 8000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/data-tasks`);
  state.dataTasks[projectId] = {
    items: data.items || [],
    recent_runs: data.recent_runs || [],
    environments: data.environments || [],
    default_timeout_seconds: data.default_timeout_seconds || 600,
    max_timeout_seconds: data.max_timeout_seconds || 3600,
    loadedAt: Date.now(),
  };
  return state.dataTasks[projectId];
}

function projectDataTasksTab(projectId, project) {
  const entry = state.dataTasks[projectId];
  const manage = can("data_task.manage");
  const canRun = can("data_task.run");
  const manageDisabled = disabledAttr(manage, "data_task.manage");
  const runDisabled = disabledAttr(canRun, "data_task.run");
  if (!entry) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">数据任务</div><div class="card-sub">与工作负载发布解耦的一次性运维 / 数据任务</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">数据任务暂未加载或不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const items = entry.items || [];
  const runs = entry.recent_runs || [];
  const envs = entry.environments || [];
  const taskById = Object.fromEntries(items.map((task) => [task.id, task]));
  const envLabel = (name) => name ? esc(name) : `主环境${envs[0] ? `（${esc(envs[0])}）` : ""}`;

  const taskHeads = ["任务", "命令", "环境", "镜像", "最近执行", "操作"];
  const taskRows = items.map((task) => {
    const last = task.last_run;
    const active = last && ["QUEUED", "RUNNING"].includes(last.status);
    const lastCell = last
      ? `${badge(last.status)}<div class="cell-sub">${esc(fmtTime(last.created_at))}</div>`
      : `<span class="hint">尚未执行</span>`;
    return [
      td(`<span class="cell-title">${esc(task.name)}</span><div class="cell-sub">${esc(task.description || "")}</div>`),
      td(`<span class="mono-wrap">${esc(task.command)}</span>${task.secret_name ? `<div class="cell-sub">Secret: ${esc(task.secret_name)}</div>` : ""}`),
      td(envLabel(task.environment)),
      td(task.image ? truncHtml(task.image, 36, "mono-wrap") : `<span class="hint">最近成功构建镜像</span>`),
      td(lastCell),
      td(`<div class="actions">
        <button class="btn sm primary" type="button" data-action="data-task-run" data-project="${projectId}" data-task="${task.id}" ${active ? "disabled" : runDisabled}>执行</button>
        <button class="btn sm" type="button" data-action="data-task-edit" data-project="${projectId}" data-task="${task.id}" ${manageDisabled}>编辑</button>
        <button class="btn sm danger" type="button" data-action="data-task-delete" data-project="${projectId}" data-task="${task.id}" ${manageDisabled}>删除</button>
      </div>`),
    ];
  });

  const runHeads = ["任务", "类型", "状态", "环境 / namespace", "时间", "操作"];
  const runRows = runs.map((run) => {
    const task = taskById[run.task_id];
    const rollbackable = run.kind === "FORWARD" && run.status === "SUCCEEDED" && task && task.rollback_command;
    return [
      td(`<span class="cell-title">${esc(run.task_name || (task && task.name) || "—")}</span><div class="cell-sub">${esc(run.command || "")}</div>`),
      td(run.kind === "ROLLBACK" ? `<span class="badge warn">回滚</span>` : `<span class="badge outline">正向执行</span>`),
      td(`${badge(run.status)}${run.error_code ? `<div class="cell-sub mono">${esc(run.error_code)}</div>` : ""}`),
      td(`${envLabel(run.environment)}<div class="cell-sub mono">${esc(run.namespace || "—")}</div>`),
      td(esc(fmtTime(run.started_at || run.created_at))),
      td(`<div class="actions">
        <button class="btn sm" type="button" data-action="data-task-log" data-project="${projectId}" data-task="${run.task_id}" data-run="${run.id}">日志</button>
        ${rollbackable ? `<button class="btn sm" type="button" data-action="data-task-rollback" data-project="${projectId}" data-task="${run.task_id}" data-run="${run.id}" ${runDisabled}>回滚</button>` : ""}
      </div>`),
    ];
  });

  return `<div class="card">
      <div class="card-head"><div><div class="card-title">数据任务</div><div class="card-sub">在目标环境的 namespace 中以一次性 Kubernetes Job 执行命令；镜像留空时使用项目最近一次成功构建的镜像产物</div></div><div class="right"><span class="badge outline">${items.length} 个任务</span></div></div>
      <div class="card-body">
        ${manage ? "" : notice("warn", esc(permissionTip("data_task.manage")))}
        ${notice("info", "任务不复存明文密钥：secret_name 引用目标 namespace 中已存在的 Secret，以 envFrom 注入执行容器；日志会做截断，请勿在命令中输出敏感信息。")}
        ${table(taskHeads, taskRows, "还没有配置数据任务。点击「新建数据任务」编排迁移、初始化或清理命令。")}
        <div class="form-actions">
          <button class="btn primary" type="button" data-action="data-task-add" data-project="${projectId}" ${manageDisabled}>+ 新建数据任务</button>
        </div>
      </div>
    </div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">最近执行记录</div><div class="card-sub">最近 ${runs.length} 次执行；列表不返回内联日志，点击「日志」查看详情</div></div></div>
      <div class="card-body">${table(runHeads, runRows, "还没有执行记录。点击任务行的「执行」创建一次一次性 Job。")}</div>
    </div>`;
}

function openDataTaskModal(projectId, taskId = "") {
  const entry = state.dataTasks[projectId] || {};
  const task = ((entry.items) || []).find((item) => item.id === taskId) || {
    name: "", description: "", environment: "", image: "", secret_name: "", command: "", rollback_command: "",
    timeout_seconds: entry.default_timeout_seconds || 600,
  };
  const envs = entry.environments || [];
  const envOptions = `<option value="">主环境${envs[0] ? `（${esc(envs[0])}）` : ""}</option>${envs.map((name) => `<option value="${esc(name)}" ${name === task.environment ? "selected" : ""}>${esc(name)}</option>`).join("")}`;
  openModal(taskId ? "编辑数据任务" : "新建数据任务", `
    <form id="data-task-form" data-form="data-task" data-project="${projectId}" data-task="${taskId}" class="stack-form">
      <div class="form-grid">
        <label class="field">任务名称<input name="name" required maxlength="64" value="${esc(task.name || "")}" placeholder="例如：数据库迁移"></label>
        <label class="field">部署环境<select name="environment">${envOptions}</select></label>
        <label class="field">镜像<input name="image" maxlength="512" value="${esc(task.image || "")}" placeholder="留空则使用最近一次成功构建的镜像"><span class="hint">仓库/镜像:tag 或 @digest；不能包含空白字符</span></label>
        <label class="field">Secret 名称<input name="secret_name" maxlength="253" value="${esc(task.secret_name || "")}" placeholder="例如：db-migration-secret"><span class="hint">目标 namespace 中已存在的 Secret，以 envFrom 注入</span></label>
        <label class="field">超时时间（秒）<input name="timeout_seconds" type="number" min="30" max="${entry.max_timeout_seconds || 3600}" value="${esc(String(task.timeout_seconds || 600))}"></label>
      </div>
      <label class="field">执行命令（/bin/sh -c）<textarea name="command" required maxlength="4000" rows="3" placeholder="npm run migrate">${esc(task.command || "")}</textarea></label>
      <label class="field">回滚命令（/bin/sh -c，可选）<textarea name="rollback_command" maxlength="4000" rows="3" placeholder="npm run migrate:down">${esc(task.rollback_command || "")}</textarea></label>
      <label class="field">描述<input name="description" maxlength="2000" value="${esc(task.description || "")}" placeholder="可选，说明任务用途"></label>
      <p class="hint">命令仅在目标环境的 namespace 中以一次性 Job 执行；Job 禁止重试，超出超时时间后自动终止。</p>
    </form>`, `<button class="btn" type="button" data-action="close-modal">取消</button><button class="btn primary" type="submit" form="data-task-form">${taskId ? "保存修改" : "创建任务"}</button>`);
}

async function submitDataTask(form) {
  const projectId = form.dataset.project;
  const taskId = form.dataset.task || "";
  const fd = new FormData(form);
  const body = {
    name: String(fd.get("name") || "").trim(),
    description: String(fd.get("description") || "").trim(),
    environment: String(fd.get("environment") || ""),
    image: String(fd.get("image") || "").trim(),
    secret_name: String(fd.get("secret_name") || "").trim(),
    command: String(fd.get("command") || "").trim(),
    rollback_command: String(fd.get("rollback_command") || "").trim(),
    timeout_seconds: Number(fd.get("timeout_seconds") || 0),
  };
  const base = `/spaces/${state.space.id}/projects/${projectId}/data-tasks`;
  await api(taskId ? `${base}/${taskId}` : base, { method: taskId ? "PATCH" : "POST", body });
  closeModal();
  await loadProjectDataTasks(projectId, true);
  renderCurrent();
  toast(taskId ? "数据任务已更新" : "数据任务已创建", "ok");
}

function confirmDeleteDataTask(projectId, taskId) {
  const entry = state.dataTasks[projectId];
  const task = ((entry && entry.items) || []).find((item) => item.id === taskId);
  if (!task) return;
  openModal("删除数据任务", `<p>确认删除数据任务「${esc(task.name)}」？已有执行记录会一并删除，进行中的执行会阻止删除。</p>`,
    `<button class="btn" type="button" data-action="close-modal">取消</button><button class="btn danger" type="button" data-action="data-task-delete-confirm" data-project="${projectId}" data-task="${taskId}">删除</button>`);
}

async function deleteDataTask(projectId, taskId) {
  await api(`/spaces/${state.space.id}/projects/${projectId}/data-tasks/${taskId}`, { method: "DELETE", body: {} });
  closeModal();
  await loadProjectDataTasks(projectId, true);
  renderCurrent();
  toast("数据任务已删除", "ok");
}

async function runDataTask(projectId, taskId, button) {
  if (button) setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/data-tasks/${taskId}/run`, { method: "POST", body: {} });
    await loadProjectDataTasks(projectId, true);
    renderCurrent();
    const status = data.run && data.run.status;
    if (status === "SUCCEEDED") toast("数据任务执行成功", "ok");
    else if (status === "FAILED") toast("数据任务执行失败，可查看日志", "err");
    else if (status === "TIMED_OUT") toast("数据任务执行超时，可查看日志", "err");
    else toast("数据任务已提交执行，请稍后刷新查看结果", "ok");
  } finally {
    if (button) setBusy(button, false);
  }
}

function confirmRollbackDataTask(projectId, taskId, runId) {
  const entry = state.dataTasks[projectId];
  const task = ((entry && entry.items) || []).find((item) => item.id === taskId);
  const run = ((entry && entry.recent_runs) || []).find((item) => item.id === runId);
  if (!task) return;
  openModal("回滚数据任务", `<p>确认回滚数据任务「${esc(task.name)}」？将沿用该次成功执行的镜像、环境与 namespace，在目标集群执行回滚命令：</p>
    <pre class="code">${esc(task.rollback_command || "")}</pre>
    ${run ? `<p class="hint">来源执行：${esc(fmtTime(run.finished_at || run.created_at))} · ${esc(run.namespace || "")}</p>` : ""}`,
    `<button class="btn" type="button" data-action="close-modal">取消</button><button class="btn danger" type="button" data-action="data-task-rollback-confirm" data-project="${projectId}" data-task="${taskId}" data-run="${runId}">执行回滚</button>`);
}

async function rollbackDataTask(projectId, taskId, runId, button) {
  if (button) setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/data-tasks/${taskId}/runs/${runId}/rollback`, { method: "POST", body: {} });
    closeModal();
    await loadProjectDataTasks(projectId, true);
    renderCurrent();
    const status = data.run && data.run.status;
    if (status === "SUCCEEDED") toast("回滚执行成功", "ok");
    else if (status === "FAILED" || status === "TIMED_OUT") toast("回滚执行失败，可查看日志", "err");
    else toast("回滚已提交执行，请稍后刷新查看结果", "ok");
  } finally {
    if (button) setBusy(button, false);
  }
}

async function showDataTaskRunLog(projectId, taskId, runId) {
  openModal("数据任务执行日志", `<div id="data-task-log-body">${notice("info", "加载执行日志…")}</div>`,
    `<button class="btn" type="button" data-action="close-modal">关闭</button>`);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/data-tasks/${taskId}/runs/${runId}`);
    const run = data.run || {};
    const slot = $("#data-task-log-body");
    if (!slot) return;
    slot.innerHTML = `<div class="meta-grid">
        <div class="meta-item"><div class="m-label">状态</div><div class="m-value">${badge(run.status)}</div></div>
        <div class="meta-item"><div class="m-label">类型</div><div class="m-value">${esc(run.kind === "ROLLBACK" ? "回滚" : "正向执行")}</div></div>
        <div class="meta-item"><div class="m-label">Job</div><div class="m-value mono">${esc(run.job_name || "—")}</div></div>
        <div class="meta-item"><div class="m-label">namespace</div><div class="m-value mono">${esc(run.namespace || "—")}</div></div>
        <div class="meta-item"><div class="m-label">开始时间</div><div class="m-value">${esc(fmtTime(run.started_at))}</div></div>
        <div class="meta-item"><div class="m-label">结束时间</div><div class="m-value">${esc(fmtTime(run.finished_at))}</div></div>
      </div>
      ${run.error_code ? notice("err", `<b>${esc(run.error_code)}</b>：${esc(run.error_detail || "")}`) : ""}
      <div class="cell-sub mono-wrap">${esc(run.command || "")}</div>
      <pre class="log">${esc(run.log_text || "（无日志输出）")}</pre>`;
  } catch (err) {
    const slot = $("#data-task-log-body");
    if (slot) slot.innerHTML = notice("err", esc(err.message || "加载执行日志失败"));
  }
}

// 项目设置里的 Webhook 自动构建区块：GitHub / GitLab push & tag 事件触发构建。
function projectWebhookCard(project) {
  const provider = project.source_kind === "github" ? "github" : project.source_kind === "gitlab" ? "gitlab" : "";
  if (!provider) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">Webhook 自动构建</div><div class="card-sub">代码 push / tag 事件自动触发构建</div></div><div class="right"><span class="badge outline">当前来源不支持</span></div></div>
      <div class="card-body">${notice("info", "只有 GitHub 与自建 GitLab 项目支持 Webhook；SSH 路径与内置示例不提供公开回调入口。")}</div>
    </div>`;
  }
  const info = state.projectWebhooks[project.id];
  const editable = can("project.update");
  const disabled = disabledAttr(editable, "project.update");
  if (!info) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">Webhook 自动构建</div><div class="card-sub">代码 push / tag 事件自动触发构建</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">Webhook 配置暂未加载或不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const providerLabel = provider === "github" ? "GitHub" : "GitLab";
  const endpoint = info.url || info.path || "";
  const statusBadge = info.enabled
    ? `<span class="badge ok">已启用</span>`
    : `<span class="badge muted">未启用</span>`;
  const secretBadge = info.secret_configured
    ? `<span class="badge outline">密钥已配置</span>`
    : `<span class="badge warn">未生成密钥</span>`;
  const freshSecret = state.webhookSecret && state.webhookSecret.projectId === project.id ? state.webhookSecret.secret : "";
  const secretBox = freshSecret
    ? `<div class="field wide"><span class="label-hint">Webhook 密钥（仅本次显示，离开页面后不再回显）</span>
        <div class="row webhook-endpoint"><input class="mono" readonly value="${esc(freshSecret)}" aria-label="Webhook 密钥"><button class="btn sm" type="button" data-action="copy-webhook-secret">复制密钥</button></div>
        <span class="hint">请立即填入 ${providerLabel} 的 Webhook 配置；平台只保存加密后的密文。</span></div>`
    : "";
  const setupGuide = provider === "github"
    ? `在仓库 <b>Settings → Webhooks → Add webhook</b>：Payload URL 填上方地址，Content type 选 <span class="mono">application/json</span>，Secret 填 Webhook 密钥，事件选择 <b>Just the push event</b>；启用 PR 预览时额外勾选 <b>Pull requests</b>。`
    : `在项目 <b>Settings → Webhooks → Add new webhook</b>：URL 填上方地址，Secret token 填 Webhook 密钥，勾选 <b>Push events</b>（tag 事件可一并勾选 <b>Tag push events</b>）；启用 MR 预览时额外勾选 <b>Merge request events</b>。`;
  const lastRun = info.last_build_id
    ? `<a href="#/builds/${esc(info.last_build_id)}" data-full="${esc(info.last_build_id)}">构建 ${esc(String(info.last_build_id).slice(0, 8))}</a>${info.last_triggered_at ? ` · ${esc(fmtTime(info.last_triggered_at))}` : ""}`
    : "尚未触发";
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">Webhook 自动构建</div><div class="card-sub">代码 push / tag 事件自动触发构建；构建成功后可按「发布自动化」继续自动发布</div></div><div class="right">${statusBadge} ${secretBadge}</div></div>
      <div class="card-body">
        ${editable ? "" : notice("warn", esc(permissionTip("project.update")))}
        ${info.supported === false ? notice("warn", "当前项目来源暂不支持 Webhook。") : ""}
        <div class="summary-list">
          <div class="summary-row"><b>回调地址</b><span><div class="row webhook-endpoint"><input class="mono" readonly value="${esc(endpoint)}" aria-label="Webhook 回调地址"><button class="btn sm" type="button" data-action="copy-webhook-url" data-url="${esc(endpoint)}">复制地址</button></div></span></div>
          <div class="summary-row"><b>最近触发</b><span>${lastRun}</span></div>
        </div>
        <div class="divider"></div>
        <form data-form="project-webhook" data-project="${project.id}" class="stack-form">
          ${secretBox}
          ${notice("info", setupGuide + " 配置完成后可用代码源的测试推送或 push 一次提交验证；签名/令牌错误会返回 401，事件不会创建构建。")}
          <div class="form-grid">
            <label class="check-field"><input type="checkbox" name="enabled" ${info.enabled ? "checked" : ""} ${editable ? "" : "disabled"}><span>启用 Webhook 自动构建</span></label>
            <label class="field">允许触发的分支 / tag<input name="refs" value="${esc((info.refs || []).join(", "))}" placeholder="留空表示所有分支和 tag" ${editable ? "" : "disabled"}><span class="hint">逗号分隔、精确匹配；可填 main、release 或 refs/tags/v1.0，不支持通配符（PR/MR 事件不受此过滤）</span></label>
            <label class="check-field"><input type="checkbox" name="preview_enabled" ${info.preview_enabled ? "checked" : ""} ${editable ? "" : "disabled"}><span>启用 PR / MR 预览环境（需同时启用 Webhook）</span></label>
            <label class="field">预览环境 TTL（分钟）<input name="preview_ttl_minutes" type="number" min="15" max="10080" step="5" value="${esc(String(info.preview_ttl_minutes || 1440))}" ${editable ? "" : "disabled"}><span class="hint">15-10080 分钟；到期自动清理预览资源，到期前 30 分钟发送提醒。需要项目 target 配置 Base Domain</span></label>
            <label class="field">预览副本数覆盖<input name="preview_replicas" type="number" min="0" max="10" step="1" value="${esc(String(info.preview_replicas || 0))}" ${editable ? "" : "disabled"}><span class="hint">0 表示沿用生成的副本数；1-10 强制覆盖预览环境副本数</span></label>
            <label class="field wide">预览环境变量（每行 KEY=VALUE）<textarea name="preview_env" rows="3" class="mono" placeholder="FEATURE_X=1&#10;API_BASE=https://api-preview.example.com" ${editable ? "" : "disabled"}>${esc(info.preview_env || "")}</textarea><span class="hint">最多 50 个；覆盖生成 spec 中的同名变量；用于键名以字母/下划线开头，值不超过 2048 字节</span></label>
            <label class="field">CPU request<input name="preview_cpu_request" value="${esc(info.preview_cpu_request || "")}" placeholder="100m" ${editable ? "" : "disabled"}><span class="hint">留空沿用生成结果</span></label>
            <label class="field">CPU limit<input name="preview_cpu_limit" value="${esc(info.preview_cpu_limit || "")}" placeholder="500m" ${editable ? "" : "disabled"}><span class="hint">留空沿用生成结果</span></label>
            <label class="field">内存 request<input name="preview_memory_request" value="${esc(info.preview_memory_request || "")}" placeholder="128Mi" ${editable ? "" : "disabled"}><span class="hint">留空沿用生成结果</span></label>
            <label class="field">内存 limit<input name="preview_memory_limit" value="${esc(info.preview_memory_limit || "")}" placeholder="256Mi" ${editable ? "" : "disabled"}><span class="hint">留空沿用生成结果</span></label>
            <label class="check-field"><input type="checkbox" name="pr_gate_enabled" ${info.pr_gate_enabled ? "checked" : ""} ${editable ? "" : "disabled"}><span>启用 PR 审批门禁（写入 fast-cicd/preview 提交状态）</span></label>
            <label class="field">必需审批人数<input name="pr_gate_required_approvals" type="number" min="0" max="10" step="1" value="${esc(String(info.pr_gate_required_approvals || 0))}" ${editable ? "" : "disabled"}><span class="hint">0 表示预览部署成功即可；代码平台分支保护需要求 fast-cicd/preview 检查通过才允许合并</span></label>
          </div>
          <div class="form-actions">
            <button class="btn primary" type="submit" ${disabled}>保存 Webhook 设置</button>
            <button class="btn" type="button" data-action="webhook-rotate" data-project="${project.id}" ${disabled}>${info.secret_configured ? "轮换密钥并启用" : "生成密钥并启用"}</button>
            ${info.secret_configured ? `<button class="btn danger" type="button" data-action="webhook-delete" data-project="${project.id}" ${disabled}>停用并清除密钥</button>` : ""}
          </div>
        </form>
      </div>
    </div>`;
}

// 项目设置里的通知订阅区块：项目级渠道 + 空间级渠道对该项目同样生效。
function projectNotifyCard(project) {
  if (!can("notification.read")) return "";
  const data = state.projectNotifications && state.projectNotifications.projectId === project.id ? state.projectNotifications : null;
  if (!data) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">通知订阅</div><div class="card-sub">构建与发布结果推送到飞书 / 钉钉 / 邮件</div></div></div>
      <div class="card-body">${notice("info", "通知渠道加载失败或暂不可用。")}</div>
    </div>`;
  }
  const projectChannels = data.items.filter((channel) => channel.project_id === project.id);
  const spaceChannels = data.items.filter((channel) => !channel.project_id);
  const manage = can("notification.manage");
  const create = manage
    ? `<button class="btn primary sm" type="button" data-action="notify-create" data-project="${project.id}">新建项目通知</button>`
    : `<span class="tip" title="${esc(permissionTip("notification.manage"))}">需要 notification.manage</span>`;
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">通知订阅</div><div class="card-sub">项目级渠道只接收本项目事件；空间级渠道同时生效</div></div><div class="right">${create}</div></div>
      <div class="card-body tight">${table(NOTIFY_TABLE_HEADS, notifyChannelRows(projectChannels, { projectId: project.id }), "本项目还没有专属通知渠道。")}</div>
      ${spaceChannels.length ? `<div class="card-body">${notice("info", `另有 ${spaceChannels.length} 个空间级渠道也在接收本项目事件，可在 <a class="help-inline-link" href="#/settings/notifications">设置 · 通知</a> 里管理。`)}</div>` : `<div class="card-body">${notice("info", "还没有空间级渠道；到 <a class='help-inline-link' href='#/settings/notifications'>设置 · 通知</a> 可配置对全部项目生效的渠道。")}</div>`}
    </div>`;
}

// ---------- 构建列表 ----------
function renderBuilds() {
  const ls = listState("builds");
  const builds = allBuilds();
  const query = ls.q.trim().toLowerCase();
  const filtered = builds.filter((build) => {
    if (ls.project && build._project.id !== ls.project) return false;
    if (ls.status && build.status !== ls.status) return false;
    if (query && ![build.id, build.commit_sha, build.ref, build._project.name, build.error_code].join(" ").toLowerCase().includes(query)) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(filtered, "builds");
  const statuses = [...new Set(builds.map((build) => build.status))];
  const body = rows.map((build) => {
    const active = ["QUEUED", "BUILDING", "PUSHING"].includes(build.status);
    const cancelAction = active && can("build.cancel")
      ? `<button class="btn sm danger" type="button" data-action="cancel-build" data-id="${build.id}">取消</button>`
      : "";
    const commitLink = sourceCommitLinkHtml(build._project, build._source_connection, build.commit_sha, "cell-title");
    const commitCell = commitLink
      ? `${commitLink}<div class="cell-sub mono"><a href="#/builds/${build.id}" data-full="${esc(build.id)}">${esc(build.id.slice(0, 8))}</a></div>`
      : `<a class="cell-title" href="#/builds/${build.id}" data-full="${esc(build.commit_sha || build.id)}">${esc(build.commit_sha ? build.commit_sha.slice(0, 8) : build.id.slice(0, 8))}</a><div class="cell-sub mono" data-full="${esc(build.id)}">${esc(build.id.slice(0, 8))}</div>`;
    return [
      td(commitCell),
      td(`<a href="#/projects/${build._project.id}/builds">${esc(build._project.name)}</a>`, "col-optional"),
      td(esc(build.ref || "—"), "mono col-optional"),
      td(`${badge(build.status)}${build.error_code ? `<div class="cell-sub mono">${esc(build.error_code)}</div>` : ""}`),
      td(esc(fmtDuration(build.started_at || build.created_at, build.finished_at)), "col-optional"),
      td(esc(fmtTime(build.created_at)), "col-optional"),
      td(`<div class="actions">${cancelAction}<a class="btn sm" href="#/builds/${build.id}">详情</a></div>`, "right"),
    ];
  });
  return `${pageHead("构建", "跨项目的构建记录；点击查看 SSE 日志与镜像产物", `
      <button class="btn" type="button" data-action="refresh">刷新</button>
      <a class="btn primary" href="#/projects">选择项目构建</a>
    `)}
    ${can("project.read") ? "" : notice("warn", "跨项目构建列表需要 project.read：当前实现是逐个项目读取详情后聚合，没有项目读权限时无法列出其他项目的构建。请从有权限的项目进入「构建」页查看，而不是把这里当成“暂无记录”。")}
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">全部构建</div><div class="card-sub">共 ${builds.length} 条${filtered.length !== builds.length ? ` · 筛选命中 ${filtered.length} 条` : ""}，展示最近 20 条/项目</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索 commit / 项目 / 错误码" value="${esc(current.q)}" data-filter="builds.q">
          <select class="filter-select" data-filter="builds.project">
            <option value="">全部项目</option>
            ${state.projects.map((project) => `<option value="${project.id}" ${current.project === project.id ? "selected" : ""}>${esc(project.name)}</option>`).join("")}
          </select>
          <select class="filter-select" data-filter="builds.status">
            <option value="">全部状态</option>
            ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="builds">${current.dense ? "标准" : "紧凑"}</button>
        </div>
      </div>
      <div class="card-body tight">
        ${table([th("构建"), th("项目", "col-optional"), th("分支", "col-optional"), th("状态"), th("耗时", "col-optional"), th("时间", "col-optional"), th("", "right")], body, can("project.read") ? "暂无构建记录。" : "缺少 project.read，无法聚合跨项目构建。", current.dense)}
        ${pager("builds", total, current.page, current.size, filtered.length)}
      </div>
    </div>`;
}

// ---------- 构建详情 ----------
function renderBuild(route) {
  const data = state.buildData && state.buildData.id === route.id ? state.buildData.data : null;
  if (!data) return `${pageHead("构建", route.id)}${notice("err", "构建不存在或无权访问。")}<a class="btn" href="#/builds">返回构建列表</a>`;
  const build = data.build;
  const project = data.project;
  const artifacts = data.artifacts || [];
  const timeline = data.timeline || [];
  const sourceConnection = data.source_connection || (project && detailOf(project.id) && detailOf(project.id).source_connection) || null;
  const commitHeader = build.commit_sha
    ? (sourceCommitLinkHtml(project, sourceConnection, build.commit_sha, "mono", build.commit_sha) || `<span class="mono">${esc(build.commit_sha)}</span>`)
    : `<span class="mono">—</span>`;
  const commitMeta = build.commit_sha
    ? (sourceCommitLinkHtml(project, sourceConnection, build.commit_sha, "mono", build.commit_sha) || esc(build.commit_sha))
    : "—";
  const active = ["QUEUED", "BUILDING", "PUSHING"].includes(build.status);
  const buildArgsText = Object.entries(parseBuildArgsObject(build.build_args)).map(([key, value]) => `${key}=${value}`).join(" · ");
  const autoDeploy = data.auto_deploy;
  const chainBadge = (artifact) => {
    const status = artifact.attestation_status || (artifact.attestation_algorithm ? "VERIFIED" : "UNSIGNED");
    const statusLabel = status === "VERIFIED" ? "已签名" : status === "INVALID" ? "验签失败" : "未签名";
    const statusTone = status === "VERIFIED" ? "ok" : status === "INVALID" ? "err" : "warn";
    const sbom = artifact.sbom_format
      ? `<span class="badge ok">SBOM ${esc(artifact.sbom_component_count || 0)} 组件</span>`
      : `<span class="badge warn">无 SBOM</span>`;
    return `<div class="chain-cell">
      <div class="chain-badges"><span class="badge ${statusTone}">${statusLabel}</span>${sbom}</div>
      <button class="btn sm" type="button" data-action="artifact-attestation" data-build="${build.id}" data-id="${artifact.id}">查看证明</button>
    </div>`;
  };
  const artifactRows = artifacts.map((artifact) => [
    td(truncHtml(artifact.digest, 28)),
    td(esc(artifact.registry || "—"), "col-optional"),
    td(`<span class="mono">${esc(artifact.repository || "—")}</span>`, "col-optional"),
    td(esc(artifact.dockerfile_path || "—"), "col-optional"),
    td(`<span data-full="${esc((artifact.tags || []).join(", ") || artifact.tag || "")}">${esc((artifact.tags || []).join(", ") || artifact.tag || "—")}</span>`, "col-optional"),
    td(esc(fmtBytes(artifact.size)), "col-optional"),
    td(chainBadge(artifact)),
  ]);
  const rebuildDisabled = project && project.status !== "READY"
    ? "项目尚未通过校验，请先重新校验"
    : active ? "构建仍在进行中，完成或取消后再重新构建" : "";
  const deployButton = build.status === "SUCCEEDED" && project
    ? (can("deployment.create") && project.status === "READY"
      ? `<a class="btn primary" href="#/deploy?project=${project.id}&build=${build.id}">基于此构建部署</a>`
      : `<button class="btn primary" type="button" disabled title="${esc(!can("deployment.create") ? permissionTip("deployment.create") : "项目尚未通过校验（READY），请先重新校验")}">基于此构建部署</button>`)
    : "";
  const timelineRows = timeline.map((item) => [
    td(esc(item.from_state || "—")),
    td(esc(item.to_state || "—")),
    td(esc(fmtTime(item.created_at)), "col-optional"),
  ]);
  return `${pageHead(`构建 <span data-full="${esc(build.id)}">${esc(build.id.slice(0, 8))}</span>`, `${esc(project ? project.name : "—")} · ${commitHeader}`, `
      <span id="build-live" class="badge ${statusTone(build.status)}">${esc(build.status)}${build.error_code ? ` · ${esc(build.error_code)}` : ""}</span>
      <button class="btn" type="button" data-action="refresh">刷新</button>
      ${active ? `<button class="btn danger" type="button" data-action="cancel-build" data-id="${build.id}" ${disabledAttr(can("build.cancel"), "build.cancel")}>取消构建</button>` : ""}
      ${project ? `<button class="btn" type="button" data-action="rebuild" data-project="${project.id}" data-build="${build.id}" data-ref="${esc(build.ref || "")}" ${rebuildDisabled ? `disabled title="${esc(rebuildDisabled)}"` : ""}>重新构建</button>` : ""}
      ${deployButton}
    `)}
    ${build.status === "QUEUED" ? notice("info", `构建排队中${project && project.max_concurrent_builds > 0 ? `：项目并发上限 ${esc(project.max_concurrent_builds)}，活动构建未释放时会保持 QUEUED` : "：等待可用 Runner 领取任务"}。`) : ""}
    ${build.error_code ? errorNotice(build.error_code, build.error_detail || "构建失败", `
      ${project ? `<button class="btn sm primary" type="button" data-action="rebuild" data-project="${project.id}" data-build="${build.id}" data-ref="${esc(build.ref || "")}" ${rebuildDisabled ? `disabled title="${esc(rebuildDisabled)}"` : ""}>重新构建</button>` : ""}
      ${project ? `<a class="btn sm" href="#/projects/${project.id}">返回项目</a>` : `<a class="btn sm" href="#/builds">返回构建列表</a>`}
      ${helpErrorButton(build.error_code)}`) : ""}
    ${autoDeploy ? autoDeployNotice(autoDeploy) : ""}
    <div class="stack">
      <div class="card">
        <div class="card-head"><div class="card-title">构建信息</div></div>
        <div class="card-body">
          <div class="meta-grid">
            <div class="meta-item"><div class="m-label">项目</div><div class="m-value">${esc(project ? project.name : "—")}</div></div>
            <div class="meta-item"><div class="m-label">分支 / Ref</div><div class="m-value">${esc(build.ref || "—")}</div></div>
            <div class="meta-item"><div class="m-label">构建参数</div><div class="m-value mono-wrap">${esc(buildArgsText || "—")}</div></div>
            <div class="meta-item"><div class="m-label">提交</div><div class="m-value">${commitMeta}</div></div>
            <div class="meta-item"><div class="m-label">Runner</div><div class="m-value">${esc(build.runner_id || "—")}</div></div>
            <div class="meta-item"><div class="m-label">认领 / 取消</div><div class="m-value">${esc(String(build.claim_count || 0))} 次${build.cancel_requested ? " · 已请求取消" : ""}</div></div>
            <div class="meta-item"><div class="m-label">租约到期</div><div class="m-value">${esc(fmtTime(build.lease_expires_at))}</div></div>
            <div class="meta-item"><div class="m-label">快照大小</div><div class="m-value">${esc(fmtBytes(build.snapshot_bytes))}</div></div>
            <div class="meta-item"><div class="m-label">开始 / 结束</div><div class="m-value">${esc(fmtTime(build.started_at))} → ${esc(fmtTime(build.finished_at))}</div></div>
            <div class="meta-item"><div class="m-label">耗时</div><div class="m-value">${esc(fmtDuration(build.started_at || build.created_at, build.finished_at))}</div></div>
            <div class="meta-item"><div class="m-label">创建时间</div><div class="m-value">${esc(fmtTime(build.created_at))}</div></div>
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-head"><div><div class="card-title">构建日志</div><div class="card-sub">容器内滚动；SSE 实时回放</div></div><div class="right"><span class="badge outline">sse</span></div></div>
        <div class="card-body">
          <pre id="build-log" class="log tall" aria-live="polite"></pre>
        </div>
      </div>

      <div class="card">
        <div class="card-head"><div class="card-title">镜像产物</div><div class="right"><span class="badge outline">digest 为准</span></div></div>
        <div class="card-body tight">${table([th("Digest"), th("Registry", "col-optional"), th("Repository", "col-optional"), th("Dockerfile", "col-optional"), th("Tags", "col-optional"), th("大小", "col-optional"), th("供应链")], artifactRows, "暂无镜像产物。")}</div>
      </div>

      <div class="card">
        <div class="card-head"><div class="card-title">状态时间线</div></div>
        <div class="card-body tight">${table([th("从"), th("到"), th("时间", "col-optional")], timelineRows, "暂无状态记录。")}</div>
      </div>
    </div>`;
}

// autoDeployNotice 把「构建成功后自动发布」的记录渲染成构建详情页的站内提醒。
function autoDeployNotice(attempt) {
  const labels = {
    STARTED: "自动发布已开始",
    SUCCEEDED: "自动发布成功",
    FAILED: "自动发布失败",
    SKIPPED: "自动发布已跳过",
    PENDING_APPROVAL: "环境审批待处理",
  };
  const tones = { STARTED: "info", SUCCEEDED: "ok", FAILED: "warn", SKIPPED: "warn", PENDING_APPROVAL: "info" };
  const label = labels[attempt.status] || "自动发布";
  const reason = attempt.reason ? ` · ${esc(attempt.reason)}` : "";
  const reasonCode = attempt.reason_code ? `（${esc(attempt.reason_code)}）` : "";
  const link = attempt.deployment_id
    ? ` <a class="btn sm" href="#/deployments/${attempt.deployment_id}">查看部署</a>`
    : "";
  const hint = attempt.status === "STARTED" ? " · 部署进行中，打开部署详情可看实时进度" : "";
  return notice(tones[attempt.status] || "info", `<b>${esc(label)}</b>${reasonCode}${reason}${hint}${link}`);
}

// ---------- 部署列表 ----------
function renderDeployments() {
  const ls = listState("deployments");
  const deps = allDeps();
  const query = ls.q.trim().toLowerCase();
  const envName = (dep) => deploymentEnvName(dep._project, dep);
  const filtered = deps.filter((dep) => {
    if (ls.project && dep._project.id !== ls.project) return false;
    if (ls.status && dep.status !== ls.status) return false;
    if (ls.env && envName(dep) !== ls.env) return false;
    if (query && ![dep.id, String(dep.revision), dep.environment, dep.app_name, dep.image_digest, dep._project.name, dep.namespace, dep.error_code].join(" ").toLowerCase().includes(query)) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(filtered, "deployments");
  const statuses = [...new Set(deps.map((dep) => dep.status))];
  const envs = [...new Set(deps.map(envName))];
  const body = rows.map((dep) => [
    td(`<a class="cell-title" href="#/deployments/${dep.id}">revision ${dep.revision}</a><div class="cell-sub"><a href="#/projects/${dep._project.id}/deployments">${esc(dep._project.name)}</a></div>`),
    td(badge(dep.status)),
    td(`<span class="cell-title">${esc(envName(dep))}</span><div class="cell-sub mono">${esc(dep.namespace || "—")}</div>`),
    td(truncHtml(dep.image_digest, 19), "col-optional"),
    td(esc(dep.error_code || "—"), "col-optional"),
    td(esc(fmtTime(dep.created_at)), "col-optional"),
    td(`<div class="actions"><a class="btn sm" href="#/deployments/${dep.id}">详情</a></div>`, "right"),
  ]);
  return `${pageHead("部署", "revision、Pod 状态与回滚；回滚复用历史 digest", `
      <button class="btn" type="button" data-action="refresh">刷新</button>
      <button class="btn primary" type="button" data-action="deploy-new" ${disabledAttr(can("deployment.create"), "deployment.create")}>新建部署</button>
    `)}
    ${can("project.read") ? "" : notice("warn", "跨项目部署列表需要 project.read：当前实现是逐个读取项目部署记录后聚合，没有项目读权限时无法列出其他项目的部署。请从有权限的项目进入「部署」页查看，而不是把这里当成“暂无记录”。")}
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">全部部署</div><div class="card-sub">共 ${deps.length} 条${filtered.length !== deps.length ? ` · 筛选命中 ${filtered.length} 条` : ""}</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索项目 / 环境 / namespace / digest" value="${esc(current.q)}" data-filter="deployments.q">
          <select class="filter-select" data-filter="deployments.project">
            <option value="">全部项目</option>
            ${state.projects.map((project) => `<option value="${project.id}" ${current.project === project.id ? "selected" : ""}>${esc(project.name)}</option>`).join("")}
          </select>
          <select class="filter-select" data-filter="deployments.env">
            <option value="">全部环境</option>
            ${envs.map((name) => `<option value="${esc(name)}" ${current.env === name ? "selected" : ""}>${esc(name)}</option>`).join("")}
          </select>
          <select class="filter-select" data-filter="deployments.status">
            <option value="">全部状态</option>
            ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="deployments">${current.dense ? "标准" : "紧凑"}</button>
        </div>
      </div>
      <div class="card-body tight">
        ${table([th("Revision"), th("状态"), th("环境 / Namespace"), th("镜像 digest", "col-optional"), th("错误码", "col-optional"), th("时间", "col-optional"), th("", "right")], body, !can("project.read") ? "缺少 project.read，无法聚合跨项目部署。" : deps.length ? "没有符合筛选条件的部署记录。" : "暂无部署记录。", current.dense)}
        ${pager("deployments", total, current.page, current.size, filtered.length)}
      </div>
    </div>`;
}

// ---------- 部署详情 ----------
function renderDeployment(route) {
  const data = state.deployment && state.deployment.id === route.id ? state.deployment.data : null;
  if (!data) return `${pageHead("部署", route.id)}${notice("err", "部署不存在或无权访问。")}<a class="btn" href="#/deployments">返回部署列表</a>`;
  const dep = data.deployment;
  const project = data.project;
  const events = data.events || [];
  let health = {};
  try {
    health = typeof dep.health_result === "string" ? JSON.parse(dep.health_result) : (dep.health_result || {});
  } catch { health = {}; }
  const access = health.access_url || health.AccessURL;
  const preflight = health.preflight || null;
  const preflightQuotaEntries = preflight && preflight.quota ? Object.entries(preflight.quota) : [];
  const preflightHTML = preflight ? `<div class="card">
      <div class="card-head"><div><div class="card-title">部署预检快照</div><div class="card-sub">namespace、ResourceQuota 与预检告警；配额不足会在 apply 前中止</div></div><div class="right"><span class="badge ${dep.error_code === "QUOTA_EXCEEDED" || dep.error_code === "PREFLIGHT_FAILED" ? "warn" : "ok"}">${dep.error_code === "QUOTA_EXCEEDED" ? "配额不足" : "已执行"}</span></div></div>
      <div class="card-body">
        <div class="meta-grid">
          <div class="meta-item"><div class="m-label">Namespace 存在</div><div class="m-value">${preflight.namespace_exists === false ? "否" : "是"}</div></div>
          <div class="meta-item"><div class="m-label">ResourceQuota</div><div class="m-value">${esc(quotaMapText(preflight.quota))}</div></div>
        </div>
        ${(preflight.warnings || []).length ? notice("warn", esc(preflight.warnings.join("；"))) : ""}
      </div>
    </div>` : "";
  const statusState = depStatusFor(dep.id);
  const live = statusState && statusState.data ? (statusState.data.status || null) : null;
  const statusDryRun = Boolean(statusState && statusState.data && statusState.data.dry_run);
  const statusPending = !!(statusState && statusState.pending);
  const statusError = statusState && statusState.error ? statusState.error : "";
  const clusterEvents = (live && live.events) || [];
  const diagState = depDiagnosticsFor(dep.id);
  const diagData = diagState && diagState.data ? diagState.data : null;
  const diagPending = !!(diagState && diagState.pending);
  const diagError = diagState && diagState.error ? diagState.error : "";
  const diagTone = (value) => value === "CRITICAL" ? "err" : value === "WARNING" ? "warn" : value === "HEALTHY" ? "ok" : "muted";
  const diagFindings = diagData && diagData.findings ? diagData.findings : [];
  const diagFindingRows = diagFindings.map((item) => [
    td(`<span class="badge ${diagTone(item.severity)}">${esc(item.severity || "INFO")}</span>`),
    td(`<b>${esc(item.title || item.code || "—")}</b>${item.detail ? `<div class="hint">${esc(item.detail)}</div>` : ""}`),
    td(esc(item.evidence || "—"), "mono"),
    td(esc(item.suggestion || "—")),
  ]);
  const diagLogs = (diagData && diagData.logs) || [];
  const diagLogsHTML = diagLogs.map((item, index) => `<details class="diag-log" ${index === 0 ? "open" : ""}>
      <summary><span class="mono">${esc(item.pod)}</span>${item.container ? ` / ${esc(item.container)}` : ""}${item.previous ? " · 上一次容器实例" : ""}${item.error ? ` · <span class="hint">${esc(item.error)}</span>` : ""}</summary>
      <pre class="log">${esc(item.text || item.error || "暂无日志")}</pre>
    </details>`).join("");
  const diagCard = `<div class="card">
      <div class="card-head">
        <div><div class="card-title">故障诊断</div><div class="card-sub">${diagData && diagData.generated_at ? `生成于 ${esc(fmtTime(diagData.generated_at))} · 聚合实时状态、集群事件与问题 Pod 日志` : "聚合实时状态、集群事件与问题 Pod 日志，给出排查建议"}</div></div>
        <div class="right">
          ${diagData ? `<span class="badge ${diagTone(diagData.overall)}">${esc(diagData.overall || "UNKNOWN")}</span>` : ""}
          <button class="btn sm" type="button" data-action="dep-diagnostics" data-id="${dep.id}" ${can("deployment.read") ? (diagPending ? "disabled" : "") : disabledAttr(false, "deployment.read")}>${diagPending ? "诊断中…" : diagData ? "重新诊断" : "生成诊断"}</button>
        </div>
      </div>
      <div class="card-body">
        ${diagError ? notice("warn", `生成诊断失败：${esc(diagError)}。可稍后重试。`) : ""}
        ${diagPending && !diagData ? `<p class="hint">正在读取实时状态、事件与问题 Pod 日志…</p>` : ""}
        ${diagData ? `
          ${notice(diagData.overall === "HEALTHY" ? "ok" : diagData.overall === "WARNING" ? "warn" : diagData.overall === "CRITICAL" ? "err" : "info", esc(diagData.summary || "—"))}
          ${diagData.dry_run ? notice("info", "dry-run 模式未访问集群，仅基于部署记录给出诊断。") : ""}
          ${diagData.live_error ? notice("warn", `读取实时状态失败：${esc(diagData.live_error)}`) : ""}
          <div class="card-sub" style="margin:12px 0 6px">诊断结论</div>
          ${table([th("级别"), th("结论"), th("证据"), th("建议")], diagFindingRows, "未发现异常项。")}
          ${diagLogsHTML ? `<div class="card-sub" style="margin:14px 0 6px">问题 Pod 日志（最多 2 个 Pod / 2 个容器，最近 100 行）</div>${diagLogsHTML}` : ""}
        ` : (!diagPending && !diagError ? `<p class="hint">点击「生成诊断」查看 Pod 容器状态、集群告警事件与日志摘要；部署失败时会自动生成。</p>` : "")}
      </div>
    </div>`;
  const clusterEventRows = clusterEvents.map((event) => [
    td(esc(fmtTime(event.last_seen)), "mono col-optional"),
    td(`<span class="badge ${event.type === "Warning" ? "warn" : "muted"}">${esc(event.type || "—")}</span>`),
    td(esc(event.reason || "—")),
    td(esc(event.object || "—"), "col-optional"),
    td(esc(event.message || "—")),
  ]);
  const replicas = live
    ? `<div class="meta-grid">
        <div class="meta-item"><div class="m-label">期望副本</div><div class="m-value">${esc(String(live.desired_replicas || 0))}</div></div>
        <div class="meta-item"><div class="m-label">已更新</div><div class="m-value">${esc(String(live.updated_replicas || 0))}</div></div>
        <div class="meta-item"><div class="m-label">就绪</div><div class="m-value">${esc(String(live.ready_replicas || 0))}</div></div>
        <div class="meta-item"><div class="m-label">可用</div><div class="m-value">${esc(String(live.available_replicas || 0))}</div></div>
        <div class="meta-item"><div class="m-label">未就绪</div><div class="m-value">${esc(String(live.unavailable_replicas || 0))}</div></div>
        <div class="meta-item"><div class="m-label">状态条件</div><div class="m-value">${esc((live.conditions || []).join(" · ") || "—")}</div></div>
      </div>`
    : statusPending
      ? `<p class="hint">正在读取集群实时状态…</p>`
      : statusError
        ? ""
        : `<p class="hint">尚未读取集群实时状态。点击「读取实时状态」查看当前 Deployment 副本、Pod 与事件；部署记录里的 Pod 信息只是结束时的快照。</p>`;
  const statusNotice = statusError ? notice("warn", `读取集群实时状态失败：${esc(statusError)}。可稍后点击「读取实时状态」重试；下方仍展示部署记录里的历史快照。`) : "";
  const liveNotFound = live && !live.found ? notice("warn", "集群中还没有该 Deployment（可能已被删除或尚未 apply）；下面的 Pod 信息为空。") : "";
  const liveConfigMaps = (live && live.config_maps) || [];
  const liveSecrets = (live && live.secrets) || [];
  const managedObjectRows = [
    ...liveConfigMaps.map((item) => ({ ...item, kind: "ConfigMap" })),
    ...liveSecrets.map((item) => ({ ...item, kind: "Secret" })),
  ].map((item) => [
    td(`<span class="badge outline">${item.kind}</span>${item.kind === "Secret" && item.type ? `<div class="cell-sub mono">${esc(item.type)}</div>` : ""}`),
    td(`<span class="mono cell-title">${esc(item.name || "—")}</span>`),
    td((item.keys || []).length ? `<span class="mono">${esc((item.keys || []).join(", "))}</span>` : `<span class="hint">无数据键</span>`),
    td(esc(fmtTime(item.created_at)), "col-optional"),
  ]);
  const managedErrors = [live && live.config_map_error, live && live.secret_error].filter(Boolean);
  const managedCommand = `kubectl -n ${dep.namespace || "<namespace>"} get configmap,secret -l app.kubernetes.io/managed-by=fast-cicd,app.kubernetes.io/instance=${dep.app_name || "<app>"}`;
  const managedEmpty = managedErrors.length
    ? "未能读取集群中的 ConfigMap / Secret，请检查 target SA 的 list 权限。"
    : "当前 namespace 中没有由平台托管且属于该应用的 ConfigMap / Secret。";
  const managedCard = `<div class="card">
      <div class="card-head">
        <div><div class="card-title">ConfigMap / Secret（集群实时）</div><div class="card-sub">当前 namespace 中由平台托管（app.kubernetes.io/managed-by=fast-cicd、app.kubernetes.io/instance=${esc(dep.app_name || "—")}）的对象；只展示名称、类型与键名，不读取 Secret 值</div></div>
        <div class="right"><span class="badge outline">${esc(dep.namespace || "—")}</span></div>
      </div>
      <div class="card-body">
        ${statusDryRun ? notice("info", "dry-run 模式未访问集群，无法列出实际 ConfigMap / Secret。") : ""}
        ${!statusDryRun && statusPending && !live ? `<p class="hint">正在读取集群中的 ConfigMap / Secret…</p>` : ""}
        ${!statusDryRun && !live && !statusPending ? `<p class="hint">${statusError ? "读取实时状态失败，暂时无法列出集群资源。" : "尚未读取实时状态，点击上方「读取实时状态」后展示。"}</p>` : ""}
        ${!statusDryRun && live ? `
          ${managedErrors.map((message) => notice("warn", esc(message))).join("")}
          ${table([th("类型"), th("名称"), th("键"), th("创建时间", "col-optional")], managedObjectRows, managedEmpty)}
          <div class="hint" style="margin-top:10px">终端核对：<span class="mono">${esc(managedCommand)}</span></div>
        ` : ""}
      </div>
    </div>`;
  const eventText = events.map((event) => `[${event.phase}] ${event.message}`).join("\n");
  const terminal = ["SUCCEEDED", "FAILED", "ROLLED_BACK"].includes(dep.status);
  const rollbackCandidates = data.rollback_candidates || [];
  const rollbackable = rollbackCandidates.length > 0;
  const rollbackCandidateRows = rollbackCandidates.map((item) => [
    td(`<a class="cell-title" href="#/deployments/${item.id}">revision ${item.revision}</a>`),
    td(truncHtml(item.image_digest, 19)),
    td(esc(fmtTime(item.created_at)), "col-optional"),
    td(`<div class="actions"><button class="btn sm" type="button" data-action="rollback" data-id="${dep.id}" data-revision="${item.revision}" ${can("deployment.rollback") ? "" : disabledAttr(false, "deployment.rollback")}>回滚到此版本</button></div>`, "right"),
  ]);
  const nextEnv = data.next_environment || "";
  return `${pageHead(`部署 revision ${dep.revision}`, `${esc(project ? project.name : "—")} · <span class="mono">${esc(dep.app_name || "—")}</span>`, `
      <span id="dep-live" class="badge ${statusTone(dep.status)}">${esc(dep.status)}</span>
      <button class="btn" type="button" data-action="refresh">刷新</button>
      <a class="btn" href="#/projects/${dep.project_id}/cluster?dep=${dep.id}">YAML / 日志</a>
      <a class="btn" href="#/projects/${dep.project_id}/deployments">项目部署</a>
      ${nextEnv && can("deployment.create") ? `<button class="btn primary" type="button" data-action="promote" data-id="${dep.id}" data-env="${esc(nextEnv)}" data-project="${dep.project_id}">晋级到 ${esc(nextEnv)}</button>` : ""}
      <button class="btn primary" type="button" data-action="retry" data-id="${dep.id}" ${dep.status === "FAILED" && can("deployment.create") ? "" : "hidden"}>重试部署</button>
      <button class="btn danger" type="button" data-action="rollback" data-id="${dep.id}" ${rollbackable && can("deployment.rollback") ? "" : `disabled title="${esc(can("deployment.rollback") ? "没有可回滚的历史成功 revision" : permissionTip("deployment.rollback"))}"`}>回滚到上一 revision</button>
    `)}
    ${dep.error_code ? errorNotice(dep.error_code, dep.error_detail || "部署失败", `
      <a class="btn sm" href="#/projects/${dep.project_id}">返回项目</a>
      ${dep.status === "FAILED" && can("deployment.create") ? `<button class="btn sm primary" type="button" data-action="retry" data-id="${dep.id}">沿用当前 spec 重试</button>` : `<a class="btn sm" href="#/deploy?project=${dep.project_id}">重新生成 spec</a>`}
      ${rollbackable && can("deployment.rollback") ? `<button class="btn sm" type="button" data-action="rollback" data-id="${dep.id}">回滚到上一 revision</button>` : ""}
      ${helpErrorButton(dep.error_code)}`) : ""}
    ${!terminal ? notice("info", "部署正在执行，页面每 2 秒自动刷新；离开页面会停止轮询。") : ""}
    ${access ? notice("ok", `访问地址：<a class="mono" href="${esc(access)}" target="_blank" rel="noreferrer">${esc(access)}</a>`) : ""}
    <div class="stack">
      <div class="card">
        <div class="card-head"><div class="card-title">部署信息</div><div class="right"><span class="badge outline">${esc(dep.namespace || "—")}</span></div></div>
        <div class="card-body">
          <div class="meta-grid">
            <div class="meta-item"><div class="m-label">镜像 digest</div><div class="m-value">${esc(dep.image_digest || "—")}</div></div>
            <div class="meta-item"><div class="m-label">来源构建</div><div class="m-value">${deploymentBuildText(dep)}</div></div>
            <div class="meta-item"><div class="m-label">应用名</div><div class="m-value">${esc(dep.app_name || "—")}</div></div>
            <div class="meta-item"><div class="m-label">部署环境</div><div class="m-value">${esc(deploymentEnvName(project || { id: dep.project_id }, dep))}</div></div>
            <div class="meta-item"><div class="m-label">目标</div><div class="m-value">${esc(targetLabel(dep.target_id))}</div></div>
            <div class="meta-item"><div class="m-label">Plan</div><div class="m-value">${data.plan && data.plan.plan_hash ? truncHtml(data.plan.plan_hash, 18, "") : "—"}</div></div>
            <div class="meta-item"><div class="m-label">开始</div><div class="m-value">${esc(fmtTime(dep.started_at))}</div></div>
            <div class="meta-item"><div class="m-label">结束</div><div class="m-value">${esc(fmtTime(dep.finished_at))}</div></div>
            <div class="meta-item"><div class="m-label">耗时</div><div class="m-value">${esc(fmtDuration(dep.started_at, dep.finished_at))}</div></div>
            <div class="meta-item"><div class="m-label">回滚自</div><div class="m-value">${esc(dep.rollback_of || "—")}</div></div>
            <div class="meta-item"><div class="m-label">晋级自</div><div class="m-value">${dep.promoted_from ? `<a class="mono" href="#/deployments/${esc(dep.promoted_from)}" data-full="${esc(dep.promoted_from)}">${esc(dep.promoted_from.slice(0, 8))}</a>` : "—"}</div></div>
            <div class="meta-item"><div class="m-label">触发方式</div><div class="m-value">${dep.trigger_build_id ? `构建成功后自动发布 · <a class="mono" href="#/builds/${dep.trigger_build_id}" data-full="${esc(dep.trigger_build_id)}">${esc(dep.trigger_build_id.slice(0, 8))}</a>` : "手动部署"}</div></div>
          </div>
        </div>
      </div>

      ${rollbackCandidates.length ? `<div class="card">
        <div class="card-head"><div><div class="card-title">可回滚的历史成功 revision</div><div class="card-sub">回滚复用历史 AppSpec 与镜像 digest，生成新的 revision，不重新构建；确认前可查看 AppSpec 与 digest 差异</div></div></div>
        <div class="card-body tight">${table([th("Revision"), th("镜像 digest"), th("时间", "col-optional"), th("", "right")], rollbackCandidateRows, "暂无历史成功 revision。")}</div>
      </div>` : ""}

      ${preflightHTML}
      <div class="card">
        <div class="card-head">
          <div><div class="card-title">运行状态</div><div class="card-sub">${statusPending ? "正在从集群读取当前副本、就绪与事件…" : live ? `集群实时快照 · ${esc(fmtTime(live.fetched_at))}` : statusError ? "集群实时状态读取失败" : "读取集群当前副本、就绪与事件"}</div></div>
          <div class="right"><button class="btn sm" type="button" data-action="dep-status" data-id="${dep.id}" ${can("deployment.read") ? (statusPending ? "disabled" : "") : disabledAttr(false, "deployment.read")}>${statusPending ? "读取中…" : "读取实时状态"}</button></div>
        </div>
        <div class="card-body">${statusNotice}${liveNotFound}${replicas}</div>
      </div>

      ${deploymentYamlCard(dep)}

      ${deploymentPodsLogCard(dep, { subtitle: "readiness 未通过会阻塞 rollout；点每行右侧「查看日志」读取最近 500 行，重启过的 Pod 还可查看上次崩溃日志" })}

      ${managedCard}

      ${diagCard}

      <div class="card">
        <div class="card-head"><div><div class="card-title">集群事件</div><div class="card-sub">Deployment 与其 Pod 的 namespace 事件，按最近时间排序</div></div></div>
        <div class="card-body tight">${table([th("时间", "col-optional"), th("类型"), th("原因"), th("对象", "col-optional"), th("消息")], clusterEventRows, statusPending ? "正在读取集群事件…" : statusError ? "读取实时状态失败，暂无集群事件。" : live ? "没有与该应用相关的事件。" : "尚未读取实时状态。")}</div>
      </div>

      <div class="card">
        <div class="card-head"><div><div class="card-title">部署事件与日志快照</div><div class="card-sub">平台执行过程记录；失败时附带一次 Pod 日志采集</div></div><div class="right"><a class="btn sm" href="/api/v1/deployments/${dep.id}/manifest" target="_blank" rel="noreferrer">查看清单</a></div></div>
        <div class="card-body"><pre id="dep-events" class="log tall">${esc(eventText)}</pre></div>
      </div>
    </div>`;
}

// ---------- 部署向导 ----------
async function loadAIStatus() {
  try {
    state.aiStatus = await api("/ai/status");
  } catch {
    state.aiStatus = null;
  }
}

async function initWizard(query) {
  const requested = query.get("project") || "";
  const buildId = query.get("build") || "";
  const artifactId = query.get("artifact") || "";
  const previous = state.wizard;
  const projectId = requested || (previous && previous.projectId) || (state.projects[0] && state.projects[0].id) || "";
  if (!previous || previous.projectId !== projectId) {
    state.wizard = {
      projectId,
      buildId,
      artifactId,
      step: 1,
      raw: null,
      specId: null,
      evidence: null,
      validation: null,
      plan: null,
      planState: null,
      artifact: null,
      ai: null,
      clusterSync: null,
      syncCluster: true,
      aiProvider: "auto",
      dirty: false,
      error: "",
      volumeRowsExtra: 0,
      envDrafts: [],
      envRowsExtra: 0,
      envExpanded: false,
      envFromRowsExtra: 0,
      sections: {},
      cmRowsExtra: 0,
      secRowsExtra: 0,
      cmPairExtras: {},
      secPairExtras: {},
      environment: query.get("env") || "",
    };
  } else {
    if (buildId) state.wizard.buildId = buildId;
    if (artifactId) state.wizard.artifactId = artifactId;
    if (query.get("env")) state.wizard.environment = query.get("env");
  }
  if (projectId) {
    await Promise.all([
      loadProjectDetail(projectId),
      loadProjectImages(projectId),
      loadProjectEnvironments(projectId).catch(() => {}),
    ]);
    const envs = projectEnvironmentsOf(projectId);
    const envNames = envs.map((env) => env.name);
    if (!envNames.includes(state.wizard.environment)) state.wizard.environment = envNames[0] || "";
    const detail = detailOf(projectId);
    const builds = ((detail && detail.builds) || []).filter((build) => build.status === "SUCCEEDED");
    const images = projectImagesOf(projectId);
    const chosen = images.find((img) => img.id === state.wizard.artifactId && (!buildId || img.build_id === buildId));
    if (chosen) {
      state.wizard.buildId = chosen.build_id;
    } else if (images.length) {
      const matched = images.find((img) => img.build_id === state.wizard.buildId) || images[0];
      state.wizard.artifactId = matched.id;
      if (!state.wizard.buildId) state.wizard.buildId = matched.build_id;
    }
    if (!state.wizard.buildId && builds.length) state.wizard.buildId = builds[0].id;
  }
}

function projectEnvironmentsOf(projectId) {
  const entry = state.projectEnvironments[projectId];
  return (entry && entry.items) || [];
}

function renderWizard() {
  const wizard = state.wizard;
  if (!state.projects.length) {
    return `${pageHead("新建部署", "部署需要已有项目与成功构建")}
      ${emptyState("还没有项目", "先接入一个包含 Dockerfile 的项目并完成构建。", `<a class="btn primary" href="#/projects">去创建项目</a>`)}`;
  }
  const project = projectOf(wizard.projectId);
  const detail = wizard.projectId ? detailOf(wizard.projectId) : null;
  const builds = ((detail && detail.builds) || []).filter((build) => build.status === "SUCCEEDED");
  const stepLabels = ["基础", "网络与存储", "健康检查", "确认"];
  const steps = `<div class="steps">
    ${stepLabels.map((label, index) => {
      const n = index + 1;
      const cls = wizard.step === n ? "active" : wizard.step > n ? "done" : "";
      return `${index ? '<span class="step-line"></span>' : ""}<button type="button" class="step ${cls}" data-action="wizard-step" data-step="${n}" ${wizard.step === n ? 'aria-current="step"' : ""}><span class="num">${wizard.step > n ? "✓" : n}</span><span class="lbl">${label}</span></button>`;
    }).join("")}
  </div>`;

  const body = wizard.step === 1
    ? wizardStepBasic(wizard, project, builds)
    : wizard.step === 2
      ? wizardStepNetwork(wizard)
      : wizard.step === 3
        ? wizardStepHealth(wizard)
        : wizardStepConfirm(wizard);
  const pendingEnv = project ? projectEnvironmentsOf(project.id).find((env) => env.name === wizard.environment) : null;
  const approvalNotice = wizard.step === 4 && pendingEnv && pendingEnv.approval_required
    ? notice("warn", `部署环境 <b>${esc(pendingEnv.name)}</b> 开启了审批保护：需要 <b>${esc(String(pendingEnv.approval_count || 1))}</b> 位不同审批人同意（发起人不能审批自己的请求）；点击部署后只提交审批，审批通过后才会部署。`)
    : "";
  const planWarnings = Array.isArray(wizard.planWarnings) ? wizard.planWarnings : [];
  const planWarningsNotice = planWarnings.length
    ? notice("warn", `<b>预检提示</b>：apply 前需要先处理以下集群冲突<ul>${planWarnings.map((w) => `<li><code>${esc(w.code || "")}</code> ${esc(w.message || "")}</li>`).join("")}</ul>`)
    : "";

  const footer = `<div class="wizard-footer">
      <span class="hint">步骤 ${wizard.step}/4 · ${esc(stepLabels[wizard.step - 1])}</span>
      ${wizard.step === 4 && project && !project.target_id ? `<span class="preflight-reason" role="note">项目未绑定 Kubernetes target，无法生成 DeployPlan；${state.targets.length ? `<a class="help-inline-link" href="#/projects/${project.id}/settings">去项目设置绑定</a>` : can("target.create") ? `<button class="help-inline-link" type="button" data-action="target-drawer" data-preset="${esc(project.name)}" data-project="${project.id}">添加并绑定 K8s 集群</button>` : "请返回第 1 步补齐"}。</span>` : ""}
      <div class="right">
        ${wizard.step > 1 ? `<button class="btn" type="button" data-action="wizard-prev">上一步</button>` : ""}
        ${wizard.step < 4 ? `<button class="btn primary" type="button" data-action="wizard-next">下一步</button>` : ""}
        ${wizard.step === 4 && wizard.raw ? `<button class="btn" type="button" data-action="wizard-save">保存并重新校验</button><button class="btn primary" type="button" data-action="wizard-confirm" ${project && !project.target_id ? `disabled title="项目未绑定 Kubernetes target"` : disabledAttr(can("deployment.confirm"), "deployment.confirm")}>确认并生成 DeployPlan</button>` : ""}
        ${wizard.plan ? `<button id="deploy-plan-btn" class="btn primary" type="button" data-action="wizard-deploy" ${wizard.planState && wizard.planState.usable === false ? "disabled" : disabledAttr(can("deployment.create"), "deployment.create")}>确认并部署</button>` : ""}
      </div>
    </div>`;

  return `${pageHead("新建部署", `${esc(project ? project.name : "选择项目与成功构建")} · 只需确认关键项，其余可载入示例或保持默认`, `
      <a class="btn" href="#/deployments">部署列表</a>
    `)}
    ${wizard.error ? notice("err", esc(wizard.error)) : ""}
    ${approvalNotice}
    ${planWarningsNotice}
    <div class="wizard-progress card">${steps}</div>
    <div class="wizard-body step-panel">${body}</div>
    ${footer}`;
}

function wizardPreflight(project) {
  const credKnown = can("credential.read");
  const registries = credKnown ? registryCredentials() : [];
  const target = project && project.target_id ? state.targets.find((item) => item.id === project.target_id) : null;
  const targetReady = Boolean(project && project.target_id);
  const registryReady = Boolean(project && project.registry_credential_id) || registries.length > 0;
  const targetDetail = targetReady
    ? `已绑定 ${target ? esc(`${target.name} · ${target.namespace}`) : truncHtml(project.target_id, 12, "")}${target ? ` · 配额 ${esc(quotaBrief(target))}` : ""}`
    : "项目未绑定 target；部署需要集群地址、namespace 与域名";
  const registryDetail = project && project.registry_credential_id
    ? "项目已绑定镜像仓库凭证"
    : registries.length
      ? `构建时复用 ${registries.length} 个可用 registry 凭证`
      : credKnown ? "缺少 registry 凭证，构建无法推送镜像" : "无 credential.read 权限，无法确认镜像仓库凭证";
  const targetAction = targetReady ? "" : project && state.targets.length
    ? `<a class="btn sm" href="#/projects/${project.id}/settings">绑定已有 target</a>`
    : can("target.create")
      ? `<button class="btn sm" type="button" data-action="target-drawer" data-preset="${esc((project && project.name) || "demo-node")}" ${project ? `data-project="${project.id}"` : ""}>添加 K8s 目标</button>`
      : `<span class="tip" title="${esc(permissionTip("target.create"))}">需要 target.create</span>`;
  const registryAction = registryReady ? "" : canAny(["credential.create_private", "credential.create_shared"])
    ? `<button class="btn sm" type="button" data-action="credential-drawer" data-type="registry">创建镜像仓库凭证</button>`
    : `<span class="tip" title="${esc(permissionTip("credential.create_private"))}">需要 credential.create_*</span>`;
  return `<div class="preflight-inline">
    ${preflightRow(targetReady, "Kubernetes target", targetDetail, targetAction)}
    ${preflightRow(registryReady, "Registry 凭证", registryDetail, registryAction)}
  </div>`;
}

// wizardGenerationNotices 展示本次生成读取了哪些线上配置、是否使用 AI，避免“黑盒生成”。
// info 类信息默认折叠成一行摘要，只有异常（warn）才常驻显示，降低对表单的视觉干扰。
function wizardGenerationNotices(wizard) {
  const infos = [];
  const warns = [];
  const sync = wizard.clusterSync;
  if (sync) {
    if (sync.found) {
      const resources = (sync.resources || []).join("、") || "deployment";
      infos.push(`<p><b>集群同步</b>：已从 ${esc(sync.namespace || "")}/${esc(sync.app_name || "")} 继承 ${sync.synced_fields || 0} 个字段（来源资源：${esc(resources)}）；镜像 digest 仍以本次构建产物为准。</p>`);
    } else if ((sync.warnings || []).length) {
      warns.push(`未能从集群读取已部署资源，已降级为仓库规则生成：${esc(sync.warnings.join("；"))}`);
    } else {
      infos.push("<p><b>集群同步</b>：集群中尚未发现该应用的同名 Deployment，本次由仓库规则生成。</p>");
    }
    if (sync.found && (sync.warnings || []).length) {
      warns.push(`集群同步提示：${esc(sync.warnings.join("；"))}`);
    }
  }
  const ai = wizard.ai;
  if (ai) {
    if (ai.mode === "ai") {
      const adopted = (ai.adopted_fields || []).join("、");
      infos.push(`<p><b>AI 补全</b>：${esc(ai.provider || "")}${ai.model ? ` / ${esc(ai.model)}` : ""}；采纳字段：${esc(adopted || "（未覆盖规则高置信度字段）")}。AI 只输出结构化 AppSpec，不接触凭证、不执行命令。</p>`);
    } else if (ai.fallback) {
      warns.push("AI 调用失败，已回退内置规则生成；可在字段来源中看到回退结果。");
    } else {
      infos.push(`<p><b>本次未调用 AI</b>：${esc(ai.configured ? "规则已填满必填字段，无需 AI 补全" : "未启用/未配置 AI 网关，使用内置规则")}（provider=${esc(ai.provider || "rules-only")}）。</p>`);
    }
  }
  const chips = [];
  if (sync) chips.push(sync.found ? `<span class="badge ok">集群同步 ${sync.synced_fields || 0} 字段</span>` : `<span class="badge muted">未同步集群</span>`);
  if (ai) chips.push(ai.mode === "ai" ? `<span class="badge ai">AI 补全 ${(ai.adopted_fields || []).length} 项</span>` : `<span class="badge muted">${ai.fallback ? "AI 回退规则" : "规则模式"}</span>`);
  const infoBlock = infos.length
    ? `<details class="gen-note"><summary>${chips.join("")}<span>查看生成说明</span></summary><div class="gen-note-body">${infos.join("")}</div></details>`
    : "";
  return `${warns.map((text) => notice("warn", text)).join("")}${infoBlock}`;
}

function wizardStepBasic(wizard, project, builds) {
  const spec = wizard.raw;
  const projectOptions = state.projects.map((item) => `<option value="${item.id}" ${item.id === wizard.projectId ? "selected" : ""}>${esc(item.name)} · ${esc(item.status)}</option>`).join("");
  const buildOptions = builds.length
    ? builds.map((build) => `<option value="${build.id}" data-full="${esc(build.commit_sha || build.id)}" ${build.id === wizard.buildId ? "selected" : ""}>${esc((build.commit_sha || build.id).slice(0, 8))} · ${esc(build.ref || "—")} · ${esc(fmtTime(build.created_at))}</option>`).join("")
    : `<option value="">暂无成功构建</option>`;
  const images = projectImagesOf(wizard.projectId);
  const buildVersions = new Map(builds.map((build) => [build.id, pickVersionArg(parseBuildArgsObject(build.build_args)).version]));
  const imageOptions = images.length
    ? images.map((img) => {
        const version = buildVersions.get(img.build_id);
        const optTitle = [img.digest, img.commit_sha].filter(Boolean).join(" · ");
        return `<option value="${img.id}" title="${esc(optTitle)}" ${img.id === wizard.artifactId ? "selected" : ""}>${esc(img.repository || "镜像")} · ${esc(img.dockerfile_path || "Dockerfile")} · ${esc(shortDigest(img.digest, 19))}${version ? ` · ${esc(version)}` : ""}${img.commit_sha ? ` · ${esc(img.commit_sha.slice(0, 8))}` : ""}</option>`;
      }).join("")
    : `<option value="">暂无成功构建的镜像</option>`;
  const credKnown = can("credential.read");
  const registryReady = Boolean(project && project.registry_credential_id) || (credKnown && registryCredentials().length > 0);
  const registryBlocked = credKnown && !registryReady;
  const generateReason = !project || !wizard.buildId
    ? "请先选择项目与成功构建"
    : !can("project.build")
      ? permissionTip("project.build")
      : registryBlocked ? "缺少 registry 凭证，构建无法推送镜像" : "";
  const target = project && project.target_id ? state.targets.find((item) => item.id === project.target_id) : null;
  const wizardEnvs = project ? projectEnvironmentsOf(project.id) : [];
  const selectedEnvInfo = wizardEnvs.find((env) => env.name === wizard.environment) || null;
  const selectedEnvTarget = selectedEnvInfo ? state.targets.find((item) => item.id === selectedEnvInfo.target_id) : null;
  const targetNamespace = (selectedEnvTarget && selectedEnvTarget.namespace) || (target && target.namespace) || "目标 namespace";
  const aiStatus = state.aiStatus || {};
  const aiReady = !!aiStatus.ready;
  const aiSummary = aiReady
    ? `AI 已启用：${aiStatus.provider || "openai-compatible"}${aiStatus.model ? " / " + aiStatus.model : ""}`
    : `规则模式（${aiStatus.reason || "未配置 AI 网关"}）`;
  const aiConfigHint = state.user && state.user.is_platform_admin
    ? ` <a class="help-inline-link" href="#/settings/system">去 设置 → 系统配置 → AI 修改</a>`
    : "（由平台管理员在 设置 → 系统配置 → AI 配置）";
  const base = `<div class="form-section"><div class="form-section-title">部署前置检查</div>
      ${wizardPreflight(project)}
    </div>
    <div class="form-section"><div class="form-section-title">来源 ${helpPop("<b>「生成 AppSpec」是什么</b><br>读取所选成功构建的只读源码快照（Dockerfile、.env.example、K8s 清单），并读取目标集群中当前已部署的 Deployment/Service/Ingress 与平台托管的配置对象，继承线上访问地址、副本、端口、环境变量与探针，生成一份可编辑的部署规格。<br><br>生成过程<b>不会修改集群</b>；后续步骤补全字段并点击「确认并生成 DeployPlan」后才会进入部署。")}</div>
      <div class="form-grid">
        <label class="field">项目<select name="project_id" data-wizard-project>${projectOptions}</select></label>
        <label class="field">成功构建<select name="build_id" data-wizard-build>${buildOptions}</select></label>
        ${images.length ? `<label class="field">部署镜像<select name="artifact_id" data-wizard-artifact>${imageOptions}</select></label>` : ""}
        ${wizardEnvs.length ? `<label class="field">部署环境<select name="environment" data-wizard-env><option value="">不指定（使用项目绑定 target）</option>${wizardEnvs.map((env) => {
          const envTarget = state.targets.find((item) => item.id === env.target_id);
          return `<option value="${esc(env.name)}" ${wizard.environment === env.name ? "selected" : ""}>${esc(env.name)} · ${esc(envTarget ? `${envTarget.name} · ${envTarget.namespace}` : env.target_id)}</option>`;
        }).join("")}</select><span class="hint">生成与部署都将绑定该环境的 target 与 namespace；切换环境需重新生成 AppSpec</span></label>` : ""}
      </div>
      <div class="wz-actions">
        <button class="btn primary" type="button" data-action="wizard-generate" ${generateReason ? `disabled title="${esc(generateReason)}"` : ""}>生成 AppSpec</button>
        ${wizard.artifact && wizard.artifact.digest ? `<span class="hint mono" data-full="${esc(wizard.artifact.digest)}">digest ${esc(shortDigest(wizard.artifact.digest, 24))}</span>` : `<span class="hint">会重新读取只读快照并抽取证据</span>`}
      </div>
      ${generateReason ? `<p class="preflight-reason" role="note">生成 AppSpec 暂不可用：${esc(generateReason)}${project && !wizard.buildId ? ` <a class="help-inline-link" href="#/projects/${project.id}/builds">去项目构建页触发构建</a>` : ""}</p>` : ""}
    </div>
    <div class="form-section"><div class="form-section-title">同步与 AI ${helpPop(`<b>集群同步</b><br>读取 ${esc(targetNamespace)} 中同名 Deployment/Service/Ingress 与平台托管的 ConfigMap/Secret，继承线上已生效配置；线上尚无资源或读取失败时自动降级为仓库规则，不影响生成。<br><br><b>AI 状态</b><br>${esc(aiSummary)}${aiConfigHint}<br>AI 仅用于 AppSpec 生成阶段补全低置信度必填字段，只接收事实与骨架，不接触凭证、不执行命令。`)}</div>
      <div class="form-grid">
        <label class="check-field"><input type="checkbox" data-wizard-sync ${wizard.syncCluster === false ? "" : "checked"}><span>生成时同步集群当前部署（${esc(targetNamespace)}${selectedEnvInfo ? ` · 环境 ${esc(selectedEnvInfo.name)}` : ""}）</span></label>
        <label class="field">AI 补全方式<select data-wizard-ai>
          <option value="auto" ${wizard.aiProvider !== "rules" ? "selected" : ""}>跟随系统配置（${aiReady ? "AI 已启用" : "规则模式"}）</option>
          <option value="rules" ${wizard.aiProvider === "rules" ? "selected" : ""}>仅使用内置规则（不调用 AI）</option>
        </select></label>
      </div>
    </div>`;
  if (!spec) {
    return `<div class="wz-card"><div class="wz-body">${base}<div class="empty-inline">尚未生成 AppSpec。选择项目与成功构建后点击「生成 AppSpec」；生成后这里会出现可编辑的部署规格与配置示例。</div></div></div>`;
  }
  const ports = (spec.ports && spec.ports[0]) || {};
  const resources = spec.resources || { requests: {}, limits: {} };
  const app = spec.app || {};
  const pendingIssues = ((wizard.validation && wizard.validation.issues) || []).filter((item) => item.severity === "needs_input" || item.severity === "error");
  const issueLabel = (item) => {
    const hit = /^env\[(\d+)\]/.exec(item.field || "");
    if (hit && Array.isArray(spec.env) && spec.env[Number(hit[1])]) {
      return `环境变量 ${spec.env[Number(hit[1])].name || hit[0]}`;
    }
    return item.field || "字段";
  };
  const issueNotice = pendingIssues.length
    ? notice("warn", `生成的 AppSpec 还有 ${pendingIssues.length} 个字段需要补全：${esc(pendingIssues.slice(0, 6).map((item) => `${issueLabel(item)}（${item.message}）`).join("；"))}${pendingIssues.length > 6 ? " 等" : ""}。空的环境变量请在步骤 2 的「环境变量」中补值；ConfigMap / Secret 请在步骤 2 的「配置与密钥」声明，并通过 envFrom 整组注入或 secret_ref 单项引用。`)
    : "";
  return `<div class="wz-card"><div class="wz-body">${base}</div></div>${wizardGenerationNotices(wizard)}${issueNotice}
    <form id="wizard-form" data-form="wizard">
      <div class="form-section">
        <div class="form-section-title">应用</div>
        <div class="form-grid">
          <label class="field">应用名（只读）<input class="locked" name="app_name" value="${esc(app.name || "")}" readonly title="应用名由后端按项目固定，修改会被拒绝（APP_NAME_IMMUTABLE）"></label>
          <label class="field">镜像 digest（只读）<input class="locked" value="${esc((spec.image && spec.image.digest) || "")}" readonly></label>
          <label class="field">镜像拉取策略<select name="image_pull_policy">
            <option value="Always" ${(!spec.image || !spec.image.image_pull_policy || spec.image.image_pull_policy === "Always") ? "selected" : ""}>Always（每次从仓库校验，多节点一致）</option>
            <option value="IfNotPresent" ${spec.image && spec.image.image_pull_policy === "IfNotPresent" ? "selected" : ""}>IfNotPresent（优先使用节点本地缓存）</option>
          </select></label>
          <label class="field"><span class="label">副本数<span class="req-badge">必填</span></span><input name="replicas" type="number" min="1" max="50" value="${esc(spec.replicas || 1)}"></label>
          <label class="field">更新策略<select name="strategy">
            <option value="RollingUpdate" ${(!spec.strategy || spec.strategy.type === "RollingUpdate") ? "selected" : ""}>RollingUpdate</option>
            <option value="Recreate" ${spec.strategy && spec.strategy.type === "Recreate" ? "selected" : ""}>Recreate</option>
          </select></label>
          <div class="field">
            <label class="label" for="wz-container-port">容器端口<span class="req-badge">必填</span></label>
            <input id="wz-container-port" name="container_port" type="number" min="1" max="65535" value="${esc(ports.container_port || "")}" required>
          </div>
          <label class="field">Service 端口<input name="service_port" type="number" min="1" max="65535" value="${esc(ports.service_port || ports.container_port || "")}"></label>
        </div>
        <div class="preset-row">
          <span class="preset-label"><span class="spark">✦</span>示例</span>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="port-80">Web 80</button>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="port-3000">Node 3000</button>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="port-8080">服务 8080</button>
          <span class="hint">同项目已有端口时可直接沿用，不确定选「服务 8080」。</span>
        </div>
      </div>
      <div class="form-section">
        <div class="form-section-title">资源</div>
        <div class="preset-row">
          <span class="preset-label"><span class="spark">✦</span>规格示例</span>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="res-small">轻量（100m / 128Mi）</button>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="res-standard">标准（250m / 256Mi）</button>
          <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="res-large">较大（500m / 512Mi）</button>
        </div>
        <div class="form-grid">
          <label class="field">CPU requests<input name="cpu_req" value="${esc(resources.requests.cpu || "")}" placeholder="100m"></label>
          <label class="field">内存 requests<input name="mem_req" value="${esc(resources.requests.memory || "")}" placeholder="128Mi"></label>
          <label class="field">CPU limits<input name="cpu_lim" value="${esc(resources.limits.cpu || "")}" placeholder="500m"></label>
          <label class="field">内存 limits<input name="mem_lim" value="${esc(resources.limits.memory || "")}" placeholder="512Mi"></label>
        </div>
      </div>
    </form>`;
}

// 折叠区块的展开状态存在 wizard.sections；首次渲染按「是否已有内容」决定。
function wizardSectionOpen(wizard, key, hasContent) {
  const stored = wizard.sections && wizard.sections[key];
  if (typeof stored === "boolean") return stored;
  return Boolean(hasContent);
}

const ENV_PREVIEW_LIMIT = 6;

function envRowHtml(row, index, hidden = false) {
  const kind = row.secret_ref ? "secret" : row.config_map_ref ? "cm" : "value";
  const ref = row.secret_ref || row.config_map_ref || {};
  const valHidden = kind === "value" ? "" : "hidden";
  const refHidden = kind === "value" ? "hidden" : "";
  return `<div class="env-item" data-env-row ${hidden ? "hidden" : ""}>
    <div class="env-field"><input data-env-name value="${esc(row.name || "")}" placeholder="变量名，如 APP_ENV" aria-label="环境变量名" autocomplete="off"></div>
    <div class="env-field"><select data-env-kind aria-label="值来源">
      <option value="value" ${kind === "value" ? "selected" : ""}>明文值</option>
      <option value="secret" ${kind === "secret" ? "selected" : ""}>Secret 引用</option>
      <option value="cm" ${kind === "cm" ? "selected" : ""}>ConfigMap 引用</option>
    </select></div>
    <div class="env-field" data-env-value-field ${valHidden}><input data-env-value value="${esc(row.value || "")}" placeholder="变量值" aria-label="变量值" autocomplete="off"></div>
    <div class="env-field env-ref" data-env-ref-field ${refHidden}>
      <div class="env-field"><input data-env-ref-name value="${esc(ref.name || "")}" placeholder="对象名" aria-label="引用对象名" autocomplete="off"></div>
      <div class="env-field"><input data-env-ref-key value="${esc(ref.key || "")}" placeholder="键名" aria-label="引用键名" autocomplete="off"></div>
    </div>
    <button class="icon-btn sm" type="button" data-action="wizard-env-remove" data-index="${index}" title="移除该变量" aria-label="移除变量">×</button>
  </div>`;
}

function envRowCount(wizard) {
  const spec = wizard && wizard.raw ? wizard.raw : {};
  const items = Array.isArray(spec.env) ? spec.env : [];
  const drafts = wizard && Array.isArray(wizard.envDrafts) ? wizard.envDrafts : [];
  return items.length + (drafts.length || Math.max(0, Number(wizard && wizard.envRowsExtra) || 0));
}

function envRowsHtml(wizard) {
  const spec = wizard.raw || {};
  const items = Array.isArray(spec.env) ? spec.env : [];
  const expanded = !!wizard.envExpanded;
  const html = items.map((item, index) => envRowHtml(item || {}, index, !expanded && index >= ENV_PREVIEW_LIMIT));
  const drafts = Array.isArray(wizard.envDrafts) ? wizard.envDrafts : [];
  if (drafts.length) {
    // 新增的待填行始终可见，避免收起态下点「添加变量」看不到新行。
    drafts.forEach((draft, i) => html.push(envRowHtml(draft || {}, items.length + i)));
  } else {
    const extra = Math.max(0, Number(wizard.envRowsExtra) || 0);
    for (let i = 0; i < extra; i += 1) html.push(envRowHtml({ name: "", value: "" }, items.length + i, !expanded && items.length + i >= ENV_PREVIEW_LIMIT));
  }
  return html.join("");
}

function envRowSearchText(row) {
  const part = (selector) => {
    const input = row.querySelector(selector);
    return input ? input.value : "";
  };
  const kindSel = row.querySelector("[data-env-kind]");
  const kind = kindSel && kindSel.selectedOptions[0] ? kindSel.selectedOptions[0].textContent : "";
  return [part("[data-env-name]"), kind, part("[data-env-value]"), part("[data-env-ref-name]"), part("[data-env-ref-key]")].join(" ").toLowerCase();
}

function isEnvDraftRow(wizard, index) {
  const spec = wizard && wizard.raw && Array.isArray(wizard.raw.env) ? wizard.raw.env : [];
  const drafts = wizard && Array.isArray(wizard.envDrafts) ? wizard.envDrafts : [];
  return index >= spec.length && index < spec.length + drafts.length;
}

function applyEnvFilter(card) {
  if (!card) return;
  const filterInput = card.querySelector("[data-env-filter]");
  const query = filterInput ? filterInput.value.trim().toLowerCase() : "";
  const wizard = state.wizard;
  const expanded = !!(wizard && wizard.envExpanded);
  const rows = [...card.querySelectorAll("[data-env-row]")];
  let visible = 0;
  rows.forEach((row, index) => {
    const match = !query || envRowSearchText(row).includes(query);
    const pinned = isEnvDraftRow(wizard, index);
    const show = match && (query || expanded || pinned || index < ENV_PREVIEW_LIMIT);
    row.hidden = !show;
    if (show) visible += 1;
  });
  const more = card.querySelector("[data-env-more]");
  if (more) more.hidden = Boolean(query) || rows.length <= ENV_PREVIEW_LIMIT;
  const info = card.querySelector("[data-env-filter-info]");
  if (info) info.textContent = query ? `匹配 ${visible} / ${rows.length} 项` : "";
}

function toggleEnvRows(button) {
  const card = button.closest(".wz-card") || document;
  const wizard = state.wizard;
  if (!wizard) return;
  wizard.envExpanded = !wizard.envExpanded;
  const filterInput = card.querySelector("[data-env-filter]");
  if (filterInput) filterInput.value = "";
  const rows = [...card.querySelectorAll("[data-env-row]")];
  rows.forEach((row, index) => {
    row.hidden = !wizard.envExpanded && !isEnvDraftRow(wizard, index) && index >= ENV_PREVIEW_LIMIT;
  });
  button.textContent = wizard.envExpanded ? "收起多余项" : `展开全部（共 ${rows.length} 项）`;
  const hint = card.querySelector("[data-env-more-hint]");
  if (hint) hint.textContent = wizard.envExpanded ? "已展开全部变量" : `默认先显示前 ${ENV_PREVIEW_LIMIT} 项`;
  const info = card.querySelector("[data-env-filter-info]");
  if (info) info.textContent = "";
}

function wizardStepNetwork(wizard) {
  const spec = wizard.raw;
  if (!spec) return `<div class="wz-card"><div class="wz-body"><div class="empty-inline">请先在步骤 1 生成 AppSpec。</div></div></div>`;
  const ingress = spec.ingress || {};
  const appName = (spec.app && spec.app.name) || "app";
  const project = projectOf(wizard.projectId);
  const envs = project ? projectEnvironmentsOf(project.id) : [];
  const envInfo = envs.find((item) => item.name === wizard.environment);
  const target = state.targets.find((item) => item.id === ((envInfo && envInfo.target_id) || (project && project.target_id)));
  const baseDomain = (target && target.base_domain) || "";
  const hostPlaceholder = baseDomain ? `${appName}.${baseDomain}` : "app.example.com";
  const containerPort = (spec.ports && spec.ports[0] && spec.ports[0].container_port) || "";
  const envItems = Array.isArray(spec.env) ? spec.env : [];
  const volumes = volumeRowPairs(spec);
  const cms = managedRowList(spec, "cm");
  const secs = managedRowList(spec, "sec");
  const envFrom = Array.isArray(spec.env_from) ? spec.env_from : [];
  const ingressOpen = Boolean(ingress.enabled);
  const chevron = `<svg class="chev" viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>`;
  const toggleBtn = (key, open) => `<button class="wz-toggle ${open ? "" : "is-collapsed"}" type="button" data-action="wizard-toggle-section" data-section="${key}" aria-expanded="${open}">${open ? "收起" : "展开"}${chevron}</button>`;
  const head = (title, tag, sub, right) => `<div class="wz-head"><div class="wz-head-main"><div class="wz-title">${title}${tag ? `<span class="wz-tag">${tag}</span>` : ""}</div>${sub ? `<div class="wz-sub">${sub}</div>` : ""}</div>${right ? `<div class="wz-head-right">${right}</div>` : ""}</div>`;

  const ingressCard = `<div class="wz-card">
    ${head("对外访问", "Ingress", "按域名把服务暴露到集群外；不对外暴露时关闭即可，稍后也能重新开启。", `<label class="switch"><input type="checkbox" name="ingress_enabled" data-ingress-enabled ${ingressOpen ? "checked" : ""}><span class="switch-track"></span><span>启用</span></label>${helpPop("Ingress 通过 host + path 把流量转发到 Service。启用 TLS 需要目标 namespace 中已存在对应的 Secret；如果集群使用 cert-manager，可先填计划中的 Secret 名称或留空。")}`)}
    <div class="wz-body">
      <div class="preset-row">
        <span class="preset-label"><span class="spark">✦</span>配置示例</span>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="ingress-https">HTTPS 域名</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="ingress-http">仅 HTTP</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="ingress-off">不对外暴露</button>
        ${baseDomain ? `<span class="hint">目标域名后缀：<code>${esc(baseDomain)}</code></span>` : ""}
      </div>
      <div class="wz-off-note" data-ingress-off ${ingressOpen ? "hidden" : ""}>当前未启用 Ingress：容器仅通过集群内 Service 访问，适合内部服务或已在集群内配置网关的场景。</div>
      <div class="form-grid" data-ingress-fields ${ingressOpen ? "" : "hidden"}>
        <label class="field"><span class="label">Host<span class="req-badge">必填</span></span><input name="ingress_host" value="${esc(ingress.host || "")}" placeholder="${esc(hostPlaceholder)}" autocomplete="off"></label>
        <div class="field">
          <label class="label" for="wz-ingress-path">Path</label>
          <input id="wz-ingress-path" name="ingress_path" value="${esc(ingress.path || "/")}" placeholder="/" autocomplete="off">
        </div>
        <label class="field">路径匹配 PathType<select name="ingress_path_type">
          <option value="Prefix" ${(!ingress.path_type || ingress.path_type === "Prefix") ? "selected" : ""}>Prefix（推荐）</option>
          <option value="ImplementationSpecific" ${ingress.path_type === "ImplementationSpecific" ? "selected" : ""}>ImplementationSpecific</option>
          <option value="Exact" ${ingress.path_type === "Exact" ? "selected" : ""}>Exact</option>
        </select><span class="help">默认 Prefix 即可；Exact 仅匹配完全相同的路径。</span></label>
        <div class="field">
          <span class="label">TLS</span>
          <label class="check-field"><input type="checkbox" name="ingress_tls" data-ingress-tls ${ingress.tls ? "checked" : ""}><span>启用 HTTPS（TLS）</span></label>
        </div>
        <label class="field" data-ingress-tls-field ${ingress.tls ? "" : "hidden"}>TLS Secret<input name="ingress_tls_secret" value="${esc(ingress.tls_secret || "")}" placeholder="例如 ${esc(appName)}-tls（可留空）" autocomplete="off"><span class="help">必须是目标 namespace 中已存在的 Secret 名称。</span></label>
      </div>
    </div>
  </div>`;

  const envTotal = envRowCount(wizard);
  const envToolbar = envTotal > ENV_PREVIEW_LIMIT ? `<div class="env-toolbar">
        <input class="input env-filter" type="search" data-env-filter placeholder="筛选环境变量（名称 / 值 / 引用）" aria-label="筛选环境变量" autocomplete="off">
        <span class="hint" data-env-filter-info></span>
      </div>` : "";
  const envMore = envTotal > ENV_PREVIEW_LIMIT ? `<div class="env-more" data-env-more>
        <button class="btn sm" type="button" data-action="wizard-env-toggle-all">${wizard.envExpanded ? "收起多余项" : `展开全部（共 ${envTotal} 项）`}</button>
        <span class="hint" data-env-more-hint>${wizard.envExpanded ? "已展开全部变量" : `默认先显示前 ${ENV_PREVIEW_LIMIT} 项`}</span>
      </div>` : "";
  const envCard = `<div class="wz-card">
    ${head("环境变量", "env", "键值对形式的运行配置；敏感值建议改用 Secret 引用，不把明文写进部署规格。", `<span class="wz-count ${envTotal ? "on" : ""}">${envTotal} 项</span>${helpPop("每行一个变量。<b>明文值</b>直接写入清单；<b>Secret 引用</b> / <b>ConfigMap 引用</b>只记录对象名与键名，不会把明文存进平台。<br><br>生成 AppSpec 时已自动带出变量，只需补全空值或点击示例补齐常见项。")}`)}
    <div class="wz-body">
      <div class="preset-row">
        <span class="preset-label"><span class="spark">✦</span>常见示例</span>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="env-basic">基础运行环境</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="env-web">监听端口 PORT${containerPort ? `=${esc(String(containerPort))}` : ""}</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="env-timezone">时区 Asia/Shanghai</button>
      </div>
      ${envToolbar}
      <div class="env-editor" data-env-list>${envRowsHtml(wizard) || `<div class="empty-inline">还没有环境变量；可从上方示例载入，或点击「添加变量」手动填写。</div>`}</div>
      ${envMore}
      <div class="wz-actions">
        <button class="btn sm" type="button" data-action="wizard-env-add">添加变量</button>
        <span class="hint">较长的配置建议放进下方 ConfigMap，再用 envFrom 整组注入。</span>
      </div>
      <details class="advanced">
        <summary>高级：查看 env JSON</summary>
        <div class="advanced-body">
          <label class="field">env（JSON 数组，由上方结构化编辑自动同步）<textarea name="env" rows="6" readonly>${esc(JSON.stringify(spec.env || [], null, 2))}</textarea><span class="field-error" id="wizard-env-error"></span></label>
        </div>
      </details>
    </div>
  </div>`;

  const storageOpen = wizardSectionOpen(wizard, "storage", volumes.length > 0);
  const storageCard = `<div class="wz-card">
    ${head("存储卷", "PVC / hostPath", "支持引用已有 PVC 或挂载宿主机目录 hostPath；平台不会创建或删除 PVC。", `<span class="wz-count ${volumes.length ? "on" : ""}">${volumes.length ? `${volumes.length} 个卷` : "未配置"}</span>${helpPop("PVC 只引用目标 namespace 中已存在的 PVC，请先 <code>kubectl apply</code> 并确认状态为 Bound；RWO 卷建议使用 Recreate 策略。<br><br><b>hostPath</b> 直接挂载节点目录（如 <code>/data/app</code>），仅适用于单节点或可接受节点差异的场景；禁止系统敏感目录。平台不负责创建或备份目录。<br><br>卷名与挂载名一致；只读挂载请开启「只读」；subPath 可选。")}${toggleBtn("storage", storageOpen)}`)}
    <div class="wz-body" data-wz-body="storage" ${storageOpen ? "" : "hidden"}>
      <div class="preset-row">
        <span class="preset-label"><span class="spark">✦</span>示例</span>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="volume-data">数据目录 /data</button>
        <span class="hint">默认填入 PVC ${esc(appName)}-data；也可把卷来源切换为 hostPath 并填节点绝对路径。</span>
      </div>
      <div class="volume-list" data-volume-list>${volumeRows(wizard)}</div>
      <div class="wz-actions">
        <button class="btn sm" type="button" data-action="wizard-add-volume">添加存储卷</button>
      </div>
    </div>
  </div>`;

  const managedHas = cms.length + secs.length > 0;
  const managedOpen = wizardSectionOpen(wizard, "config", managedHas);
  const configCard = `<div class="wz-card">
    ${head("配置与密钥", "ConfigMap / Secret", "由平台声明式管理：与 Deployment 一起 apply，随 revision 生效，回滚时一起回退。", `<span class="wz-count ${managedHas ? "on" : ""}">${managedHas ? `${cms.length} CM · ${secs.length} Secret` : "未声明"}</span>${helpPop("ConfigMap / Secret 名称必须等于应用名或以「应用名-」开头，避免与其他应用冲突。<br><br><b>ConfigMap</b>：明文配置，可整目录挂载或供 env 引用。<br><b>Secret</b>：密钥值只写不读，显示 <code>******</code> 表示保持已保存值；可被 env 的 secret_ref 引用，或通过 mount_path 挂载成文件。")}${toggleBtn("config", managedOpen)}`)}
    <div class="wz-body" data-wz-body="config" ${managedOpen ? "" : "hidden"}>
      <div class="preset-row">
        <span class="preset-label"><span class="spark">✦</span>示例</span>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="cm-example">ConfigMap 示例</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="secret-example">Secret 示例</button>
        <span class="hint">载入后在示例值上直接修改即可。</span>
      </div>
      <div class="wz-group">
        <div class="wz-subhead"><b>ConfigMap</b><span class="hint">mount_path 非空时整目录只读挂载；留空则仅供 env / envFrom 引用。</span></div>
        <div class="managed-list">${configMapRows(wizard) || `<div class="empty-inline">未声明 ConfigMap。需要注入配置文件或环境数据时点击「添加 ConfigMap」。</div>`}</div>
        <div class="wz-actions"><button class="btn sm" type="button" data-action="wizard-add-configmap">添加 ConfigMap</button></div>
      </div>
      <div class="wz-group">
        <div class="wz-subhead"><b>Secret</b><span class="hint">密钥值只写不读；显示 ****** 表示保持已保存值。</span></div>
        <div class="managed-list">${secretRows(wizard) || `<div class="empty-inline">未声明 Secret。需要注入密钥时点击「添加 Secret」。</div>`}</div>
        <div class="wz-actions"><button class="btn sm" type="button" data-action="wizard-add-secret">添加 Secret</button></div>
      </div>
    </div>
  </div>`;

  const envFromOpen = wizardSectionOpen(wizard, "envfrom", envFrom.length > 0);
  const declaredCM = cms.map((item) => item.name).filter(Boolean);
  const declaredSec = secs.map((item) => item.name).filter(Boolean);
  const quickButtons = [
    ...declaredCM.map((name) => `<button class="preset-chip" type="button" data-action="wizard-preset" data-preset="envfrom" data-kind="config_map" data-name="${esc(name)}">+ ${esc(name)}</button>`),
    ...declaredSec.map((name) => `<button class="preset-chip" type="button" data-action="wizard-preset" data-preset="envfrom" data-kind="secret" data-name="${esc(name)}">+ ${esc(name)}</button>`),
  ].join("");
  const envFromCard = `<div class="wz-card">
    ${head("整组注入", "envFrom", "把 ConfigMap / Secret 的全部键批量注入为环境变量；单项覆盖仍使用上面的环境变量。", `<span class="wz-count ${envFrom.length ? "on" : ""}">${envFrom.length ? `${envFrom.length} 项` : "未配置"}</span>${helpPop("对应 Kubernetes envFrom，适合整组 .env 配置。引用名称可以是本规格声明的对象，也可以是目标 namespace 已存在的同名 ConfigMap / Secret。")}${toggleBtn("envfrom", envFromOpen)}`)}
    <div class="wz-body" data-wz-body="envfrom" ${envFromOpen ? "" : "hidden"}>
      ${declaredCM.length || declaredSec.length ? `<div class="preset-row"><span class="preset-label"><span class="spark">✦</span>一键注入已声明对象</span><div class="quick-inject">${quickButtons}</div></div>` : ""}
      <div class="managed-list">${envFromRows(wizard) || `<div class="empty-inline">未配置 envFrom。可在声明 ConfigMap / Secret 后点击「添加 envFrom」整组注入。</div>`}</div>
      <div class="wz-actions"><button class="btn sm" type="button" data-action="wizard-add-envfrom">添加 envFrom</button></div>
      <datalist id="wz-cm-names">${declaredCM.map((name) => `<option value="${esc(name)}"></option>`).join("")}</datalist>
      <datalist id="wz-sec-names">${declaredSec.map((name) => `<option value="${esc(name)}"></option>`).join("")}</datalist>
    </div>
  </div>`;

  return `<form id="wizard-form" data-form="wizard">
    ${ingressCard}
    ${envCard}
    ${storageCard}
    ${configCard}
    ${envFromCard}
  </form>`;
}

// envFrom 行：整组把 ConfigMap / Secret 注入环境变量。
function envFromRowHtml(row, index) {
  return `<div class="envfrom-row" data-ef-row>
    <label class="field">来源<select data-ef-kind>
      <option value="config_map" ${row.kind !== "secret" ? "selected" : ""}>ConfigMap</option>
      <option value="secret" ${row.kind === "secret" ? "selected" : ""}>Secret</option>
    </select></label>
    <label class="field">名称<input data-ef-name value="${esc(row.name)}" list="${row.kind === "secret" ? "wz-sec-names" : "wz-cm-names"}" placeholder="选择已声明对象或输入已存在的名称" autocomplete="off"></label>
    <label class="field">前缀（可选）<input data-ef-prefix value="${esc(row.prefix)}" placeholder="例如 APP_"></label>
    <button class="btn sm danger" type="button" data-action="wizard-remove-envfrom" data-index="${index}">移除</button>
  </div>`;
}

function envFromRows(wizard) {
  const spec = wizard.raw || {};
  const items = Array.isArray(spec.env_from) ? spec.env_from : [];
  const html = items.map((item, index) => envFromRowHtml({
    kind: item.secret_ref ? "secret" : "config_map",
    name: item.secret_ref || item.config_map_ref || "",
    prefix: item.prefix || "",
  }, index));
  const extra = Math.max(0, Number(wizard.envFromRowsExtra) || 0);
  for (let i = 0; i < extra; i += 1) {
    html.push(envFromRowHtml({ kind: "config_map", name: "", prefix: "" }, items.length + i));
  }
  return html.join("");
}

// 存储卷行由 spec.volumes 与 spec.volume_mounts 联合派生：孤儿挂载也要显示，避免表单静默丢弃。
function volumeRowPairs(spec) {
  const volumes = Array.isArray(spec.volumes) ? spec.volumes : [];
  const mounts = Array.isArray(spec.volume_mounts) ? spec.volume_mounts : [];
  const mountsByName = new Map();
  mounts.forEach((mount) => {
    if (mount && mount.name && !mountsByName.has(mount.name)) mountsByName.set(mount.name, mount);
  });
  const rows = [];
  const used = new Set();
  volumes.forEach((volume) => {
    const name = (volume && volume.name) || "";
    const claim = (volume && volume.persistent_volume_claim) || {};
    const hostPath = (volume && volume.host_path) || null;
    const mount = (name && mountsByName.get(name)) || {};
    if (name) used.add(name);
    const source = hostPath ? `hostPath:${hostPath.type || ""}` : "pvc";
    const target = hostPath ? (hostPath.path || "") : (claim.claim_name || "");
    rows.push({ name, source, target, path: mount.mount_path || "", sub: mount.sub_path || "", ro: !!claim.read_only || !!mount.read_only });
  });
  mounts.forEach((mount) => {
    if (!mount || !mount.name || used.has(mount.name)) return;
    rows.push({ name: mount.name, source: "pvc", target: "", path: mount.mount_path || "", sub: mount.sub_path || "", ro: !!mount.read_only });
  });
  return rows;
}

function volumeSourceSelect(selected) {
  const options = [
    ["pvc", "PVC"],
    ["hostPath:", "hostPath（不校验类型）"],
    ["hostPath:DirectoryOrCreate", "hostPath: DirectoryOrCreate"],
    ["hostPath:Directory", "hostPath: Directory"],
    ["hostPath:FileOrCreate", "hostPath: FileOrCreate"],
    ["hostPath:File", "hostPath: File"],
  ];
  return options.map(([value, label]) => `<option value="${value}" ${selected === value ? "selected" : ""}>${label}</option>`).join("");
}

function volumeRowHtml(row, index) {
  return `<div class="volume-row" data-volume-row>
    <label class="field">卷名<input data-vol-name value="${esc(row.name)}" placeholder="data"></label>
    <label class="field">来源 / PVC 名或宿主机路径<select data-vol-source>${volumeSourceSelect(row.source || "pvc")}</select><input data-vol-target value="${esc(row.target || "")}" placeholder="app-data 或 /data/esp-control-web"></label>
    <label class="field">挂载路径<input data-vol-path value="${esc(row.path)}" placeholder="/data"></label>
    <label class="field">subPath（可选）<input data-vol-sub value="${esc(row.sub)}" placeholder="可选"></label>
    <label class="check-field"><input type="checkbox" data-vol-ro ${row.ro ? "checked" : ""}><span>只读</span></label>
    <button class="btn sm danger" type="button" data-action="wizard-remove-volume" data-index="${index}">移除</button>
  </div>`;
}

function volumeRows(wizard) {
  const rows = volumeRowPairs(wizard.raw || {});
  const extra = Math.max(0, Number(wizard.volumeRowsExtra) || 0);
  const html = rows.map((row, index) => volumeRowHtml(row, index));
  for (let i = 0; i < extra; i += 1) {
    html.push(volumeRowHtml({ name: "", source: "pvc", target: "", path: "", sub: "", ro: false }, rows.length + i));
  }
  if (!html.length) return `<div class="empty-inline">未配置存储卷。需要持久化时点击「添加存储卷」，选择已有 PVC 或 hostPath 宿主机目录。</div>`;
  return html.join("");
}

// 平台管理的 ConfigMap / Secret 行编辑：名称 + 可选挂载路径 + 键值对，随 revision 一起生效与回滚。
function managedRowList(spec, kind) {
  const items = kind === "cm" ? spec.config_maps : spec.secrets;
  return (Array.isArray(items) ? items : []).map((item) => ({
    name: (item && item.name) || "",
    mount: (item && item.mount_path) || "",
    entries: Object.entries((item && (kind === "cm" ? item.data : item.string_data)) || {}).map(([key, value]) => ({ key, value })),
  }));
}

function managedRowHtml(kind, appName, row, index) {
  const prefix = kind === "cm" ? "cm" : "sec";
  const removeAction = kind === "cm" ? "wizard-remove-configmap" : "wizard-remove-secret";
  const valueHint = kind === "sec" ? "值；保持 ****** 即沿用已保存值" : "值";
  const pairs = row.entries.map((pair, pairIndex) => `
      <div class="kv-row" data-pair-row>
        <input data-${prefix}-key value="${esc(pair.key)}" placeholder="键，如 APP_ENV" autocomplete="off">
        <input data-${prefix}-value value="${esc(pair.value)}" placeholder="${esc(valueHint)}" autocomplete="off">
        <button class="btn sm danger" type="button" data-action="wizard-remove-${prefix}-pair" data-index="${index}" data-pair="${pairIndex}">移除</button>
      </div>`).join("");
  return `<div class="managed-row" data-${prefix}-row>
    <div class="managed-row-head">
      <label class="field"><span class="label">名称<span class="req-badge">必填</span></span><input data-${prefix}-name value="${esc(row.name)}" placeholder="${esc(row.name || (appName ? `${appName}-config` : "app-config"))}"></label>
      <label class="field">挂载路径（可选）<input data-${prefix}-mount value="${esc(row.mount)}" placeholder="/etc/app"></label>
      <button class="btn sm danger" type="button" data-action="${removeAction}" data-index="${index}">移除</button>
    </div>
    <div class="kv-list">${pairs || `<p class="hint">还没有键值；点击「添加键值」写入内容。</p>`}</div>
    <div class="form-actions"><button class="btn sm" type="button" data-action="wizard-add-${prefix}-pair" data-index="${index}">添加键值</button></div>
  </div>`;
}

function managedRowsHtml(wizard, kind) {
  const spec = wizard.raw || {};
  const rows = managedRowList(spec, kind);
  const extras = kind === "cm" ? wizard.cmPairExtras : wizard.secPairExtras;
  const rowsExtra = Math.max(0, Number(kind === "cm" ? wizard.cmRowsExtra : wizard.secRowsExtra) || 0);
  const appName = (spec.app && spec.app.name) || "";
  const html = rows.map((row, index) => {
    const pairExtra = Math.max(0, Number((extras || {})[index]) || 0);
    const entries = pairExtra > 0
      ? row.entries.concat(Array.from({ length: pairExtra }, () => ({ key: "", value: "" })))
      : row.entries;
    return managedRowHtml(kind, appName, { name: row.name, mount: row.mount, entries }, index);
  });
  // 新增行直接带出可用的默认名称（appName-config / appName-secret），减少手工输入。
  const usedNames = new Set(rows.map((row) => row.name).filter(Boolean));
  const baseName = `${appName || "app"}-${kind === "cm" ? "config" : "secret"}`;
  const nextDefaultName = () => {
    if (!usedNames.has(baseName)) { usedNames.add(baseName); return baseName; }
    let n = 2;
    while (usedNames.has(`${baseName}-${n}`)) n += 1;
    const name = `${baseName}-${n}`;
    usedNames.add(name);
    return name;
  };
  for (let i = 0; i < rowsExtra; i += 1) {
    html.push(managedRowHtml(kind, appName, { name: nextDefaultName(), mount: "", entries: [] }, rows.length + i));
  }
  return html.join("");
}

function configMapRows(wizard) {
  return managedRowsHtml(wizard, "cm");
}

function secretRows(wizard) {
  return managedRowsHtml(wizard, "sec");
}

function wizardStepHealth(wizard) {
  const spec = wizard.raw;
  if (!spec) return `<div class="wz-card"><div class="wz-body"><div class="empty-inline">请先在步骤 1 生成 AppSpec。</div></div></div>`;
  const readiness = (spec.probes && spec.probes.readiness) || {};
  const liveness = (spec.probes && spec.probes.liveness) || {};
  const containerPort = (spec.ports && spec.ports[0] && spec.ports[0].container_port) || "";
  return `<form id="wizard-form" data-form="wizard">
    <div class="form-section">
      <div class="preset-row">
        <span class="preset-label"><span class="spark">✦</span>探针示例</span>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="probe-healthz">Readiness /healthz</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="probe-ready">Readiness /ready</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="probe-root">Readiness /</button>
        <button class="preset-chip" type="button" data-action="wizard-preset" data-preset="liveness-livez">启用 Liveness /livez</button>
      </div>
    </div>
    <div class="form-section">
      <div class="form-section-title">Readiness ${helpPop("就绪探针决定何时把流量切入 Pod。平台固定渲染为 HTTP GET，指向业务健康检查路径（端口默认等于容器端口）；不会执行自定义命令。")}</div>
      <div class="form-grid">
        <label class="field"><span class="label">HTTP 路径<span class="req-badge">必填</span></span><input name="probe_path" value="${esc(readiness.path || "/healthz")}" placeholder="/healthz" required><span class="help">常见取值：/healthz、/ready、/</span></label>
        <label class="field"><span class="label">端口<span class="req-badge">必填</span></span><input name="probe_port" type="number" min="1" max="65535" value="${esc(readiness.port || containerPort || "")}" required><span class="help">一般与容器端口一致${containerPort ? `（当前容器端口 ${esc(String(containerPort))}）` : ""}</span></label>
      </div>
      <details class="advanced">
        <summary>高级：探测时序与阈值</summary>
        <div class="advanced-body">
          <div class="form-grid">
            <label class="field">initialDelaySeconds<input name="probe_initial" type="number" min="0" value="${esc(readiness.initial_delay_seconds || 0)}"></label>
            <label class="field">periodSeconds<input name="probe_period" type="number" min="1" value="${esc(readiness.period_seconds || 10)}"></label>
            <label class="field">timeoutSeconds<input name="probe_timeout" type="number" min="1" value="${esc(readiness.timeout_seconds || 1)}"></label>
            <label class="field">failureThreshold<input name="probe_failure" type="number" min="1" value="${esc(readiness.failure_threshold || 3)}"></label>
          </div>
        </div>
      </details>
    </div>
    <div class="form-section">
      <div class="form-section-title">Liveness ${helpPop("存活探针用于自动重启卡死的进程；路径留空则不启用。多数应用不需要与 Readiness 不同的路径，可用 <code>/livez</code> 或与健康检查相同的路径。")}</div>
      <div class="form-grid">
        <label class="field">HTTP 路径（留空则不启用）<input name="live_path" value="${esc(liveness.path || "")}" placeholder="/livez"><span class="help">不确定可留空；需要自动重启时填 /livez。</span></label>
        <label class="field">端口<input name="live_port" type="number" min="1" max="65535" value="${esc(liveness.port || "")}"><span class="help">留空时沿用容器端口。</span></label>
      </div>
    </div>
  </form>`;
}

function storageSummary(spec) {
  const volumes = Array.isArray(spec.volumes) ? spec.volumes : [];
  const mounts = Array.isArray(spec.volume_mounts) ? spec.volume_mounts : [];
  if (!volumes.length) return "未配置存储卷";
  return volumes.map((volume) => {
    const hostPath = volume.host_path || null;
    const claim = hostPath ? `hostPath ${hostPath.path || "—"}${hostPath.type ? ` (${hostPath.type})` : ""}` : ((volume.persistent_volume_claim && volume.persistent_volume_claim.claim_name) || "—");
    const mount = mounts.find((item) => item && item.name === volume.name) || {};
    const readOnly = (volume.persistent_volume_claim && volume.persistent_volume_claim.read_only) || mount.read_only;
    const sub = mount.sub_path ? `（subPath ${mount.sub_path}）` : "";
    return `${volume.name}: ${claim} → ${mount.mount_path || "—"}${sub}${readOnly ? " · 只读" : ""}`;
  }).join("；");
}

// 平台管理的 ConfigMap / Secret 摘要：名称、键数与挂载路径。
function managedSummary(spec) {
  const configMaps = Array.isArray(spec.config_maps) ? spec.config_maps : [];
  const secrets = Array.isArray(spec.secrets) ? spec.secrets : [];
  if (!configMaps.length && !secrets.length) return "未声明 ConfigMap / Secret";
  const describe = (item, field) => {
    const keys = Object.keys(item[field] || {}).length;
    return `${item.name || "未命名"}（${keys} 项${item.mount_path ? ` → ${item.mount_path}` : ""}）`;
  };
  const parts = [];
  if (configMaps.length) parts.push(`ConfigMap：${configMaps.map((item) => describe(item, "data")).join("、")}`);
  if (secrets.length) parts.push(`Secret：${secrets.map((item) => describe(item, "string_data")).join("、")}`);
  return parts.join("；");
}

function wizardStepConfirm(wizard) {  const spec = wizard.raw;
  if (!spec) return `<div class="empty-inline">请先在步骤 1 生成 AppSpec。</div>`;
  const ports = (spec.ports && spec.ports[0]) || {};
  const ingress = spec.ingress || {};
  const readiness = (spec.probes && spec.probes.readiness) || {};
  const resources = spec.resources || { requests: {}, limits: {} };
  const evidence = wizard.evidence || {};
  const fields = evidence.fields || {};
  const evidenceItems = Object.keys(fields).sort().map((path) => {
    const meta = fields[path];
    const classes = [];
    if (meta.origin === "ai") classes.push("ai");
    if (meta.origin === "cluster") classes.push("cluster");
    if ((meta.confidence || 0) < 0.6) classes.push("low");
    const bits = [path, meta.source || "unknown", `${Math.round((meta.confidence || 0) * 100)}%`, meta.origin || ""];
    if (meta.required) bits.push("必填");
    return `<li class="${classes.join(" ")}">${esc(bits.filter(Boolean).join(" · "))}</li>`;
  }).join("") || `<li class="muted">暂无字段证据</li>`;
  const issues = (wizard.validation && wizard.validation.issues) || [];
  const issueItems = issues.map((issue) => `<li class="${issue.severity === "warning" ? "warning" : "error"}">${esc(issue.field)} · ${esc(issue.code)} · ${esc(issue.message)}</li>`).join("") || `<li class="muted">无校验问题</li>`;
  const status = (wizard.validation && wizard.validation.status) || "";
  const ready = status === "PENDING_CONFIRM" || status === "CONFIRMED";
  const lowFields = Object.keys(fields).filter((path) => (fields[path].confidence || 0) < 0.6 && fields[path].origin === "ai");
  const project = projectOf(wizard.projectId);
  const wizardEnvList = project ? projectEnvironmentsOf(project.id) : [];
  const wizardEnv = wizardEnvList.find((env) => env.name === wizard.environment);
  const target = (state.targets || []).find((item) => item.id === ((wizardEnv && wizardEnv.target_id) || (project && project.target_id)));
  const namespace = (wizard.plan && wizard.plan.namespace) || (target && target.namespace) || "未绑定 target";
  const host = (wizard.plan && wizard.plan.ingress_host) || (ingress.enabled ? ingress.host : "");
  const digest = (spec.image && spec.image.digest) || "—";
  const oneLine = `把 ${truncHtml(digest, 26)}（构建 #<span data-full="${esc(String(wizard.buildId || ""))}">${esc(String(wizard.buildId || "").slice(0, 8))}</span>）部署到 ${esc(namespace)}。${host ? `对外地址 ${esc(host)}，` : ""}首次部署为 revision 1。`;
  return `<div class="stack">
    ${lowFields.length ? `<div class="notice warn low-confidence">${lowFields.length} 个字段置信度较低：${lowFields.slice(0, 4).map((path) => `${esc(path)}（${Math.round((fields[path].confidence || 0) * 100)}%）`).join("、")}。<button class="help-inline-link" type="button" data-action="wizard-accept-recs">使用全部推荐值</button></div>` : ""}
    <div class="wizard-body">
    <div class="one-line-summary">${oneLine}</div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">部署摘要</div><div class="card-sub">确认前请检查镜像 digest、端口与资源</div></div><div class="right">${ready ? `<span class="badge ok">${status === "CONFIRMED" ? "已确认" : "可确认"}</span>` : `<span class="badge warn">${esc(status || "待校验")}</span>`}</div></div>
      <div class="card-body">
        <div class="summary-list">
          <div class="summary-row"><b>应用名</b><span>${esc((spec.app && spec.app.name) || "—")}</span></div>
          <div class="summary-row"><b>镜像 digest</b><span class="mono">${esc((spec.image && spec.image.digest) || "—")}</span></div>
          <div class="summary-row"><b>副本 / 端口</b><span>${esc(spec.replicas || 1)} 副本 · 容器 ${esc(ports.container_port || "—")} → Service ${esc(ports.service_port || "—")}</span></div>
          <div class="summary-row"><b>资源</b><span>requests ${esc(resources.requests.cpu || "—")} / ${esc(resources.requests.memory || "—")} · limits ${esc(resources.limits.cpu || "—")} / ${esc(resources.limits.memory || "—")}</span></div>
          <div class="summary-row"><b>Namespace 配额</b><span>${esc(target ? quotaBrief(target) : "未绑定 target")}</span></div>
          <div class="summary-row"><b>Ingress</b><span>${ingress.enabled ? `${esc(ingress.host || "未填 host")}${esc(ingress.path || "/")} · ${ingress.tls ? "TLS" : "HTTP"}` : "未启用"}</span></div>
          <div class="summary-row"><b>存储</b><span>${esc(storageSummary(spec))}</span></div>
          <div class="summary-row"><b>配置与密钥</b><span>${esc(managedSummary(spec))}</span></div>
          <div class="summary-row"><b>Readiness</b><span>${esc(readiness.path || "—")}:${esc(readiness.port || "—")}</span></div>
        </div>
        ${ready ? "" : notice("warn", "存在阻塞确认的问题，请返回修改字段或查看后端校验信息。")}
      </div>
    </div>

    <div class="grid g2">
      <details class="fold-card" ${issues.length || lowFields.length ? "open" : ""}>
        <summary><span class="card-title">语义校验</span><span class="badge ${issues.length ? "warn" : "ok"}">${issues.length ? `${issues.length} 项待处理` : "通过"}</span><svg class="chev" viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg></summary>
        <div class="fold-body"><ul class="issue-list scroll-panel">${issueItems}</ul></div>
      </details>
      <details class="fold-card" ${lowFields.length ? "open" : ""}>
        <summary><span class="card-title">字段来源与置信度</span><span class="badge muted">${Object.keys(fields).length} 个字段</span><svg class="chev" viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg></summary>
        <div class="fold-body"><p class="hint">灰色规则 / 紫色 AI / 蓝色集群同步 / 橙色低置信度</p><ul class="evidence-list scroll-panel">${evidenceItems}</ul></div>
      </details>
    </div>

    <div id="plan-box">${renderPlanBox(wizard)}</div>
    </div>
  </div>`;
}

function renderPlanBox(wizard) {
  if (!wizard.plan) {
    return `<div class="card"><div class="card-head"><div><div class="card-title">DeployPlan</div><div class="card-sub">确认后生成不可变计划，默认 30 分钟有效</div></div><div class="right"><span class="badge muted">未生成</span></div></div>
      <div class="card-body">${emptyState("尚未生成 DeployPlan", "点击下方「确认并生成 DeployPlan」；字段修改会使 plan 失效。")}</div></div>`;
  }
  const plan = wizard.plan;
  const planState = wizard.planState || {};
  const stateText = planState.usable === false ? (planState.expired ? "已过期" : planState.invalidated ? "已失效" : "不可用") : "可用";
  const tone = planState.usable === false ? "warn" : "ok";
  return `<div class="card">
    <div class="card-head"><div><div class="card-title">DeployPlan 已生成</div><div class="card-sub">修改字段会立即失效；部署前请确认倒计时</div></div><div class="right"><span class="badge ${tone}">${esc(stateText)}</span></div></div>
    <div class="card-body">
      <div class="summary-list">
        <div class="summary-row"><b>plan_hash</b><span class="plan-hash">${esc(plan.plan_hash)}</span></div>
        <div class="summary-row"><b>namespace</b><span>${esc(plan.namespace || "—")}</span></div>
        <div class="summary-row"><b>Ingress host</b><span>${esc(plan.ingress_host || "—")}</span></div>
        <div class="summary-row"><b>过期时间</b><span>${esc(fmtTime(plan.expires_at))} · 剩余 <span id="plan-countdown" class="countdown">—</span></span></div>
      </div>
      <div class="grid g2">
        <details class="advanced"><summary>清单 diff</summary><div class="advanced-body"><pre class="code">${esc(plan.diff || "（无差异）")}</pre></div></details>
        <details class="advanced"><summary>渲染清单</summary><div class="advanced-body"><pre class="log">${esc(plan.manifest || "")}</pre></div></details>
      </div>
    </div>
  </div>`;
}

// ---------- 渲染后：SSE / 轮询 / 倒计时 ----------
function afterRender(route) {
  renderOnboardingBadge();
  if (route.name === "credentialsNew") {
    openCredentialWizard(route.provider || "github");
    history.replaceState(null, "", "#/resources/credentials");
    // 深链背景页与最终地址保持一致：抽屉后面直接渲染资源页，而不是快速开始。
    const next = parseRoute();
    state.route = next;
    setCrumbs(next);
    setActiveNav(next);
    $("#page").innerHTML = renderResources(next);
  }
  if (route.name === "build") openBuildStream(route.id);
  if (route.name === "deployment") {
    const data = state.deployment && state.deployment.id === route.id ? state.deployment.data : null;
    if (data) {
      ensureDeploymentStatus(route.id);
      ensureDeploymentYaml(route.id);
      if (!["SUCCEEDED", "FAILED", "ROLLED_BACK"].includes(data.deployment.status)) {
        scheduleDeploymentPoll(route.id);
      }
    }
  }
  if (route.name === "project" && route.tab === "cluster") {
    const selected = state.projectCluster[route.id];
    if (selected && selected.deploymentId) {
      ensureDeploymentStatus(selected.deploymentId);
      ensureDeploymentYaml(selected.deploymentId);
    }
  }
  if (route.name === "deploy" && state.wizard && state.wizard.plan) startPlanTimer();
  if (route.name === "settings" && route.tab === "platform") {
    startSelfCountdown();
    const active = state.self && state.self.active_upgrade;
    if (active && ["APPROVED", "RUNNING"].includes(active.status)) scheduleSelfPoll();
  }
}

function openBuildStream(id) {
  if (state.events) { state.events.close(); state.events = null; }
  const log = $("#build-log");
  if (!log) return;
  log.textContent = "";
  const source = new EventSource(`/api/v1/builds/${id}/logs`);
  state.events = source;
  source.onmessage = (event) => {
    log.textContent += `${event.data}\n`;
    log.scrollTop = log.scrollHeight;
  };
  source.addEventListener("status", (event) => {
    try {
      const info = JSON.parse(event.data);
      const live = $("#build-live");
      if (live) {
        live.textContent = `${info.status}${info.error_code ? ` · ${info.error_code}` : ""}`;
        live.className = `badge ${statusTone(info.status)}`;
      }
    } catch { /* ignore */ }
  });
  source.addEventListener("done", () => {
    closeBuildStream();
    if (state.route.name !== "build" || state.route.id !== id) return;
    const known = state.buildData && state.buildData.id === id ? state.buildData.data.build.status : "";
    if (!["QUEUED", "BUILDING", "PUSHING"].includes(known)) return;
    toast("构建已结束", "ok");
    loadBuild(id, true).then(() => {
      if (state.route.query && state.route.query.get("from") === "start") {
        setTimeout(() => navigate("#/start"), 900);
        return;
      }
      renderCurrent();
      // 构建成功可能触发自动发布：稍等一次刷新，让站内提醒带上部署链接与结果。
      setTimeout(async () => {
        if (state.route.name !== "build" || state.route.id !== id) return;
        await loadBuild(id, true).catch(() => {});
        if (state.route.name === "build" && state.route.id === id) renderCurrent();
      }, 6000);
    }).catch(() => {});
  });
  source.onerror = () => {
    if (state.events) log.textContent += "[连接中断，自动重连中…]\n";
  };
}

function closeBuildStream() {
  if (state.events) { state.events.close(); state.events = null; }
}

function scheduleDeploymentPoll(id) {
  if (state.depTimer || state.depPolling) return;
  state.depTimer = setTimeout(async () => {
    state.depTimer = null;
    if (state.route.name !== "deployment" || state.route.id !== id) return;
    state.depPolling = true;
    try {
      await loadDeployment(id, true);
      // 部署进行中同步刷新集群实时状态，便于看到副本逐步就绪。
      await loadDeploymentStatus(id, true).catch(() => {});
    } catch (err) {
      toast(err.message, "err");
    } finally {
      state.depPolling = false;
    }
    if (state.route.name === "deployment" && state.route.id === id) renderCurrent();
  }, 2000);
}

function startPlanTimer() {
  if (state.planTimer) clearInterval(state.planTimer);
  const plan = state.wizard && state.wizard.plan;
  const node = $("#plan-countdown");
  if (!plan || !node) return;
  const tick = () => {
    const left = Math.floor((new Date(plan.expires_at).getTime() - Date.now()) / 1000);
    if (left <= 0) {
      node.textContent = "已过期";
      node.classList.add("expired");
      const deploy = $("#deploy-plan-btn");
      if (deploy) deploy.disabled = true;
      clearInterval(state.planTimer);
      state.planTimer = null;
      return;
    }
    node.classList.remove("expired");
    const min = Math.floor(left / 60);
    const sec = left % 60;
    node.textContent = `${min}m ${String(sec).padStart(2, "0")}s`;
  };
  tick();
  state.planTimer = setInterval(tick, 1000);
}

// ---------- 资源 ----------
function renderResources(route) {
  const canCred = can("credential.read");
  const canTarget = can("target.read");
  let tab = route.tab === "targets" ? "targets" : "credentials";
  // 当前 Tab 无权限时切到有权限的 Tab，不渲染 403。
  if (tab === "targets" && !canTarget) {
    if (canCred) {
      navigate("#/resources/credentials");
      return loadingPage();
    }
    return forbiddenPage("target.read");
  }
  if (tab === "credentials" && !canCred) {
    if (canTarget) {
      navigate("#/resources/targets");
      return loadingPage();
    }
    return forbiddenPage("credential.read");
  }
  const tabs = `<div class="tabs">
    ${canCred ? `<a class="tab ${tab === "credentials" ? "active" : ""}" href="#/resources/credentials" ${tab === "credentials" ? 'aria-current="page"' : ""}>凭证与仓库</a>` : ""}
    ${canTarget ? `<a class="tab ${tab === "targets" ? "active" : ""}" href="#/resources/targets" ${tab === "targets" ? 'aria-current="page"' : ""}>K8s 目标</a>` : ""}
  </div>`;
  const canCreateCred = canAny(["credential.create_private", "credential.create_shared"]);
  const head = pageHead("资源", "凭证加密存储；K8s 目标使用 namespace 级最小权限", `
    <button class="btn" type="button" data-action="refresh">刷新</button>
    ${tab === "targets"
      ? (can("target.create") ? `<button class="btn primary" type="button" data-action="target-drawer">接入 Kubernetes 集群</button>` : `<span class="tip" title="${esc(permissionTip("target.create"))}">接入 Kubernetes 集群需要 target.create</span>`)
      : (canCreateCred ? `<button class="btn" type="button" data-action="credential-drawer">其他凭证类型</button><button class="btn primary" type="button" data-action="credential-wizard" data-provider="github">连接代码源</button>` : `<span class="tip" title="${esc(permissionTip("credential.create_private"))}">创建凭证需要 credential.create_private</span>`)}
  `);
  return `${head}${tabs}<div class="stack" data-tab-panel>${tab === "targets" ? renderTargets() : renderCredentials()}</div>`;
}

function renderCredentials() {
  const ls = listState("credentials");
  const query = ls.q.trim().toLowerCase();
  const filtered = state.creds.filter((cred) => {
    if (ls.status && cred.type !== ls.status) return false;
    if (query && ![cred.type, cred.visibility, (cred.allowed_uses || []).join(" "), cred.fingerprint].join(" ").toLowerCase().includes(query)) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(filtered, "credentials");
  const types = [...new Set(state.creds.map((cred) => cred.type))];
  const body = rows.map((cred) => {
    const own = state.user && cred.owner_user_id === state.user.id;
    const privateCred = cred.visibility === "private";
    const revoked = !!cred.revoked_at;
    const canTest = !revoked && (privateCred ? (own && can("credential.test_own")) : can("credential.test_shared"));
    const canDelete = !revoked && (privateCred ? (own && can("credential.delete_own")) : can("credential.delete_shared"));
    const canRotate = !revoked && (privateCred ? (own && can("credential.update_own")) : can("credential.update_shared"));
    const revokedTip = "凭证已撤销，不可再测试/轮换/撤销";
    const rotateTip = revoked ? revokedTip : privateCred ? permissionTip("credential.update_own", "private 仅创建者可轮换") : permissionTip("credential.update_shared", "shared 由具备 shared 权限的角色轮换");
    const deleteTip = revoked ? revokedTip : privateCred ? permissionTip("credential.delete_own", "private 仅创建者可撤销") : permissionTip("credential.delete_shared", "shared 由具备 shared 权限的角色撤销");
    const testableType = ["git", "gitlab"].includes(cred.type);
    const testTip = revoked ? revokedTip : !testableType ? "该类凭证在连接向导或项目校验中测试" : privateCred ? permissionTip("credential.test_own", "private 仅创建者可测试") : permissionTip("credential.test_shared", "shared 由具备 shared 权限的角色测试");
    const uses = cred.usage_count || 0;
    return [
      td(`<span class="cell-title">${esc(credentialProviderLabel(cred))}</span>${revoked ? ` <span class="badge err">已撤销</span>` : ""}<div class="cell-sub mono" data-full="${esc(cred.id)}">${esc(cred.id.slice(0, 8))}</div>`),
      td(esc(privateCred ? "仅本人" : "空间共享") + (privateCred && !own ? `<div class="cell-sub">他人 private（不可操作）</div>` : ""), "col-optional"),
      td(esc((cred.allowed_uses || []).join(", ") || "—") + (uses ? `<div class="cell-sub"><span class="badge ${uses ? "warn" : "muted"}">引用 ${uses} 处</span></div>` : `<div class="cell-sub">未被引用</div>`), "col-optional"),
      td(truncHtml(cred.fingerprint, 22), "col-optional"),
      td(esc(fmtTime(cred.created_at)), "col-optional"),
      td(`<div class="actions">
        <button class="btn sm" type="button" data-action="credential-references" data-id="${cred.id}">引用 ${uses}</button>
        <button class="btn sm" type="button" data-action="test-credential" data-id="${cred.id}" ${(canTest && testableType) ? "" : `disabled title="${esc(testTip)}"`}>测试</button>
        <button class="btn sm" type="button" data-action="rotate-credential" data-id="${cred.id}" ${canRotate ? "" : `disabled title="${esc(rotateTip)}"`}>轮换</button>
        <button class="btn sm danger" type="button" data-action="revoke-credential" data-id="${cred.id}" ${canDelete ? "" : `disabled title="${esc(deleteTip)}"`}>撤销</button>
      </div>`, "right"),
    ];
  });
  const empty = state.creds.length === 0
    ? `${emptyState("还没有任何凭证", "平台需要只读权限读取仓库与 Dockerfile，密钥加密保存、保存后不可回读。", canAny(["credential.create_private", "credential.create_shared"]) ? `<button class="btn primary" type="button" data-action="credential-wizard" data-provider="github">连接代码源</button>` : "")}
      <p class="hint">还没有 target 或项目也可以先跑内置示例。</p>`
    : "";
  return `${state.errors.credentials ? notice("err", esc(state.errors.credentials)) : ""}
    ${notice("info", "private 凭证仅创建者可见、可用、可测试、可撤销；shared 凭证由具备 credential.create_shared/test_shared/delete_shared 的角色管理，member 可在项目与构建中引用，但看不到明文。撤销前会检查 target/项目引用，被引用的凭证需先解除引用或显式强制撤销。")}
    ${empty}
    ${providerCards()}
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">已保存凭证</div><div class="card-sub">共 ${state.creds.length} 个；明文永不返回，只显示指纹</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索类型 / 指纹" value="${esc(current.q)}" data-filter="credentials.q">
          <select class="filter-select" data-filter="credentials.status">
            <option value="">全部类型</option>
            ${types.map((type) => `<option value="${esc(type)}" ${current.status === type ? "selected" : ""}>${esc(type)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="credentials">${current.dense ? "标准" : "紧凑"}</button>
        </div>
      </div>
      <div class="card-body tight">
        ${table([th("类型"), th("可见性", "col-optional"), th("用途", "col-optional"), th("指纹", "col-optional"), th("创建时间", "col-optional"), th("", "right")], body, "暂无已保存凭证；从上方选择代码源开始连接。", current.dense)}
        ${pager("credentials", total, current.page, current.size, filtered.length)}
      </div>
    </div>`;
}

function visibilitySelect() {
  const shared = can("credential.create_shared");
  return `<select name="visibility"><option value="private" selected>仅本人（private）</option><option value="shared" ${shared ? "" : "disabled"}>空间共享（shared，需要 credential.create_shared）</option></select>`;
}

function credentialProviderLabel(cred) {
  if (cred.type === "git") return "GitHub · fine-grained PAT";
  if (cred.type === "gitlab") return "GitLab · Access Token";
  if (cred.type === "ssh") return "SSH · 只读部署密钥";
  if (cred.type === "registry") return "镜像仓库 · registry";
  if (cred.type === "sa_token") return "K8s · ServiceAccount token";
  if (cred.type === "kubeconfig") return "K8s · kubeconfig";
  if (cred.type === "build_secret") return "BuildKit · secret";
  return cred.type;
}

function credentialOptionLabel(cred, isDefault = false) {
  const fp = String(cred.fingerprint || "").replace(/^sha256:/, "").slice(0, 8);
  const provider = cred.type === "registry" ? "registry" : credentialProviderLabel(cred);
  return `${provider} · ${fp}${isDefault ? "（默认）" : ""}`;
}

const CREDENTIAL_PROVIDERS = [
  {
    key: "github",
    title: "GitHub",
    sub: "github.com",
    recommended: true,
    desc: "授权指定仓库的只读内容，最小权限，可随时撤销。",
    scopes: ["Contents: Read"],
    note: "不需要 OAuth；按仓库选择，权限比 classic token 更小。",
  },
  {
    key: "gitlab",
    title: "自建 GitLab",
    sub: "gitlab.example.com",
    desc: "填写你的 GitLab 地址，用 Access Token 只读仓库。",
    scopes: ["read_repository", "read_api（可选）"],
    note: "支持 Project / Group / Personal Token；不需要管理员账号。",
  },
  {
    key: "ssh",
    title: "SSH",
    sub: "git.example.com:22",
    desc: "用平台生成的只读部署密钥访问 Git 仓库。",
    scopes: ["只读 Deploy Key"],
    note: "私钥平台加密保存；公钥只读，不可推送。",
  },
];

function providerCards() {
  return `<div class="provider-grid">
    ${CREDENTIAL_PROVIDERS.map((provider) => `<div class="provider-card ${provider.recommended ? "recommended" : ""}">
      <div class="row between">
        <h4>${esc(provider.title)}${provider.recommended ? ` <span class="badge ai">推荐</span>` : ""}</h4>
        <span class="provider-sub mono">${esc(provider.sub)}</span>
      </div>
      <p>${esc(provider.desc)}</p>
      <div class="demo-facts">${provider.scopes.map((scope) => `<span class="scope-pill">${esc(scope)}</span>`).join("")}</div>
      <div class="provider-sub">${esc(provider.note)}</div>
      <div class="provider-foot">
        <span class="secret-note">密钥只写不回读</span>
        ${canAny(["credential.create_private", "credential.create_shared"]) ? `<button class="btn primary sm" type="button" data-action="credential-wizard" data-provider="${provider.key}">开始连接</button>` : `<span class="tip" title="${esc(permissionTip("credential.create_private"))}">需要创建凭证权限</span>`}
      </div>
    </div>`).join("")}
  </div>`;
}


// ---------- 配额与 LimitRange 展示 ----------
function parseQuantity(raw) {
  const text = String(raw == null ? "" : raw).trim();
  if (!text) return NaN;
  const match = text.match(/^([+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+))(n|u|m|k|K|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei)?$/);
  if (!match) return NaN;
  const n = Number(match[1]);
  const suffix = match[2] || "";
  const decimal = { "": 1, n: 1e-9, u: 1e-6, m: 1e-3, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12, P: 1e15, E: 1e18 };
  const binary = { Ki: 1024, Mi: 1024 ** 2, Gi: 1024 ** 3, Ti: 1024 ** 4, Pi: 1024 ** 5, Ei: 1024 ** 6 };
  if (suffix in binary) return n * binary[suffix];
  if (suffix in decimal) return n * decimal[suffix];
  return NaN;
}

function quotaPercent(used, hard) {
  const u = parseQuantity(used);
  const h = parseQuantity(hard);
  if (!Number.isFinite(u) || !Number.isFinite(h) || h <= 0) return null;
  return Math.max(0, Math.round((u / h) * 1000) / 10);
}

function quotaTone(percent) {
  if (percent == null) return "muted";
  if (percent >= 100) return "err";
  if (percent >= 80) return "warn";
  return "ok";
}

function quotaSnapshotOf(target) {
  let raw = target && target.quota_snapshot;
  if (typeof raw === "string") {
    try { raw = JSON.parse(raw); } catch { raw = null; }
  }
  const out = { items: [], limitRanges: [] };
  if (!raw || typeof raw !== "object") return out;
  if (Array.isArray(raw.items)) {
    out.items = raw.items.filter((item) => item && typeof item === "object").map((item) => ({
      name: item.name || "quota",
      hard: item.hard || {},
      used: item.used || {},
    }));
  } else if (raw.hard && typeof raw.hard === "object") {
    out.items = [{ name: "quota", hard: raw.hard, used: raw.used || {} }];
  } else {
    const hard = {};
    for (const key of ["requests.cpu", "requests.memory", "limits.cpu", "limits.memory", "pods"]) {
      if (raw[key] != null) hard[key] = String(raw[key]);
    }
    if (Object.keys(hard).length) out.items = [{ name: "quota", hard, used: {} }];
  }
  if (Array.isArray(raw.limit_ranges)) out.limitRanges = raw.limit_ranges;
  return out;
}

function quotaSummaryPairs(snapshot, limit = 3) {
  const pairs = [];
  for (const item of snapshot.items) {
    for (const key of Object.keys(item.hard || {}).sort()) {
      const hard = item.hard[key];
      const used = (item.used || {})[key];
      pairs.push({ key, hard, used, percent: quotaPercent(used, hard) });
    }
  }
  const rank = (key) => {
    const order = ["requests.cpu", "requests.memory", "limits.cpu", "limits.memory", "pods"];
    const idx = order.indexOf(key);
    return idx >= 0 ? idx : order.length;
  };
  pairs.sort((a, b) => rank(a.key) - rank(b.key) || a.key.localeCompare(b.key));
  return limit > 0 ? pairs.slice(0, limit) : pairs;
}

function quotaBrief(target) {
  const snapshot = quotaSnapshotOf(target);
  const pairs = quotaSummaryPairs(snapshot);
  if (pairs.length) {
    return pairs.map((pair) => `${pair.key} ${pair.used != null && pair.used !== "" ? `${pair.used}/` : ""}${pair.hard}`).join(" · ");
  }
  if (snapshot.limitRanges.length) return `LimitRange ${snapshot.limitRanges.length} 个（未读取到 ResourceQuota）`;
  return "未读取到配额快照（可执行权限自检）";
}

function quotaMapText(map) {
  const entries = Object.entries(map || {});
  if (!entries.length) return "—";
  return entries.map(([key, value]) => `${key}: ${value}`).join(" · ");
}

function renderTargetQuotaModalBody(target) {
  const snapshot = quotaSnapshotOf(target);
  const quotaRows = [];
  for (const item of snapshot.items) {
    const used = item.used || {};
    const hard = item.hard || {};
    const keys = [...new Set([...Object.keys(hard), ...Object.keys(used)])].sort();
    for (const key of keys) {
      const percent = quotaPercent(used[key], hard[key]);
      quotaRows.push([
        td(esc(item.name)),
        td(`<span class="mono">${esc(key)}</span>`),
        td(esc(used[key] != null && used[key] !== "" ? used[key] : "—"), "mono"),
        td(esc(hard[key] != null ? hard[key] : "—"), "mono"),
        td(percent == null ? `<span class="hint">—</span>` : `<span class="badge ${quotaTone(percent)}">${esc(String(percent))}%</span>`),
      ]);
    }
  }
  const limitRows = [];
  for (const range of snapshot.limitRanges) {
    for (const limit of range.limits || []) {
      limitRows.push([
        td(esc(range.name || "—")),
        td(esc(limit.type || "—")),
        td(esc(quotaMapText(limit.default_request))),
        td(esc(quotaMapText(limit.default))),
        td(esc(quotaMapText(limit.max))),
        td(esc(quotaMapText(limit.min))),
      ]);
    }
  }
  return `<div class="stack">
    <div class="summary-list">
      <div class="summary-row"><b>Target</b><span>${esc(target.name)} · <span class="mono">${esc(target.namespace)}</span></span></div>
      <div class="summary-row"><b>最近自检</b><span>${esc(fmtTime(target.last_probed_at))}</span></div>
    </div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">ResourceQuota 与当前用量</div><div class="card-sub">数据来自最近一次 target 权限自检；部署预检会再次读取实时配额</div></div></div>
      <div class="card-body tight">${table([th("Quota"), th("资源"), th("已用"), th("Hard"), th("使用率")], quotaRows, "未读取到 ResourceQuota（namespace 未配置配额，或凭证缺少 resourcequotas 只读权限）。")}</div>
    </div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">LimitRange</div><div class="card-sub">可选读取；容器未显式设置 requests/limits 时由集群默认注入</div></div></div>
      <div class="card-body tight">${table([th("LimitRange"), th("类型"), th("默认 requests"), th("默认 limits"), th("Max"), th("Min")], limitRows, "未读取到 LimitRange（namespace 未配置，或凭证缺少 limitranges 只读权限）。")}</div>
    </div>
  </div>`;
}

function openTargetQuotaModal(id) {
  const target = (state.targets || []).find((item) => item.id === id);
  if (!target) return;
  openModal(`配额与 LimitRange · ${target.namespace}`, renderTargetQuotaModalBody(target), `<button class="btn primary" type="button" data-action="close-modal">关闭</button>`);
}

// 目标 namespace 级 SA 所需权限（与 internal/kube/probe.go 的 requiredResources 保持一致）。
const TARGET_PERMISSIONS = [
  ["deployments", "apps", "get, list, watch, create, update, patch, delete"],
  ["services", "core", "get, list, watch, create, update, patch, delete"],
  ["ingresses", "networking.k8s.io", "get, list, watch, create, update, patch, delete"],
  ["configmaps", "core", "get, list, watch, create, update, patch, delete"],
  ["secrets", "core", "get, list, watch, create, update, patch, delete"],
  ["persistentvolumeclaims", "core", "get（只读，部署前校验引用的 PVC）"],
  ["resourcequotas / limitranges", "core", "get, list（可选，用于配额校验与展示）"],
];

function renderTargets() {
  const hasEffectiveOverride = state.targets.some((target) => target.effective_api_server && target.effective_api_server !== target.api_server);
  const body = state.targets.map((target) => {
    const quotaBriefText = quotaBrief(target);
    const cred = (state.creds || []).find((item) => item.id === target.credential_id);
    let credCell = `<span class="hint">未加载凭证</span>`;
    if (can("credential.read")) {
      if (!cred) credCell = `<span class="badge err">凭证缺失</span>`;
      else if (cred.revoked_at) credCell = `<span class="badge err">凭证已撤销</span><div class="cell-sub mono">${truncHtml(cred.fingerprint || "", 18, "")}</div>`;
      else credCell = `<span class="badge ok">凭证有效</span><div class="cell-sub mono">${truncHtml(cred.fingerprint || "", 18, "")} · ${esc(credentialProviderLabel(cred))}</div>`;
    } else {
      credCell = `<span class="hint">无 credential.read 权限</span>`;
    }
    const effectiveCell = target.effective_api_server && target.effective_api_server !== target.api_server
      ? `<div class="cell-sub">当前实际连接：<span class="mono">${esc(target.effective_api_server)}</span></div>`
      : "";
    return [
      td(`<span class="cell-title">${esc(target.name)}</span><div class="cell-sub mono" data-full="${esc(target.id)}">${esc(target.id.slice(0, 8))}</div>`),
      td(esc(target.namespace || "—")),
      td(credCell, "col-optional"),
      td(`<span class="hint">${esc(quotaBriefText)}</span>`, "col-optional"),
      td(`<span class="mono">${esc(target.api_server || "—")}</span>${effectiveCell}`, "col-optional"),
      td(badge(target.status)),
      td(esc(fmtTime(target.last_probed_at)), "col-optional"),
      td(`<div class="actions">
        <button class="btn sm" type="button" data-action="target-quota" data-id="${target.id}">配额</button>
        <button class="btn sm" type="button" data-action="probe-target" data-id="${target.id}" ${disabledAttr(can("target.test"), "target.test")}>权限自检</button>
        <button class="btn sm danger" type="button" data-action="delete-target" data-id="${target.id}" ${disabledAttr(can("target.delete"), "target.delete")}>删除</button>
      </div>`, "right"),
    ];
  });
  return `${state.errors.targets ? notice("err", esc(state.errors.targets)) : ""}
    ${state.targets.length === 0 ? emptyState("还没有 K8s 目标", "部署需要至少一个 target；namespace、配额与域名有推荐值，保存后可自检权限。", can("target.create") ? `<button class="btn primary" type="button" data-action="target-drawer" data-preset="demo-node">添加 Kubernetes 目标</button>` : `<span class="tip" title="${esc(permissionTip("target.create"))}">添加 Kubernetes 目标需要 target.create</span>`) : ""}
    ${state.targets.length === 0 ? "" : `<div class="card">
      <div class="card-head">
        <div><div class="card-title">K8s 目标</div><div class="card-sub">只接受 namespace 级 SA token 或 kubeconfig；拒绝 cluster-admin${hasEffectiveOverride ? "；API Server 下方展示当前进程实际连接地址" : ""}</div></div>
        <div class="right"><span class="badge outline">${state.targets.length} 个</span></div>
      </div>
      <div class="card-body tight">${table([th("名称"), th("Namespace"), th("凭证", "col-optional"), th("配额 / LimitRange", "col-optional"), th("API Server", "col-optional"), th("状态"), th("最近自检", "col-optional"), th("", "right")], body, "尚未接入 K8s 目标。")}</div>
    </div>`}
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">目标 SA 所需权限</div><div class="card-sub">限定在 target namespace 的 Role；权限自检会逐项校验，缺失即失败并提示补 Role</div></div>
        <div class="right"><span class="badge outline">含 PVC 只读 get</span></div>
      </div>
      <div class="card-body tight">${table([th("资源"), th("API Group"), th("verbs")], TARGET_PERMISSIONS.map(([resource, group, verbs]) => [
        td(`<span class="mono">${esc(resource)}</span>`),
        td(esc(group)),
        td(`<span class="mono">${esc(verbs)}</span>`),
      ]))}</div>
    </div>`;
}

// ---------- 设置与审计 ----------
function renderSettings(route) {
  const isAdmin = !!(state.user && state.user.is_platform_admin);
  const tab = ["members", "roles", "runners", "cli", "audit", "notifications", "space", "users", "platform", "system"].includes(route.tab) ? route.tab : "members";
  const labels = {};
  if (can("member.read")) labels.members = "成员";
  if (can("role.read")) labels.roles = "角色";
  if (can("runner.read")) labels.runners = "执行器";
  labels.cli = "CLI 接入";
  if (can("audit.read")) labels.audit = "审计";
  if (can("notification.read")) labels.notifications = "通知";
  if (can("space.read")) labels.space = "空间设置";
  if (isAdmin) {
    labels.users = "用户";
    labels.system = "系统配置";
    labels.platform = "平台升级";
  }
  const tabs = `<div class="tabs">${Object.entries(labels).map(([key, label]) => `<a class="tab ${tab === key ? "active" : ""}" href="#/settings/${key}" ${tab === key ? 'aria-current="page"' : ""}>${label}</a>`).join("")}</div>`;
  const head = pageHead("设置与审计", "团队、执行器与平台级配置", `<button class="btn" type="button" data-action="refresh">刷新</button>`);
  let body = "";
  if (tab === "system") {
    body = isAdmin ? renderSystemSettings() : renderSystemSettingsForbidden();
  } else if (tab === "users") {
    body = isAdmin ? renderAdminUsers() : forbiddenPage("__platform_admin__");
  } else if (tab === "platform") {
    body = isAdmin ? renderPlatform() : renderPlatformForbidden();
  } else if (tab === "members") body = renderMembers();
  else if (tab === "roles") body = renderRoles();
  else if (tab === "runners") body = renderRunners();
  else if (tab === "cli") body = renderCliAccess();
  else if (tab === "audit") body = renderAudit();
  else if (tab === "notifications") body = renderNotifications();
  else body = renderSpaceSettings();
  return `${head}${tabs}<div class="stack" data-tab-panel>${body}</div>`;
}

// ---------- 通知订阅 ----------
const NOTIFY_KIND_LABELS = { feishu: "飞书群", dingtalk: "钉钉群", email: "邮件" };
const NOTIFY_EVENT_LABELS = {
  "build.succeeded": "构建成功",
  "build.failed": "构建失败",
  "deploy.succeeded": "发布成功",
  "deploy.failed": "发布失败",
  "approval.requested": "审批待处理",
  "approval.reminded": "审批催办",
  "approval.approved": "审批通过",
  "approval.rejected": "审批拒绝",
  "approval.expired": "审批过期",
  "preview.expiring": "预览即将到期",
};

function notifyKindLabel(kind) {
  return NOTIFY_KIND_LABELS[kind] || kind;
}

async function loadNotifications() {
  const data = await api(`/spaces/${state.space.id}/notifications`);
  state.notifications = {
    items: data.items || [],
    supported: data.supported || [],
    kinds: data.kinds || [],
    canManage: !!data.can_manage,
  };
}

async function loadProjectNotifications(projectId) {
  const data = await api(`/spaces/${state.space.id}/notifications?project_id=${encodeURIComponent(projectId)}`);
  state.projectNotifications = { projectId, items: data.items || [], canManage: !!data.can_manage };
}

function envAdd(projectId) {
  syncEnvironmentDraft(projectId);
  const entry = state.projectEnvironments[projectId];
  if (!entry) return;
  entry.draft = entry.draft || [];
  entry.draft.push({
    name: "", target_id: (state.targets[0] && state.targets[0].id) || "",
    auto_promote: false, approval_required: false, approval_count: 1, approval_ttl_minutes: 1440,
  });
  renderCurrent();
}

function envRemove(projectId, index) {
  syncEnvironmentDraft(projectId);
  const entry = state.projectEnvironments[projectId];
  if (!entry || !entry.draft) return;
  entry.draft.splice(index, 1);
  renderCurrent();
}

function envMove(projectId, index, delta) {
  syncEnvironmentDraft(projectId);
  const entry = state.projectEnvironments[projectId];
  if (!entry || !entry.draft) return;
  const next = index + delta;
  if (next < 0 || next >= entry.draft.length) return;
  const [item] = entry.draft.splice(index, 1);
  entry.draft.splice(next, 0, item);
  renderCurrent();
}

async function loadProjectWebhook(projectId, force = false) {
  const cached = state.projectWebhooks[projectId];
  if (!force && cached && Date.now() - (cached._loadedAt || 0) < 8000) return cached;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/webhook`);
  const info = { ...(data.webhook || {}), _loadedAt: Date.now() };
  state.projectWebhooks[projectId] = info;
  return info;
}

async function submitProjectWebhook(form) {
  const projectId = form.dataset.project;
  const refs = field(form, "refs").value
    .split(/[,，\s]+/)
    .map((item) => item.trim())
    .filter(Boolean);
  const enabled = field(form, "enabled").checked;
  const previewEnabled = field(form, "preview_enabled").checked;
  const previewTTL = Number(field(form, "preview_ttl_minutes").value) || 1440;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/webhook`, {
    method: "PUT",
    body: {
      enabled, refs, preview_enabled: previewEnabled, preview_ttl_minutes: previewTTL,
      preview_env: field(form, "preview_env").value,
      preview_replicas: Number(field(form, "preview_replicas").value) || 0,
      preview_cpu_request: field(form, "preview_cpu_request").value.trim(),
      preview_cpu_limit: field(form, "preview_cpu_limit").value.trim(),
      preview_memory_request: field(form, "preview_memory_request").value.trim(),
      preview_memory_limit: field(form, "preview_memory_limit").value.trim(),
      pr_gate_enabled: field(form, "pr_gate_enabled").checked,
      pr_gate_required_approvals: Number(field(form, "pr_gate_required_approvals").value) || 0,
    },
  });
  if (data.project) {
    const idx = state.projects.findIndex((item) => item.id === projectId);
    if (idx >= 0) state.projects[idx] = data.project;
    if (state.details[projectId] && state.details[projectId].data) state.details[projectId].data.project = data.project;
  }
  state.projectWebhooks[projectId] = { ...(data.webhook || {}), _loadedAt: Date.now() };
  if (data.secret) state.webhookSecret = { projectId, secret: data.secret };
  toast(data.secret ? "Webhook 已启用并生成密钥，请立即复制保存" : "Webhook 设置已保存", "ok");
  renderCurrent();
}

function confirmRotateWebhook(projectId) {
  const info = state.projectWebhooks[projectId];
  if (info && info.secret_configured) {
    openModal("轮换 Webhook 密钥", "<p>轮换后旧密钥立即失效，需要同步更新 GitHub / GitLab 上的 Webhook Secret。确定继续？</p>", `
      <button class="btn" type="button" data-action="close-modal">取消</button>
      <button class="btn primary" type="button" data-action="do-webhook-rotate" data-project="${esc(projectId)}">确认轮换</button>`);
    return;
  }
  rotateProjectWebhook(projectId, null).catch((err) => showApiError(err));
}

async function rotateProjectWebhook(projectId, button) {
  if (button) setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/webhook/rotate`, { method: "POST", body: {} });
    state.projectWebhooks[projectId] = { ...(data.webhook || {}), _loadedAt: Date.now() };
    state.webhookSecret = { projectId, secret: data.secret };
    closeModal();
    toast("Webhook 密钥已生成并启用，请立即复制保存", "ok");
    renderCurrent();
  } finally {
    if (button) setBusy(button, false);
  }
}

function confirmDeleteWebhook(projectId) {
  openModal("停用并清除 Webhook 密钥", "<p>停用后公开回调入口立即返回 404，旧密钥与签名失效。已产生的构建记录不会删除。</p>", `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-webhook-delete" data-project="${esc(projectId)}">确认停用并清除</button>`);
}

async function deleteProjectWebhook(projectId) {
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/webhook`, { method: "DELETE", body: {} });
  state.projectWebhooks[projectId] = { ...(data.webhook || {}), _loadedAt: Date.now() };
  if (state.webhookSecret && state.webhookSecret.projectId === projectId) state.webhookSecret = null;
  closeModal();
  toast("Webhook 已停用并清除密钥", "ok");
  renderCurrent();
}

async function copyText(text, label) {
  if (!text) return;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
    } else {
      const input = document.createElement("textarea");
      input.value = text;
      input.className = "clipboard-helper";
      document.body.append(input);
      input.select();
      const ok = document.execCommand("copy");
      input.remove();
      if (!ok) throw new Error("copy failed");
    }
    toast(`${label}已复制`, "ok");
  } catch {
    toast("复制失败，请手动选择文本复制", "err");
  }
}

function notifyEventBadges(events) {
  return (events || []).map((event) => `<span class="badge outline">${esc(NOTIFY_EVENT_LABELS[event] || event)}</span>`).join(" ");
}

function notifyStatusBadge(channel) {
  if (!channel.enabled) return `<span class="badge muted">已停用</span>`;
  if (channel.last_status === "SUCCESS") return `<span class="badge ok" title="${esc(fmtTime(channel.last_sent_at))}">发送正常</span>`;
  if (channel.last_status === "FAILED") return `<span class="badge err" title="${esc(channel.last_error || "发送失败")}">发送失败</span>`;
  return `<span class="badge muted">未发送</span>`;
}

function notifyTargetText(channel) {
  if (channel.kind === "email") return channel.target;
  try {
    return new URL(channel.target).host;
  } catch {
    return channel.target;
  }
}

function notifyChannelRows(channels, opts = {}) {
  const manage = can("notification.manage");
  return channels.map((channel) => [
    td(`<span class="cell-title">${esc(channel.name || notifyKindLabel(channel.kind))}</span><div class="cell-sub">${esc(notifyKindLabel(channel.kind))}${opts.showProject && channel.project_id ? " · 项目级" : " · 空间级"}</div>`),
    td(`<span class="mono">${esc(notifyTargetText(channel))}</span>${channel.has_secret ? ` <span class="badge outline">加签</span>` : ""}`),
    td(notifyEventBadges(channel.events)),
    td(notifyStatusBadge(channel)),
    td(`<div class="actions">
      <button class="btn sm" type="button" data-action="notify-test" data-id="${channel.id}" ${manage ? "" : `disabled title="${esc(permissionTip("notification.manage"))}"`}>测试发送</button>
      ${manage ? `<button class="btn sm" type="button" data-action="notify-edit" data-id="${channel.id}" data-project="${opts.projectId || ""}">编辑</button>
      <button class="btn sm danger" type="button" data-action="notify-delete" data-id="${channel.id}" data-project="${opts.projectId || ""}">删除</button>` : ""}
    </div>`, "right"),
  ]);
}

const NOTIFY_TABLE_HEADS = [th("渠道"), th("目标"), th("订阅事件"), th("最近发送"), th("", "right")];

function renderNotifications() {
  const data = state.notifications;
  if (!data) return loadingPage();
  const manage = can("notification.manage");
  const create = manage
    ? `<button class="btn primary" type="button" data-action="notify-create">新建渠道</button>`
    : `<span class="tip" title="${esc(permissionTip("notification.manage"))}">新建渠道需要 notification.manage</span>`;
  return `<div class="stack">
    <div class="card">
      <div class="card-head"><div><div class="card-title">通知渠道</div><div class="card-sub">飞书群 / 钉钉群 webhook 与 SMTP 邮件；构建、发布与环境审批事件可分别订阅，事件发生时异步推送</div></div><div class="right">${create}</div></div>
      <div class="card-body tight">${table(NOTIFY_TABLE_HEADS, notifyChannelRows(data.items), "还没有空间级通知渠道。")}</div>
      <div class="card-body">${notice("info", "空间级渠道接收全部项目的事件；项目级渠道在项目设置里配置，只接收该项目的事件。飞书 / 钉钉支持加签；邮件需要平台管理员在系统配置里启用 SMTP。")}</div>
    </div>
  </div>`;
}

function openNotificationDrawer(channel = null, projectId = "") {
  const edit = !!channel;
  const kind = channel ? channel.kind : "feishu";
  const kinds = (state.notifications && state.notifications.kinds) || ["feishu", "dingtalk", "email"];
  const kindOptions = kinds.map((item) => `<option value="${item}" ${item === kind ? "selected" : ""}>${esc(notifyKindLabel(item))}</option>`).join("");
  const events = (channel && channel.events) || ["build.failed", "deploy.failed", "approval.requested", "approval.expired"];
  const eventBoxes = Object.entries(NOTIFY_EVENT_LABELS).map(([event, label]) => `
    <label class="check-field"><input type="checkbox" name="event" value="${event}" ${events.includes(event) ? "checked" : ""}><span>${esc(label)}</span></label>`).join("");
  const project = projectId ? projectOf(projectId) : null;
  const targetLabel = kind === "email" ? "收件人邮箱（逗号分隔）" : "webhook 地址";
  const secretRow = `
    <label class="field notify-secret-block"${kind === "email" ? " hidden" : ""}><span>加签密钥（可选）</span><input name="secret" type="password" autocomplete="new-password" placeholder="${channel && channel.has_secret ? "已设置；留空表示保持不变" : "未设置"}"><span class="hint">飞书 / 钉钉群开启「加签」时填写；只写不读。</span></label>`;
  openDrawer(edit ? "编辑通知渠道" : "新建通知渠道", edit ? "修改渠道与订阅事件" : "构建、发布与环境审批事件分别订阅", `
    <form id="drawer-form" data-form="notification" data-channel="${edit ? channel.id : ""}" data-project="${esc(projectId)}" class="stack-form">
      ${project ? `<div class="notice info">项目级渠道：只接收项目「${esc(project.name)}」的事件。</div>` : ""}
      <div class="form-section">
        <div class="form-section-title">渠道</div>
        <div class="form-grid">
          <label class="field">类型<select name="kind" data-notify-kind>${kindOptions}</select></label>
          <label class="field"><span class="label">名称<span class="req-badge">必填</span></span><input name="name" value="${esc((channel && channel.name) || "")}" placeholder="${esc(notifyKindLabel(kind) + " 通知")}"></label>
        </div>
        <div class="form-grid" style="margin-top:12px">
          <label class="field"><span class="label"><span data-notify-target-label>${esc(targetLabel)}</span><span class="req-badge">必填</span></span><input name="target" value="${esc((channel && channel.target) || "")}" placeholder="${kind === "email" ? "a@example.com, b@example.com" : "https://open.feishu.cn/open-apis/bot/v2/hook/xxx"}"><span class="field-error"></span></label>
          ${secretRow}
        </div>
      </div>
      <div class="form-section">
        <div class="form-section-title">订阅事件</div>
        <div class="form-grid">${eventBoxes}</div>
        <span class="field-error" id="notify-events-error"></span>
      </div>
      <div class="form-section">
        <div class="form-section-title">状态</div>
        <label class="check-field"><input type="checkbox" name="enabled" ${!channel || channel.enabled ? "checked" : ""}><span>启用渠道</span></label>
      </div>
    </form>`, `
    <button class="btn" type="button" data-action="close-drawer">取消</button>
    <button class="btn primary" type="submit" form="drawer-form">${edit ? "保存修改" : "创建渠道"}</button>`);
  const form = $("#drawer-form");
  if (form) syncNotifyKindFields(form);
}

// 按渠道类型切换目标字段与加签输入。
function syncNotifyKindFields(form) {
  const kind = form.kind.value;
  const target = field(form, "target");
  if (target) {
    const labelNode = form.querySelector("[data-notify-target-label]");
    if (labelNode) labelNode.textContent = kind === "email" ? "收件人邮箱（逗号分隔）" : "webhook 地址";
    target.placeholder = kind === "email" ? "a@example.com, b@example.com" : "https://open.feishu.cn/open-apis/bot/v2/hook/xxx";
  }
  const secretBlock = form.querySelector(".notify-secret-block");
  if (secretBlock) secretBlock.hidden = kind === "email";
}

async function submitNotification(form) {
  const events = Array.from(form.querySelectorAll('input[name="event"]:checked')).map((node) => node.value);
  const kind = form.kind.value;
  const target = field(form, "target").value.trim();
  clearFieldErrors(form);
  let bad = false;
  if (!target) {
    setFieldError(field(form, "target"), kind === "email" ? "收件人邮箱不能为空" : "webhook 地址不能为空");
    bad = true;
  } else if (kind === "email" && !/^[^@\s,;]+@[^@\s,;]+\.[^@\s,;]+(\s*[,;]\s*[^@\s,;]+@[^@\s,;]+\.[^@\s,;]+)*$/.test(target)) {
    setFieldError(field(form, "target"), "邮箱格式不正确；多个收件人用逗号分隔");
    bad = true;
  } else if (kind !== "email" && !/^https?:\/\//.test(target)) {
    setFieldError(field(form, "target"), "webhook 地址必须是 http 或 https");
    bad = true;
  }
  if (!events.length) {
    const slot = $("#notify-events-error");
    if (slot) slot.textContent = "至少订阅一个事件";
    bad = true;
  }
  if (bad) throw new Error("请先修正表单错误");
  const body = {
    kind,
    name: field(form, "name").value.trim(),
    target,
    events,
    enabled: field(form, "enabled").checked,
  };
  const secret = field(form, "secret") ? field(form, "secret").value : "";
  if (secret) body.secret = secret;
  const channelId = form.dataset.channel || "";
  const projectId = form.dataset.project || "";
  if (projectId) body.project_id = projectId;
  if (channelId) {
    await api(`/spaces/${state.space.id}/notifications/${channelId}`, { method: "PATCH", body });
  } else {
    await api(`/spaces/${state.space.id}/notifications`, { method: "POST", body });
  }
  closeDrawer();
  toast(channelId ? "通知渠道已更新" : "通知渠道已创建", "ok");
  await Promise.all([
    can("notification.read") ? loadNotifications().catch(() => {}) : Promise.resolve(),
    projectId ? loadProjectNotifications(projectId).catch(() => {}) : Promise.resolve(),
  ]);
  renderCurrent();
}

async function testNotificationChannel(id, button) {
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/notifications/${id}/test`, { method: "POST", body: {} });
    toast("测试通知已发送，请到群里 / 邮箱确认", "ok");
    const route = state.route;
    await Promise.all([
      loadNotifications().catch(() => {}),
      route.name === "project" && route.id ? loadProjectNotifications(route.id).catch(() => {}) : Promise.resolve(),
    ]);
    renderCurrent();
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

function confirmDeleteNotification(id) {
  openModal("删除通知渠道", `<p>删除后该渠道立即停止接收构建与发布通知，操作不可撤销。</p>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-notify-delete" data-id="${id}">确认删除</button>`);
}

async function deleteNotification(id) {
  await api(`/spaces/${state.space.id}/notifications/${id}`, { method: "DELETE" });
  closeModal();
  toast("通知渠道已删除", "ok");
  const route = state.route;
  await Promise.all([
    loadNotifications().catch(() => {}),
    route.name === "project" && route.id ? loadProjectNotifications(route.id).catch(() => {}) : Promise.resolve(),
  ]);
  renderCurrent();
}

function findNotificationChannel(id) {
  const spaceChannels = (state.notifications && state.notifications.items) || [];
  const projectChannels = (state.projectNotifications && state.projectNotifications.items) || [];
  return spaceChannels.find((channel) => channel.id === id) || projectChannels.find((channel) => channel.id === id) || null;
}

function inviteStatusBadge(status) {
  const tone = { pending: "info", accepted: "ok", expired: "warn", revoked: "muted" }[status] || "muted";
  const label = { pending: "待接受", accepted: "已接受", expired: "已过期", revoked: "已撤销" }[status] || status;
  return `<span class="badge ${tone}">${esc(label)}</span>`;
}

function renderRoles() {
  const manage = can("role.manage");
  const rows = state.roles.map((role) => {
    const perms = (role.permissions || []).length;
    const actions = `<div class="actions">
      <button class="btn sm" type="button" data-action="role-view" data-id="${esc(role.id)}">查看</button>
      ${role.is_system ? `<span class="badge outline">系统只读</span>` : `
        <button class="btn sm" type="button" data-action="role-edit" data-id="${esc(role.id)}" ${disabledAttr(manage, "role.manage")}>编辑</button>
        <button class="btn sm danger" type="button" data-action="role-delete" data-id="${esc(role.id)}" ${disabledAttr(manage, "role.manage")}>删除</button>`}
    </div>`;
    return [
      td(`<span class="cell-title">${esc(role.name)}</span><div class="cell-sub">${esc(role.description || "—")}</div>`),
      td(`<span class="badge ${role.is_system ? "ai" : "outline"}">${role.is_system ? "系统角色" : "自定义"}</span>`),
      td(`${perms} 项`, "mono"),
      td(actions, "right"),
    ];
  });
  const create = manage
    ? `<button class="btn primary" type="button" data-action="role-create">新建角色</button>`
    : `<span class="tip" title="${esc(permissionTip("role.manage"))}">新建角色需要 role.manage</span>`;
  return `<div class="stack">
    <div class="card">
      <div class="card-head"><div><div class="card-title">角色与权限</div><div class="card-sub">系统角色只读；自定义角色不能授予 role.manage、空间转让或删除权限</div></div><div class="right">${create}</div></div>
      <div class="card-body tight">${table([th("角色"), th("类型"), th("权限数"), th("", "right")], rows, "暂无角色数据。")}</div>
      <div class="card-body">${notice("info", "前端隐藏/禁用只是体验层；服务端按 permissions 独立校验并返回 403。owner 角色始终拥有全部权限。")}</div>
    </div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">系统角色默认矩阵</div><div class="card-sub">owner / admin / member / viewer</div></div></div>
      <div class="card-body tight"><div class="table-wrap"><table class="table dense"><thead><tr><th scope="col">操作</th><th scope="col">owner</th><th scope="col">admin</th><th scope="col">member</th><th scope="col">viewer</th></tr></thead><tbody>
        ${[["查看空间/项目/构建/部署", "✓", "✓", "✓", "✓"], ["查看成员/角色", "✓", "✓", "✓", "✓"], ["创建项目、构建、部署、回滚", "✓", "✓", "✓", "—"], ["创建 private 凭证并测试/撤销", "✓", "✓", "✓", "—"], ["创建/测试/撤销 shared 凭证", "✓", "✓", "—", "—"], ["创建/删除 target、权限自检", "✓", "✓", "自检", "—"], ["邀请/移除成员、改角色", "✓", "—", "—", "—"], ["创建/编辑/删除自定义角色", "✓", "—", "—", "—"], ["空间转让/删除、查看审计", "✓", "审计", "—", "审计"], ["平台系统配置/升级", "平台管理员", "平台管理员", "平台管理员", "平台管理员"]].map((r) => `<tr>${r.map((c, i) => i === 0 ? `<td>${esc(c)}</td>` : `<td>${esc(c)}</td>`).join("")}</tr>`).join("")}
      </tbody></table></div></div>
    </div>
  </div>`;
}

function openRoleModal(role, readOnly = false) {
  const editing = Boolean(role);
  const disabled = readOnly || !can("role.manage") || Boolean(role && role.is_system);
  openModal(editing ? `角色 ${role.name}${disabled ? "（只读）" : ""}` : "新建角色", `
    <form id="role-form" data-form="role" data-id="${esc(role ? role.id : "")}" class="stack-form">
      <label class="field">名称<input name="name" value="${esc(role ? role.name : "")}" placeholder="developer" ${disabled ? "disabled" : ""} required></label>
      <label class="field">描述<input name="description" value="${esc(role ? role.description : "")}" placeholder="开发者：项目/构建/部署" ${disabled ? "disabled" : ""}></label>
      <div class="perm-grid">${permissionGroupHTML(role ? role.permissions : [], disabled)}</div>
      <p class="hint">role.manage、space.transfer、space.delete 只属于 owner 系统角色，不能写入自定义角色；自定义角色也不能包含自己不具备的权限。</p>
    </form>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="submit" form="role-form" ${disabled ? "disabled" : ""}>保存</button>`);
}

async function submitRole(form) {
  const permissions = [...form.querySelectorAll('input[name="permissions"]:checked')].map((input) => input.value);
  const body = { name: form.name.value.trim(), description: form.description.value.trim(), permissions };
  const id = form.dataset.id;
  await api(`/spaces/${state.space.id}/roles${id ? `/${id}` : ""}`, { method: id ? "PATCH" : "POST", body });
  closeModal();
  await refreshSpaceData();
  toast(id ? "角色已更新" : "角色已创建", "ok");
}

async function deleteRole(id) {
  const role = state.roles.find((r) => r.id === id);
  if (!role) return;
  if (!confirm(`确认删除角色「${role.name}」？已分配给成员的角色会被拒绝删除。`)) return;
  await api(`/spaces/${state.space.id}/roles/${id}`, { method: "DELETE" });
  await refreshSpaceData();
  toast("角色已删除", "ok");
}

function roleNameByID(id, fallback = "") {
  const role = state.roles.find((item) => item.id === id);
  return role ? role.name : fallback;
}

function renderMembers() {
  const canInvite = can("member.invite");
  const canUpdate = can("member.update");
  const canRemove = can("member.remove");
  const rows = state.members.map((member) => {
    const isOwnerMember = member.role === "owner";
    const roleControl = isOwnerMember
      ? `<span class="badge ai">owner</span>`
      : canUpdate && state.roles.length
        ? `<select class="filter-select" data-member-role data-id="${esc(member.user_id)}" title="修改成员角色">${roleOptions(member.role_id)}</select>`
        : `<span class="badge outline" title="${esc(permissionTip("member.update"))}">${esc(member.role)}</span>`;
    const remove = isOwnerMember ? "" : `<button class="btn sm danger" type="button" data-action="member-remove" data-id="${esc(member.user_id)}" ${disabledAttr(canRemove, "member.remove")}>移除</button>`;
    return [
      td(`<span class="cell-title">${esc(member.display_name || member.email)}</span><div class="cell-sub">${esc(member.email)}</div>`),
      td(roleControl),
      td(`<div class="actions">${remove}</div>`, "right"),
      td(esc(fmtTime(member.created_at)), "col-optional"),
    ];
  });
  const inviteRows = state.invitations.map((invite) => {
    const actionable = invite.status === "pending" || invite.status === "expired";
    return [
      td(`<span class="cell-title">${esc(invite.email)}</span><div class="cell-sub">邀请人 ${esc(invite.invited_by_name || "—")}</div>`),
      td(`<span class="badge outline">${esc(roleNameByID(invite.role_id, invite.role))}</span>`),
      td(inviteStatusBadge(invite.status)),
      td(esc(fmtTime(invite.expires_at)), "col-optional"),
      td(esc(fmtTime(invite.last_sent_at)), "col-optional"),
      td(`<div class="actions">${actionable ? `<button class="btn sm" type="button" data-action="resend-invite" data-id="${invite.id}" ${disabledAttr(canInvite, "member.invite")}>重发</button><button class="btn sm danger" type="button" data-action="revoke-invite" data-id="${invite.id}" ${disabledAttr(canInvite, "member.invite")}>撤销</button>` : `<span class="hint">—</span>`}</div>`, "right"),
    ];
  });
  const headAction = canInvite
    ? `<button class="btn primary" type="button" data-action="member-drawer">邀请/添加成员</button>`
    : `<span class="tip" title="${esc(permissionTip("member.invite"))}">邀请需要 member.invite</span>`;
  const invites = can("member.read") ? `<div class="card">
      <div class="card-head">
        <div><div class="card-title">成员邀请</div><div class="card-sub">有效期 72 小时，单次使用；链接只在创建或重发时显示一次</div></div>
        <div class="right"><span class="badge outline">${state.invitations.length} 条</span></div>
      </div>
      <div class="card-body tight">
        ${state.errors.invitations ? notice("warn", "邀请列表加载失败：" + esc(state.errors.invitations)) : ""}
        ${table([th("邮箱"), th("角色"), th("状态"), th("过期时间", "col-optional"), th("最近发送", "col-optional"), th("", "right")], inviteRows, "暂无邀请记录。未注册邮箱会在这里生成待接受邀请。")}
      </div>
      <div class="card-body"><p class="hint">未配置 SMTP 时不会发信，请复制邀请链接通过安全渠道发送；被邀请人必须使用同一邮箱登录或注册。</p></div>
    </div>` : "";
  return `<div class="stack">
    <div class="card">
      <div class="card-head"><div><div class="card-title">成员</div><div class="card-sub">共 ${state.members.length} 人；owner 唯一且不可移除</div></div><div class="right">${headAction}</div></div>
      <div class="card-body tight">${table([th("成员"), th("角色"), th("", "right"), th("加入时间", "col-optional")], rows, "暂无成员信息。")}</div>
      ${canInvite ? "" : `<div class="card-body">${notice("warn", "当前角色没有成员管理权限；可联系空间 owner 分配含 member.invite / member.update / member.remove 的角色。")}</div>`}
    </div>
    ${invites}
  </div>`;
}

async function updateMemberRole(userID, roleID) {
  await api(`/spaces/${state.space.id}/members/${userID}`, { method: "PATCH", body: { role_id: roleID } });
  await refreshSpaceData();
  toast("成员角色已更新", "ok");
}

async function removeMember(userID) {
  const member = state.members.find((m) => m.user_id === userID);
  if (!member) return;
  if (!confirm(`确认移除 ${member.display_name || member.email}？`)) return;
  await api(`/spaces/${state.space.id}/members/${userID}`, { method: "DELETE" });
  await refreshSpaceData();
  toast("成员已移除", "ok");
}

async function loadRunners() {
  const data = await api(`/spaces/${state.space.id}/runners`);
  state.runners = {
    items: data.items || [],
    online: data.online || 0,
    total: data.total || 0,
    offlineAfterSeconds: data.offline_after_seconds || 30,
    serverTime: data.server_time || null,
  };
}

async function toggleRunnerDraining(button) {
  const runnerId = button.dataset.id;
  const draining = button.dataset.draining !== "1";
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/runners/${encodeURIComponent(runnerId)}`, {
      method: "PATCH",
      body: { draining },
    });
    toast(draining ? "已排空：该 Runner 不再领取新构建，当前构建继续完成" : "已恢复该 Runner 领取新构建", "ok");
    await loadRunners();
    renderCurrent();
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

function runnerTokenBadge(runner) {
  if (runner.has_token) {
    const used = runner.token_last_used_at ? `<div class="cell-sub">最近使用 ${esc(fmtTime(runner.token_last_used_at))}</div>` : `<div class="cell-sub">尚未使用</div>`;
    return `<span class="badge ok">独立 Token</span><div class="cell-sub"><span class="mono">${esc(runner.token_prefix || "")}…</span></div>${used}`;
  }
  if (runner.token_revoked_at) {
    return `<span class="badge muted">已吊销</span><div class="cell-sub">${esc(fmtTime(runner.token_revoked_at))}</div>`;
  }
  return `<span class="hint">共享 Token / 未签发</span>`;
}

function renderRunners() {
  const data = state.runners;
  const onlineCount = data ? data.online : 0;
  const totalCount = data ? data.total : 0;
  if (!data) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">执行器</div><div class="card-sub">Runner 注册、心跳、排空与独立 Token</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">执行器状态暂未加载或不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const manage = can("runner.manage");
  const platformAdmin = !!(state.user && state.user.is_platform_admin);
  const offline = data.offlineAfterSeconds || 30;
  const rows = data.items.map((runner) => {
    let tokenActions = "";
    if (platformAdmin) {
      tokenActions = runner.has_token
        ? `<button class="btn sm" type="button" data-action="runner-token-rotate" data-id="${esc(runner.id)}">轮换 Token</button>
           <button class="btn sm danger" type="button" data-action="runner-token-revoke" data-id="${esc(runner.id)}">吊销 Token</button>`
        : `<button class="btn sm" type="button" data-action="runner-token-issue" data-id="${esc(runner.id)}">签发 Token</button>`;
    }
    return [
      td(`${badge(runner.status || "OFFLINE")} ${runner.draining ? `<span class="badge warn">排空中</span>` : ""}`),
      td(`<span class="mono">${esc(runner.id)}</span>`),
      td(runnerTokenBadge(runner), "col-optional"),
      td(esc(runner.version || "—"), "col-optional"),
      td(esc(runner.hostname || "—"), "col-optional"),
      td(esc(fmtTime(runner.last_seen_at)), "col-optional"),
      td(runner.active_build_id ? `<a href="#/builds/${esc(runner.active_build_id)}" data-full="${esc(runner.active_build_id)}">${esc(String(runner.active_build_id).slice(0, 8))}</a>` : "—", "col-optional"),
      td(`<div class="actions">${tokenActions}<button class="btn sm" type="button" data-action="runner-drain-toggle" data-id="${esc(runner.id)}" data-draining="${runner.draining ? "1" : "0"}" ${disabledAttr(manage, "runner.manage")}>${runner.draining ? "恢复领取" : "排空"}</button></div>`, "right"),
    ];
  });
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">执行器</div><div class="card-sub">Runner 每次轮询领取任务或构建心跳都会刷新状态；超过 ${esc(String(offline))} 秒未上报视为离线</div></div><div class="right"><span class="badge ${onlineCount ? "ok" : "muted"}">在线 ${onlineCount} / 共 ${totalCount}</span></div></div>
      <div class="card-body">
        ${notice("info", "排空（draining）只阻止该 Runner 领取新构建，正在执行的构建会继续完成；恢复后再参与领取。平台管理员可为单个 Runner 签发独立 Token（明文只显示一次，数据库只存哈希）；未配置独立 Token 时继续兼容部署级共享 Runner Token。")}
        ${platformAdmin ? `<div class="row" style="margin-bottom:8px"><button class="btn sm" type="button" data-action="runner-token-create">+ 签发新 Runner Token</button></div>` : ""}
        ${manage ? "" : `<p class="hint">${esc(permissionTip("runner.manage"))}</p>`}
      </div>
      <div class="card-body tight">${table([th("状态"), th("Runner ID"), th("独立 Token", "col-optional"), th("版本", "col-optional"), th("主机", "col-optional"), th("最近心跳", "col-optional"), th("当前构建", "col-optional"), th("", "right")], rows, "还没有 Runner 上报心跳。启动 Runner 后首次领取任务或心跳时会自动注册。")}</div>
    </div>`;
}

function openRunnerTokenCreate(runnerId = "") {
  openModal("签发新 Runner Token", `
    <p>为指定 Runner ID 生成独立 Token。Runner 需配置相同的 <span class="mono">FAST_CICD_RUNNER_ID</span> 与 <span class="mono">FAST_CICD_RUNNER_TOKEN</span>。</p>
    ${notice("warn", "Token 明文只在生成后显示一次；如该 Runner ID 已有 Token，重新签发会立即让旧 Token 失效。")}
    <label class="field"><span class="label">Runner ID<span class="req-badge">必填</span></span><input id="runner-token-id" type="text" maxlength="128" value="${esc(runnerId)}" placeholder="例如 runner-prod-1" ${runnerId ? "readonly" : ""}></label>
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="button" data-action="do-runner-token-create">签发 Token</button>`);
}

function showRunnerTokenModal(runnerId, data, rotated) {
  state.runnerTokenSecret = data.token;
  openModal(rotated ? "Runner Token 已轮换" : "Runner Token 已签发", `
    <p>请立即复制并配置到 Runner <b>${esc(runnerId)}</b> 的 <span class="mono">FAST_CICD_RUNNER_TOKEN</span>。关闭后将无法再次查看。</p>
    ${notice("warn", rotated ? "旧 Token 已立即失效；正在运行该 Token 的 Runner 会在下一次轮询时认证失败，请尽快更新并重启。" : "未配置该 Token 的 Runner 仍使用部署级共享 Token；数据库只保存哈希与前缀。")}
    <label class="field"><span class="label">Token 明文<span class="req-badge">仅显示一次</span></span><textarea id="runner-token-output" class="mono" rows="2" readonly>${esc(data.token)}</textarea></label>
  `, `<button class="btn" type="button" data-action="close-modal">我已保存，关闭</button>
    <button class="btn primary" type="button" data-action="copy-runner-token">复制 Token</button>`);
}

async function issueRunnerToken(runnerId, button) {
  setBusy(button, true);
  try {
    const data = await api(`/runners/${encodeURIComponent(runnerId)}/token`, { method: "POST", body: {} });
    toast(data.rotated ? "Token 已轮换，旧 Token 已失效" : "Token 已签发", "ok");
    showRunnerTokenModal(runnerId, data, !!data.rotated);
    await loadRunners();
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function applyRunnerTokenCreate(button) {
  const input = $("#runner-token-id");
  const runnerId = input ? input.value.trim() : "";
  if (!runnerId) {
    toast("请填写 Runner ID", "warn");
    if (input) input.focus();
    return;
  }
  await issueRunnerToken(runnerId, button);
}

function confirmRunnerTokenRotate(runnerId) {
  openModal("轮换 Runner Token", `
    <p>为 Runner <b>${esc(runnerId)}</b> 重新签发独立 Token。</p>
    ${notice("warn", "旧 Token 立即失效；使用旧 Token 的 Runner 下次领取/心跳会返回 401，需要更新 Token 并重启。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-runner-token-rotate" data-id="${esc(runnerId)}">确认轮换</button>`);
}

function confirmRunnerTokenRevoke(runnerId) {
  openModal("吊销 Runner Token", `
    <p>吊销 Runner <b>${esc(runnerId)}</b> 的独立 Token。</p>
    ${notice("warn", "吊销后该 Token 立即失效，且不能再次查看；可随时重新签发。部署级共享 Token 不受影响。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-runner-token-revoke" data-id="${esc(runnerId)}">确认吊销</button>`);
}

async function revokeRunnerToken(runnerId, button) {
  setBusy(button, true);
  try {
    await api(`/runners/${encodeURIComponent(runnerId)}/token`, { method: "DELETE", body: {} });
    closeModal();
    toast("Runner Token 已吊销，旧 Token 立即失效", "ok");
    await loadRunners();
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

// ---------- CLI 接入与 Agent Token ----------
const AGENT_SCOPES = [
  ["project.read", "查看项目、环境与镜像"],
  ["project.build", "生成 / 确认 AppSpec"],
  ["build.read", "查看构建与构建日志"],
  ["build.trigger", "触发构建"],
  ["build.cancel", "取消构建"],
  ["deployment.read", "查看部署、状态、日志与清单"],
  ["deployment.create", "生成部署计划并执行部署"],
  ["deployment.confirm", "确认部署计划与晋级环境"],
  ["deployment.rollback", "回滚与重试部署"],
];

async function loadAgentTokens() {
  state.agentTokens = null;
  if (!state.space || !can("agent_token.read")) return;
  const data = await api(`/spaces/${state.space.id}/agent-tokens`);
  state.agentTokens = data.items || [];
}

async function loadMyAgentTokens() {
  state.myAgentTokens = null;
  delete state.errors.myAgentTokens;
  try {
    const data = await api("/me/agent-tokens");
    state.myAgentTokens = data.items || [];
  } catch (err) {
    state.myAgentTokens = [];
    state.errors.myAgentTokens = err.message || "加载失败";
  }
}

function agentTokenRoleOptions() {
  return (state.roles || []).filter((role) => !(role.is_system && role.name === "owner"));
}

function cliSnippet(label, code) {
  const dataText = esc(code).replace(/\n/g, "&#10;");
  return `<div class="cli-snippet">
    <div class="row between"><span class="hint">${esc(label)}</span><button class="btn sm" type="button" data-action="copy-cli" data-label="${esc(label)}" data-text="${dataText}">复制</button></div>
    <pre class="cli-code">${esc(code)}</pre>
  </div>`;
}

function cliClientName() {
  const agent = (state.user && (state.user.display_name || state.user.email)) || "agent";
  return `${agent}-cli`;
}

function cliInstallCommand(serverUrl) {
  return `curl -fsSL ${serverUrl}/install.sh | bash`;
}

function cliAgentPrompt(serverUrl) {
  return `请运行下面命令阅读 fast-cicd CLI 安装文档，并按文档在这台机器上安装并登录 CLI（服务地址：${serverUrl}）：

\`\`\`bash
curl -fsSL ${serverUrl}/cli.md
\`\`\`

需要浏览器授权时，把授权链接发给我确认；不要向我索要密码或 Token，也不要回显 Token 明文。完成后执行 \`fast-cicd auth whoami\` 与 \`fast-cicd project list\` 验证并告诉我结果。`;
}

function agentTokenStatusHtml(token) {
  const revoked = Boolean(token.revoked_at);
  const expired = !revoked && token.expires_at && new Date(token.expires_at).getTime() <= Date.now();
  if (revoked) return `<span class="badge muted">已撤销</span><div class="cell-sub">${esc(fmtTime(token.revoked_at))}</div>`;
  if (expired) return `<span class="badge warn">已过期</span>`;
  return `<span class="badge ok">有效</span>`;
}

function agentTokenScopesHtml(token) {
  const scopes = token.scopes || [];
  return scopes.length ? scopes.map((scope) => `<code>${esc(scope)}</code>`).join(" ") : `<span class="hint">—</span>`;
}

function renderCliAccess() {
  const canRead = can("agent_token.read");
  const canManage = can("agent_token.manage");
  const serverUrl = location.origin;
  const version = state.serverVersion || "0.1.66";
  const installCommand = cliInstallCommand(serverUrl);
  const docsUrl = `${serverUrl}/cli.md`;
  const prompt = cliAgentPrompt(serverUrl);

  const loginScript = `# 交互式：终端打印授权链接与授权码，浏览器确认后自动保存配置
fast-cicd auth login --server ${serverUrl}

# 给 AI Agent 两阶段执行：先拿链接，再等待授权并写配置
fast-cicd auth login --server ${serverUrl} --name "${cliClientName()}" --no-wait --json
fast-cicd auth login --server ${serverUrl} --wait --device-code <device_code> --json

# 验证登录身份
fast-cicd auth whoami`;

  const configScript = `# 可选：手动写入已有 Agent Token（适合 CI / 自动化）
mkdir -p ~/.config/fast-cicd
cat > ~/.config/fast-cicd/config.yaml <<'YAML'
server: ${serverUrl}
token: <AGENT_TOKEN>
YAML
chmod 600 ~/.config/fast-cicd/config.yaml
fast-cicd auth whoami`;

  const usageScript = `fast-cicd auth whoami
fast-cicd project list
fast-cicd project envs <project-id>
fast-cicd build trigger --project <project-id> --ref main --wait --json
fast-cicd build logs <build-id> --tail 100
fast-cicd deploy plan --project <project-id> --environment <env> --build <build-id> --json
fast-cicd deploy plan --project <project-id> --environment <env> --build <build-id> --spec-file patch.json --json
fast-cicd deploy apply <plan-hash> --apply --wait --json
fast-cicd deploy list <project-id> --environment <env> --json
fast-cicd deploy status <deployment-id> --wait --json
fast-cicd deploy diagnostics <deployment-id> --json
fast-cicd approval list --project <project-id> --status PENDING --json`;

  // 我的 CLI 授权（所有登录用户可见，可撤销自己的 Token）
  const myRows = (state.myAgentTokens || []).map((token) => {
    const space = (state.spaces || []).find((item) => item.id === token.space_id);
    const revoked = Boolean(token.revoked_at);
    const expired = !revoked && token.expires_at && new Date(token.expires_at).getTime() <= Date.now();
    const active = !revoked && !expired;
    const action = active
      ? `<button class="btn sm danger" type="button" data-action="my-agent-token-revoke" data-id="${esc(token.id)}">撤销</button>`
      : "—";
    return [
      td(`<span class="cell-title">${esc(token.name)}</span><div class="cell-sub mono">${esc(token.token_prefix || "")}…</div>`),
      td(esc((space && space.name) || String(token.space_id || "").slice(0, 8))),
      td(esc(roleNameByID(token.role_id, String(token.role_id || "").slice(0, 8)))),
      td(agentTokenScopesHtml(token), "col-optional"),
      td(esc(token.expires_at ? fmtTime(token.expires_at) : "长期有效"), "col-optional"),
      td(esc(token.last_used_at ? fmtTime(token.last_used_at) : "尚未使用"), "col-optional"),
      td(agentTokenStatusHtml(token)),
      td(action, "right"),
    ];
  });
  let myTokensBody = "";
  if (state.errors.myAgentTokens) {
    myTokensBody = `<div class="card-body">${notice("warn", "加载我的 CLI 授权失败：" + esc(state.errors.myAgentTokens))}</div>`;
  } else if (state.myAgentTokens === null) {
    myTokensBody = `<div class="card-body"><div class="row between"><span class="hint">我的 CLI 授权暂未加载。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>`;
  } else if (!state.myAgentTokens.length) {
    myTokensBody = `<div class="card-body">${notice("info", '还没有个人 CLI 授权。运行 <span class="mono">fast-cicd auth login</span> 并在浏览器确认后，会在这里出现。')}</div>`;
  } else {
    myTokensBody = `<div class="card-body tight">${table([th("名称"), th("空间"), th("角色"), th("Scopes", "col-optional"), th("过期时间", "col-optional"), th("最近使用", "col-optional"), th("状态"), th("", "right")], myRows, "还没有个人 CLI 授权。")}</div>`;
  }

  // 空间级 Agent Token 管理（保留给拥有 agent_token.* 权限的管理员）
  const rows = (state.agentTokens || []).map((token) => {
    const projectNames = (token.project_ids || []).map((id) => (projectOf(id) || {}).name || String(id).slice(0, 8));
    const envNames = token.environment_names || [];
    const limitText = `<div>项目：${esc(projectNames.length ? projectNames.join("、") : "全部")}</div><div class="cell-sub">环境：${esc(envNames.length ? envNames.join("、") : "全部")}</div>`;
    const revoked = Boolean(token.revoked_at);
    const expired = !revoked && token.expires_at && new Date(token.expires_at).getTime() <= Date.now();
    const actions = revoked || expired || !canManage
      ? "—"
      : `<button class="btn sm danger" type="button" data-action="agent-token-revoke" data-id="${esc(token.id)}">撤销</button>`;
    return [
      td(`<span class="cell-title">${esc(token.name)}</span><div class="cell-sub mono">${esc(token.token_prefix || "")}…</div>`),
      td(esc(roleNameByID(token.role_id, String(token.role_id || "").slice(0, 8)))),
      td(agentTokenScopesHtml(token), "col-optional"),
      td(limitText, "col-optional"),
      td(esc(token.expires_at ? fmtTime(token.expires_at) : "长期有效"), "col-optional"),
      td(esc(token.last_used_at ? fmtTime(token.last_used_at) : "尚未使用"), "col-optional"),
      td(agentTokenStatusHtml(token)),
      td(actions, "right"),
    ];
  });
  const createBtn = canManage
    ? `<button class="btn primary" type="button" data-action="agent-token-create">+ 创建 Agent Token</button>`
    : `<span class="tip" title="${esc(permissionTip("agent_token.manage"))}">创建 Token 需要 agent_token.manage</span>`;
  let tokenBody = "";
  if (state.agentTokens === null) {
    tokenBody = `<div class="card-body"><div class="row between"><span class="hint">Agent Token 列表暂未加载或加载失败。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>`;
  } else {
    tokenBody = `<div class="card-body tight">${table([th("名称"), th("角色"), th("Scopes", "col-optional"), th("项目 / 环境限制", "col-optional"), th("过期时间", "col-optional"), th("最近使用", "col-optional"), th("状态"), th("", "right")], rows, "还没有 Agent Token。创建后即可在 CLI 或 CI 中连接当前平台。")}</div>`;
  }
  const adminTokenCard = canRead ? `<div class="card">
      <div class="card-head">
        <div><div class="card-title">空间 Agent Token（管理员）</div><div class="card-sub">为 CI 与自动化创建独立机器身份；只显示一次明文，可限制角色、Scopes、项目、环境与有效期</div></div>
        <div class="right">${createBtn}</div>
      </div>
      ${tokenBody}
      <div class="card-body">${notice("info", "Agent Token 只能使用 Agent Scopes，不能调用审批、成员、角色、凭证等管理接口；审批仍需人类在控制台完成。创建者只能授予自己拥有的 scope 与所绑定角色的权限，且禁止绑定 owner 角色。")}</div>
    </div>` : "";

  return `<div class="stack">
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">一键提示词：让 AI Agent 安装并授权 CLI</div><div class="card-sub">复制给任意 AI Agent；Agent 安装后会给出授权链接，你在浏览器确认即可完成个人授权</div></div>
        <div class="right"><span class="badge outline">v${esc(version)}</span></div>
      </div>
      <div class="card-body">
        ${cliSnippet("复制以下提示词给 AI Agent", prompt)}
        <p class="hint">提示词只包含公开控制台地址与文档链接，不含密码或 Token。授权时浏览器会打开 <a href="#/cli/authorize">CLI 授权页</a>，需要你已登录本平台并选择要绑定的空间。完整步骤见 <a href="${esc(docsUrl)}" target="_blank" rel="noopener noreferrer"><span class="mono">/cli.md</span></a>。</p>
      </div>
    </div>
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">安装 Agent CLI 并登录</div><div class="card-sub">支持 Linux / macOS（amd64 / arm64）；Windows 建议使用 WSL</div></div>
      </div>
      <div class="card-body">
        ${cliSnippet("一键安装 / 升级 CLI", installCommand)}
        <p class="hint">安装脚本由当前控制面提供，自动匹配版本 <span class="mono">v${esc(version)}</span>、下载 Release 资产并校验 SHA-256 后安装到 <span class="mono">~/.local/bin</span>；失败时回退源码构建（需要 git、make、Go）。详细说明与排错见 <a href="${esc(docsUrl)}" target="_blank" rel="noopener noreferrer"><span class="mono">/cli.md</span></a>。</p>
      </div>
    </div>
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">浏览器授权登录（每个人授权自己的账号）</div><div class="card-sub">无需空间管理员权限；授权后 Token 绑定你的空间成员角色，默认 90 天有效</div></div>
        <div class="right"><a class="btn sm" href="/api/v1/openapi.yaml" target="_blank" rel="noopener noreferrer">OpenAPI 契约</a></div>
      </div>
      <div class="card-body">
        ${cliSnippet("登录命令", loginScript)}
        <p class="hint">运行后终端会打印授权链接与授权码；在浏览器确认后 CLI 会自动把 server 与 token 写入 <span class="mono">~/.config/fast-cicd/config.yaml</span>（目录 0700、文件 0600）。也可以在已有 Token 时手动配置或使用环境变量 <span class="mono">FAST_CICD_URL</span> / <span class="mono">FAST_CICD_TOKEN</span> / <span class="mono">FAST_CICD_TOKEN_FILE</span>。</p>
        ${cliSnippet("可选：手动写入已有 Agent Token", configScript)}
      </div>
    </div>
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">我的 CLI 授权</div><div class="card-sub">你确认过的 CLI Token；只显示前缀，可随时撤销</div></div>
        <div class="right"><button class="btn sm" type="button" data-action="refresh">刷新</button></div>
      </div>
      ${myTokensBody}
    </div>
    <div class="card">
      <div class="card-head">
        <div><div class="card-title">常用命令速查</div><div class="card-sub">默认非交互；<span class="mono">--json</span> 输出单个 JSON 文档，<span class="mono">--quiet</span> 只输出资源 ID / plan hash</div></div>
      </div>
      <div class="card-body">
        ${cliSnippet("常用命令", usageScript)}
        <p class="hint"><span class="mono">--spec-file</span> 可只写需要变更的字段（如 <span class="mono">config_maps</span> / <span class="mono">secrets</span> / <span class="mono">env_from</span> / <span class="mono">env</span>），CLI 会合并到刚生成的完整 AppSpec 上。部署相关写操作默认只预览，需要显式追加 <span class="mono">--apply</span> 才会执行；<span class="mono">--wait</span> 等待终态，异步任务失败或超时退出码 11，等待人工审批退出码 10。完整命令与错误码见 <a href="/api/v1/openapi.yaml" target="_blank" rel="noopener noreferrer">OpenAPI 契约</a> 与仓库 <span class="mono">docs/agent-api.md</span>。</p>
      </div>
    </div>
    ${adminTokenCard}
  </div>`;
}

function openAgentTokenCreate() {
  const roles = agentTokenRoleOptions();
  const projects = state.projects || [];
  const roleOptions = roles.map((role) => `<option value="${esc(role.id)}">${esc(role.name)}${role.is_system ? "（系统角色）" : ""}</option>`).join("");
  const scopeItems = AGENT_SCOPES.map(([key, label]) => `<label class="perm-item"><input type="checkbox" name="scopes" value="${esc(key)}" checked><span>${esc(label)}</span><code>${esc(key)}</code></label>`).join("");
  const projectItems = projects.length
    ? projects.map((project) => `<label class="perm-item"><input type="checkbox" name="project_ids" value="${esc(project.id)}"><span>${esc(project.name)}</span><code>${esc(project.id)}</code></label>`).join("")
    : `<span class="hint">没有可选项目（或缺少 project.read）；留空表示不限制项目。</span>`;
  const roleField = roles.length
    ? `<select name="role_id" required>${roleOptions}</select>`
    : `<select name="role_id" disabled><option value="">没有可绑定的非 owner 角色</option></select>`;
  const roleHint = roles.length
    ? "Token 的有效权限 = 角色权限 ∩ 勾选的 Scopes ∩ 项目/环境限制；不能绑定 owner 角色。"
    : "当前没有可绑定的非 owner 角色，请先到「角色」页创建角色（或确认具有 role.read 权限查看角色）。";
  openModal("创建 Agent Token", `
    <form id="agent-token-form" data-form="agent-token" class="stack-form">
      <label class="field"><span class="label">名称<span class="req-badge">必填</span></span><input name="name" type="text" maxlength="100" placeholder="例如 ci-release-agent" required></label>
      <label class="field"><span class="label">绑定角色<span class="req-badge">必填</span></span>${roleField}<span class="hint">${esc(roleHint)}</span></label>
      <div class="field"><span class="label">Scopes<span class="req-badge">至少 1 项</span></span><div class="perm-grid">${scopeItems}</div></div>
      <div class="field"><span class="label">项目限制（可选）</span><div class="perm-grid">${projectItems}</div><span class="hint">不勾选表示允许访问空间内全部项目。</span></div>
      <label class="field"><span class="label">环境限制（可选）</span><input name="environment_names" type="text" placeholder="例如 default, staging, prod（逗号或空格分隔）"><span class="hint">留空表示不限制环境；填写后 Token 只能操作这些环境名的部署。</span></label>
      <label class="field"><span class="label">过期时间（可选）</span><input name="expires_at" type="datetime-local"><span class="hint">留空表示不自动过期；建议为 CI 或临时任务设置有效期。</span></label>
    </form>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="submit" form="agent-token-form" ${roles.length ? "" : "disabled"}>创建 Token</button>`);
}

function showAgentTokenSecretModal(data) {
  const token = data.token || {};
  const secret = data.secret || "";
  state.agentTokenSecret = secret;
  openModal("Agent Token 已创建", `
    <p>请立即复制并保存 Token <b>${esc(token.name || "")}</b>。关闭后无法再次查看；数据库只保存哈希与前缀。</p>
    ${notice("warn", "明文只显示这一次。请配置到 CLI 配置文件或 CI 密钥中，不要提交到代码仓库。")}
    <label class="field"><span class="label">Token 明文<span class="req-badge">仅显示一次</span></span><textarea id="agent-token-output" class="mono" rows="2" readonly>${esc(secret)}</textarea></label>
  `, `<button class="btn" type="button" data-action="close-modal">我已保存，关闭</button>
    <button class="btn primary" type="button" data-action="copy-agent-token">复制 Token</button>`);
}

async function submitAgentToken(form) {
  const nameInput = form.querySelector('[name="name"]');
  const roleSelect = form.querySelector('[name="role_id"]');
  const name = nameInput ? nameInput.value.trim() : "";
  const roleId = roleSelect ? roleSelect.value : "";
  const scopes = [...form.querySelectorAll('input[name="scopes"]:checked')].map((input) => input.value);
  const projectIds = [...form.querySelectorAll('input[name="project_ids"]:checked')].map((input) => input.value);
  const envInput = form.querySelector('[name="environment_names"]');
  const envRaw = envInput ? envInput.value.trim() : "";
  const environmentNames = envRaw ? [...new Set(envRaw.split(/[,，\s]+/).map((item) => item.trim()).filter(Boolean))] : [];
  if (!name) {
    toast("请填写 Token 名称", "warn");
    if (nameInput) nameInput.focus();
    return;
  }
  if (!roleId) {
    toast("请选择绑定角色", "warn");
    return;
  }
  if (!scopes.length) {
    toast("至少选择一个 scope", "warn");
    return;
  }
  const body = { name, role_id: roleId, scopes, project_ids: projectIds, environment_names: environmentNames };
  const expiresInput = form.querySelector('[name="expires_at"]');
  const expiresRaw = expiresInput ? expiresInput.value.trim() : "";
  if (expiresRaw) {
    const expires = new Date(expiresRaw);
    if (Number.isNaN(expires.getTime()) || expires.getTime() <= Date.now()) {
      toast("过期时间必须晚于当前时间", "warn");
      if (expiresInput) expiresInput.focus();
      return;
    }
    body.expires_at = expires.toISOString();
  }
  const data = await api(`/spaces/${state.space.id}/agent-tokens`, { method: "POST", body });
  closeModal();
  showAgentTokenSecretModal(data);
  if (can("agent_token.read")) await loadAgentTokens().catch(() => {});
  renderCurrent();
  toast("Agent Token 已创建", "ok");
}

function confirmAgentTokenRevoke(id) {
  const token = (state.agentTokens || []).find((item) => item.id === id);
  if (!token) return;
  openModal("撤销 Agent Token", `
    <p>撤销 Token <b>${esc(token.name)}</b>（<span class="mono">${esc(token.token_prefix || "")}…</span>）。</p>
    ${notice("warn", "撤销后立即失效，使用该 Token 的 CLI 与 CI 会收到 401；操作不可恢复，可重新创建新 Token。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-agent-token-revoke" data-id="${esc(id)}">确认撤销</button>`);
}

async function revokeAgentToken(id, button) {
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/agent-tokens/${encodeURIComponent(id)}/revoke`, { method: "POST", body: {} });
    closeModal();
    toast("Agent Token 已撤销，旧 Token 立即失效", "ok");
    await loadAgentTokens().catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function confirmMyAgentTokenRevoke(id) {
  const token = (state.myAgentTokens || []).find((item) => item.id === id);
  if (!token) return;
  openModal("撤销我的 CLI 授权", `
    <p>撤销 Token <b>${esc(token.name)}</b>（<span class="mono">${esc(token.token_prefix || "")}…</span>）。</p>
    ${notice("warn", "撤销后立即失效，使用该 Token 的 CLI 会收到 401；可随时重新运行 fast-cicd auth login 授权新的 Token。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-my-agent-token-revoke" data-id="${esc(id)}">确认撤销</button>`);
}

async function revokeMyAgentToken(id, button) {
  setBusy(button, true);
  try {
    await api(`/me/agent-tokens/${encodeURIComponent(id)}/revoke`, { method: "POST", body: {} });
    closeModal();
    toast("CLI 授权已撤销，旧 Token 立即失效", "ok");
    await Promise.allSettled([
      loadMyAgentTokens(),
      can("agent_token.read") ? loadAgentTokens() : Promise.resolve(),
    ]);
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

const AGENT_SCOPE_LABELS = {
  "project.read": "查看项目",
  "build.read": "查看构建",
  "deployment.read": "查看部署",
  "build.trigger": "触发构建",
  "build.cancel": "取消构建",
  "project.build": "在项目中构建",
  "deployment.create": "创建部署 / 部署计划",
  "deployment.confirm": "确认部署",
  "deployment.rollback": "回滚部署",
};

async function loadCliAuthRequest(code) {
  state.cliAuthCode = String(code || "").trim();
  state.cliAuth = null;
  state.cliAuthError = "";
  state.cliAuthSpaceID = "";
  if (!state.cliAuthCode) return;
  try {
    state.cliAuth = await api(`/auth/cli/requests/${encodeURIComponent(state.cliAuthCode)}`);
    const spaces = state.cliAuth.spaces || [];
    if (spaces.length) state.cliAuthSpaceID = spaces[0].id;
  } catch (err) {
    state.cliAuthError = err.message || "授权请求不存在或已过期";
  }
}

function renderCliAuthScopes(scopes) {
  const list = scopes || [];
  if (!list.length) return `<span class="hint">当前角色没有可授予 CLI 的 Agent 权限</span>`;
  return `<div class="row" style="flex-wrap:wrap;gap:6px">${list.map((scope) => `<span class="badge outline" title="${esc(scope)}">${esc(AGENT_SCOPE_LABELS[scope] || scope)}</span>`).join("")}</div>
    <div class="cell-sub mono" style="margin-top:8px">${esc(list.join(" "))}</div>`;
}

function renderCliAuthorize() {
  const code = state.cliAuthCode;
  const back = `<div class="row" style="margin-top:14px"><a class="btn" href="#/settings/cli">返回 CLI 接入</a></div>`;
  if (!code) {
    return `<div class="stack"><div class="card">
      <div class="card-head"><div><div class="card-title">CLI 授权登录</div><div class="card-sub">输入终端显示的授权码；确认后 CLI 会自动保存登录配置</div></div></div>
      <div class="card-body">
        <form data-form="cli-auth-code" class="row" style="gap:10px;align-items:flex-end">
          <label class="field" style="flex:1"><span class="label">授权码</span><input class="input" name="code" placeholder="XXXX-XXXX" autocomplete="off" spellcheck="false" required></label>
          <button class="btn primary" type="submit">继续</button>
        </form>
        <p class="hint">授权码显示在运行 <span class="mono">fast-cicd auth login</span> 的终端中，10 分钟内有效；当前登录账号：<b>${esc((state.user && state.user.email) || "—")}</b>。</p>
      </div>
    </div></div>`;
  }
  if (state.cliAuthError) {
    return `<div class="stack"><div class="card">
      <div class="card-head"><div><div class="card-title">CLI 授权登录</div><div class="card-sub mono">${esc(code)}</div></div></div>
      <div class="card-body">${notice("err", esc(state.cliAuthError))}${back}</div>
    </div></div>`;
  }
  const auth = state.cliAuth;
  if (!auth) {
    return `<div class="stack"><div class="card"><div class="card-body"><div class="hint">正在加载授权请求...</div></div></div></div>`;
  }
  const status = auth.status || "";
  if (status !== "PENDING") {
    const messages = {
      APPROVED: ["ok", "已授权，请回到终端等待 CLI 完成登录并写入配置。"],
      CONSUMED: ["ok", "该授权已完成，CLI 已获取 Token 并保存配置。若终端未成功，请重新运行 fast-cicd auth login。"],
      DENIED: ["warn", "已拒绝本次 CLI 授权。"],
      EXPIRED: ["warn", "授权请求已过期，请回到终端重新运行 fast-cicd auth login。"],
    };
    const [tone, msg] = messages[status] || ["warn", `授权请求当前状态：${status}`];
    return `<div class="stack"><div class="card">
      <div class="card-head"><div><div class="card-title">CLI 授权登录</div><div class="card-sub">${esc(auth.client_name || "Agent CLI")} · <span class="mono">${esc(auth.user_code || code)}</span></div></div></div>
      <div class="card-body">${notice(tone, esc(msg))}${back}</div>
    </div></div>`;
  }
  const spaces = auth.spaces || [];
  const selected = spaces.find((space) => space.id === state.cliAuthSpaceID) || spaces[0];
  const account = (state.user && (state.user.email || state.user.display_name)) || "当前账号";
  let body;
  if (!spaces.length) {
    body = notice("warn", "当前账号还没有加入任何可授权的空间（或空间角色没有可授予 CLI 的权限）。请先让空间管理员邀请你加入，或联系平台管理员。") + back;
  } else {
    const options = spaces.map((space) => {
      const label = `${space.name} · ${space.member_role || space.role_name}${space.is_owner ? "（以 admin 角色授权）" : ""} · ${(space.scopes || []).length} 项权限`;
      return `<option value="${esc(space.id)}" ${selected && space.id === selected.id ? "selected" : ""}>${esc(label)}</option>`;
    }).join("");
    body = `<div class="field"><label class="label" for="cli-auth-space">绑定空间与角色</label>
        <select class="select" id="cli-auth-space" name="space_id">${options}</select>
        <p class="hint">将以当前登录账号 <b>${esc(account)}</b> 的身份授权此 CLI。Token 角色继承你在所选空间的成员角色；owner 会映射为 admin（不授予空间管理权限）。</p>
      </div>
      <div class="field"><span class="label">将授予的 CLI 权限</span><div id="cli-auth-scopes">${renderCliAuthScopes(selected ? selected.scopes : [])}</div></div>
      <div class="row" style="gap:10px;margin-top:16px">
        <button class="btn primary" type="button" data-action="cli-auth-approve">授权登录</button>
        <button class="btn danger" type="button" data-action="cli-auth-deny">拒绝</button>
        <a class="btn" href="#/overview">取消</a>
      </div>`;
  }
  return `<div class="stack"><div class="card">
    <div class="card-head">
      <div><div class="card-title">CLI 授权登录</div><div class="card-sub">来自 <b>${esc(auth.client_name || "Agent CLI")}</b> 的登录请求</div></div>
      <div class="right"><span class="badge outline mono">${esc(auth.user_code || code)}</span></div>
    </div>
    <div class="card-body">
      <p class="hint" style="margin-bottom:14px">只有你在场时确认授权；有效期至 <b>${esc(fmtTime(auth.expires_at))}</b>。</p>
      ${body}
    </div>
  </div></div>`;
}

async function submitCliAuthCode(form) {
  const raw = String(form.code ? form.code.value : "").trim();
  if (!raw) throw new Error("请输入授权码");
  const target = `#/cli/authorize?code=${encodeURIComponent(raw)}`;
  if (location.hash === target) {
    await route();
  } else {
    location.hash = target;
  }
}

async function approveCliAuth(button) {
  const code = state.cliAuthCode;
  if (!code) return;
  const select = $("#cli-auth-space");
  const spaceId = select ? select.value : "";
  if (!spaceId) {
    toast("请选择要绑定的空间", "warn");
    return;
  }
  setBusy(button, true);
  try {
    await api(`/auth/cli/requests/${encodeURIComponent(code)}/approve`, { method: "POST", body: { space_id: spaceId } });
    await loadCliAuthRequest(code);
    renderCurrent();
    toast("已确认 CLI 授权，请回到终端等待登录完成", "ok");
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function denyCliAuth(button) {
  const code = state.cliAuthCode;
  if (!code) return;
  setBusy(button, true);
  try {
    await api(`/auth/cli/requests/${encodeURIComponent(code)}/deny`, { method: "POST", body: {} });
    await loadCliAuthRequest(code);
    renderCurrent();
    toast("已拒绝本次 CLI 授权", "warn");
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function renderAudit() {
  const ls = listState("audit");
  const query = ls.q.trim().toLowerCase();
  const filtered = state.audit.filter((event) => {
    if (ls.status && event.result !== ls.status) return false;
    if (query && ![event.action, event.resource_type, event.resource_id, event.request_id].join(" ").toLowerCase().includes(query)) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(filtered, "audit");
  const results = [...new Set(state.audit.map((event) => event.result))];
  const body = rows.map((event) => [
    td(esc(fmtTime(event.created_at))),
    td(`<span class="mono">${esc(event.action)}</span>`),
    td(esc(`${event.resource_type}:${event.resource_id}`), "col-optional"),
    td(event.result === "SUCCESS" ? `<span class="badge ok">SUCCESS</span>` : `<span class="badge err">${esc(event.result)}</span>`),
    td(esc(event.request_id || "—"), "col-optional"),
  ]);
  return `<div class="card">
      <div class="card-head">
        <div><div class="card-title">审计事件</div><div class="card-sub">append-only；最近 20 条</div></div>
        <div class="right">
          <input class="search" type="search" placeholder="搜索 action / 资源" value="${esc(current.q)}" data-filter="audit.q">
          <select class="filter-select" data-filter="audit.status">
            <option value="">全部结果</option>
            ${results.map((result) => `<option value="${esc(result)}" ${current.status === result ? "selected" : ""}>${esc(result)}</option>`).join("")}
          </select>
          <button class="btn sm" type="button" data-action="dense" data-key="audit">${current.dense ? "标准" : "紧凑"}</button>
        </div>
      </div>
      <div class="card-body tight">
        ${state.errors.audit ? notice("warn", "无权查看审计或加载失败：" + esc(state.errors.audit)) : ""}
        ${table([th("时间"), th("动作"), th("资源", "col-optional"), th("结果"), th("Request ID", "col-optional")], body, "暂无审计事件。", current.dense)}
        ${pager("audit", total, current.page, current.size, filtered.length)}
      </div>
    </div>`;
}

function transferOwnerCard() {
  const allowed = can("space.transfer");
  const candidates = state.members.filter((member) => member.role !== "owner");
  const options = candidates.map((member) => `<option value="${esc(member.user_id)}">${esc(member.display_name || member.email)} · ${esc(member.email)} · ${esc(member.role)}</option>`).join("");
  let body;
  if (!allowed) {
    body = `<p class="hint">只有 owner 可以转让空间所有权；当前角色：${esc(state.space ? state.space.role : "—")}。</p>`;
  } else if (!candidates.length) {
    body = `<p class="hint">空间还没有其他成员可转让；先在「成员」页邀请成员加入。</p>`;
  } else {
    body = `<form class="stack-form" data-form="transfer">
      <label class="field">新 owner<select name="user_id" required>${options}</select></label>
      <p class="hint">转让完成后：你将降为 admin，失去邀请/改角色、角色管理与空间转让能力；对方成为唯一 owner。该操作不可撤销，只能由新 owner 再转让回来。</p>
      <label class="check-field"><input type="checkbox" name="ack" required><span>我确认把空间 <b>${esc(state.space ? state.space.name : "")}</b> 的所有权转让给所选成员</span></label>
      <div class="form-actions"><button class="btn danger" type="submit">转让所有权</button></div>
    </form>`;
  }
  return `<div class="card">
    <div class="card-head"><div><div class="card-title">转让所有权</div><div class="card-sub">owner 唯一；转让后原 owner 自动降为 admin</div></div><div class="right"><span class="badge ${allowed ? "warn" : "muted"}">${allowed ? "需二次确认" : "仅 owner"}</span></div></div>
    <div class="card-body">${body}</div>
  </div>`;
}

function renderSpaceSettings() {
  const space = state.space;
  return `<div class="stack"><div class="grid g2">
    <div class="card">
      <div class="card-head"><div><div class="card-title">当前空间</div><div class="card-sub">空间级配置</div></div><div class="right"><span class="badge warn">编辑未开放</span></div></div>
      <div class="card-body">
        <div class="summary-list">
          <div class="summary-row"><b>名称</b><span>${esc(space ? space.name : "—")}</span></div>
          <div class="summary-row"><b>Slug</b><span class="mono">${esc(space ? space.slug : "—")}</span></div>
          <div class="summary-row"><b>类型</b><span>${esc(space ? space.type : "—")}</span></div>
          <div class="summary-row"><b>我的角色</b><span>${esc(roleLabel(space ? space.role : ""))}</span></div>
          <div class="summary-row"><b>创建时间</b><span>${esc(fmtTime(space ? space.created_at : ""))}</span></div>
        </div>
        <div class="form-actions">
          <button class="btn" type="button" disabled title="${esc(can("space.update") ? "重命名 API 尚未开放" : permissionTip("space.update"))}">重命名（未开放）</button>
          <button class="btn danger" type="button" disabled title="${esc(can("space.delete") ? "删除空间 API 尚未开放" : permissionTip("space.delete", "仅 owner 可删除空间"))}">删除空间（未开放）</button>
        </div>
      </div>
    </div>
    <div class="card">
      <div class="card-head"><div><div class="card-title">新建空间</div><div class="card-sub">创建后自动成为 owner</div></div></div>
      <div class="card-body">
        <form class="stack-form" data-form="space">
          <label class="field">空间名称<input name="name" placeholder="Platform Team" required></label>
          <button class="btn primary" type="submit">创建空间</button>
        </form>
        <p class="hint">空间管理 API 目前仅支持创建；重命名与删除未开放。</p>
      </div>
    </div>
  </div>
  ${transferOwnerCard()}
  </div>`;
}

async function submitTransfer(form) {
  const userID = form.user_id.value;
  if (!userID) throw new Error("请选择新的 owner 成员");
  if (!form.ack || !form.ack.checked) throw new Error("请先勾选二次确认");
  const member = state.members.find((item) => item.user_id === userID);
  const name = member ? (member.display_name || member.email) : userID;
  if (!window.confirm(`确认把空间「${state.space.name}」的所有权转让给 ${name}？你将降为 admin，此操作不可撤销。`)) return;
  await api(`/spaces/${state.space.id}/transfer`, { method: "POST", body: { user_id: userID } });
  toast("空间所有权已转让；你的角色已变为 admin", "ok");
  await reloadSpaceIdentity();
  await loadBase();
  renderCurrent();
}

// ---------- 系统配置（平台管理员） ----------
function systemSourceBadge(source) {
  const map = {
    db: ["ai", "页面（db）"],
    env: ["info", "环境变量（env）"],
    default: ["muted", "默认值（default）"],
  };
  const [tone, label] = map[source] || ["muted", source || "未知"];
  return `<span class="badge ${tone}">${esc(label)}</span>`;
}

function systemItem(key) {
  const groups = (state.system && state.system.groups) || [];
  for (const group of groups) {
    for (const item of group.items || []) {
      if (item.key === key) return item;
    }
  }
  return null;
}

function systemField(item) {
  const badges = `${systemSourceBadge(item.source)}${item.secret ? (item.configured ? '<span class="badge ok">已设置</span>' : '<span class="badge muted">未设置</span>') : ""}`;
  const error = item.error ? notice("err", "该项设置无法解密，请重新保存后再试。") : "";
  if (item.type === "boolean") {
    return `<label class="check-field"><input type="checkbox" name="${esc(item.key)}" ${item.value === "true" ? "checked" : ""}> ${esc(item.label)} ${badges}</label>`;
  }
  const help = item.description ? `<span class="help">${esc(item.description)}</span>` : "";
  if (item.secret) {
    return `${error}<div class="inline-form">
      <label class="field grow">
        <span class="label">${esc(item.label)} ${badges}</span>
        <input class="input" type="password" name="${esc(item.key)}" autocomplete="new-password" placeholder="${item.configured ? "已设置，留空表示不修改" : "未设置"}">
        ${help}
      </label>
      ${item.configured ? `<button class="btn sm danger" type="button" data-action="system-clear" data-key="${esc(item.key)}">清除</button>` : ""}
    </div>`;
  }
  const type = item.type === "number" ? "number" : item.type === "url" ? "url" : "text";
  return `${error}<label class="field">
    <span class="label">${esc(item.label)} ${badges}</span>
    <input class="input" type="${type}" name="${esc(item.key)}" value="${esc(item.value || "")}" placeholder="${item.type === "duration" ? "例如 30m" : ""}" autocomplete="off">
    ${help}
  </label>`;
}

function renderSystemGroup(group) {
  const meta = {
    general: ["通用", "对外访问地址与邀请链接"],
    security: ["安全", "出站白名单、可信代理与登录限流"],
    mail: ["邮件", "SMTP 邀请邮件与测试邮件"],
    ai: ["AI", "仅用于 AppSpec 生成阶段补全低置信度必填字段；只接收事实与骨架，不接触凭证/不执行命令"],
    runtime: ["运行限制", "每次操作读取并校验范围"],
    retention: ["数据保留", "maintenance 清理审计、构建日志、已结束审批与自动发布尝试；0 表示不清理"],
  }[group.id] || [group.label, ""];
  let status = "";
  let extra = "";
  if (group.id === "mail") {
    status = `<span class="badge ${state.system && state.system.mail_ready ? "ok" : "muted"}">${state.system && state.system.mail_ready ? "可发信" : "未就绪"}</span>`;
  } else if (group.id === "ai") {
    const aiReady = !!(state.system && state.system.ai_ready);
    const modelItem = (group.items || []).find((item) => item.key === "ai.model");
    const model = (modelItem && modelItem.value) || "";
    status = `<span class="badge ${aiReady ? "ok" : "muted"}">${aiReady ? `AI 已启用${model ? ` · ${esc(model)}` : ""}` : "规则模式"}</span>`;
    const testResult = state.systemAITest ? notice(state.systemAITest.tone, esc(state.systemAITest.message)) : "";
    extra = `${notice("info", "<b>AI 使用位置：</b>仅在「新建部署 → 生成 AppSpec」阶段补全规则置信度不足的必填字段（replicas / ports / ingress / probes）。发送内容仅为 AppSpec 事实与骨架，不包含 kubeconfig、镜像仓库凭证、API Key 或源码；模型输出按固定 Schema 校验，不执行任何命令，也不会覆盖规则/清单的高置信度字段。未启用、未配置或调用失败时自动回退为内置规则。")}
      <div class="inline-form plain-form" style="margin:10px 0 12px">
        <span class="hint grow">当前状态：${aiReady ? `AI 已启用（${esc(model || "模型")}）` : "规则模式（未启用或未配置 Endpoint / 模型）"}。修改下方配置后需点击「保存设置」；保存后可点击右侧按钮实际发起一次最小补全验证连通性。</span>
        <button class="btn" type="button" data-action="system-test-ai" ${aiReady ? "" : "disabled"}>测试 AI 连接</button>
      </div>
      ${testResult}`;
  }
  return `<div class="card">
    <div class="card-head"><div><div class="card-title">${esc(meta[0])}</div><div class="card-sub">${esc(meta[1])}</div></div><div class="right">${status}</div></div>
    <div class="card-body">${extra}<div class="form-grid">${(group.items || []).map((item) => `<div class="${item.type === "boolean" ? "wide" : ""}">${systemField(item)}</div>`).join("")}</div></div>
  </div>`;
}

// ---------- 平台管理员：用户治理 ----------
async function loadAdminUsers(force = false) {
  if (!force && state.adminUsers && Date.now() - state.adminUsers.loadedAt < 3000) return state.adminUsers;
  const data = await api("/users");
  state.adminUsers = { items: data.items || [], loadedAt: Date.now() };
  return state.adminUsers;
}

function renderAdminUsers() {
  const data = state.adminUsers;
  if (!data) {
    return `<div class="card">
      <div class="card-head"><div><div class="card-title">用户</div><div class="card-sub">平台管理员可重置密码、禁用/启用账号</div></div></div>
      <div class="card-body"><div class="row between"><span class="hint">用户列表加载失败或暂不可用。</span><button class="btn sm" type="button" data-action="refresh">重新加载</button></div></div>
    </div>`;
  }
  const ls = listState("adminUsers");
  const q = ls.q.trim().toLowerCase();
  const filtered = data.items.filter((user) => {
    if (ls.status && user.status !== ls.status) return false;
    if (q && ![user.email, user.display_name, user.id].join(" ").toLowerCase().includes(q)) return false;
    return true;
  });
  const { rows, total, ls: current } = paginate(filtered, "adminUsers", 10);
  const body = rows.map((user) => {
    const self = state.user && user.id === state.user.id;
    const nextStatus = user.status === "ACTIVE" ? "DISABLED" : "ACTIVE";
    const actions = self
      ? `<span class="hint">当前账号请用右上角「修改密码」</span>`
      : `<button class="btn sm" type="button" data-action="admin-reset-password" data-id="${esc(user.id)}">重置密码</button>
         <button class="btn sm ${nextStatus === "DISABLED" ? "danger" : ""}" type="button" data-action="admin-toggle-status" data-id="${esc(user.id)}" data-status="${nextStatus}">${nextStatus === "DISABLED" ? "禁用" : "启用"}</button>`;
    return [
      td(`<span class="cell-title">${esc(user.display_name || user.email)}</span>${self ? ` <span class="badge outline">当前</span>` : ""}<div class="cell-sub">${esc(user.email)} · <span class="mono" data-full="${esc(user.id)}">${esc(String(user.id).slice(0, 8))}</span></div>`),
      td(badge(user.status)),
      td(user.is_platform_admin ? `<span class="badge ai">平台管理员</span>` : `<span class="hint">—</span>`),
      td(esc(fmtTime(user.created_at)), "col-optional"),
      td(esc(fmtTime(user.updated_at)), "col-optional"),
      td(`<div class="actions">${actions}</div>`, "right"),
    ];
  });
  const statuses = [...new Set(data.items.map((user) => user.status))];
  return `<div class="stack">
    <div class="card">
      <div class="card-head"><div><div class="card-title">用户</div><div class="card-sub">共 ${data.items.length} 个账号；禁用与重置密码会让目标旧会话立即失效</div></div><div class="right"><button class="btn sm" type="button" data-action="refresh">刷新</button></div></div>
      <div class="card-body tight">
        <div class="row" style="margin-bottom:8px">
          <input class="search" type="search" placeholder="搜索邮箱 / 名称 / ID" value="${esc(current.q)}" data-filter="adminUsers.q">
          <select class="filter-select" data-filter="adminUsers.status">
            <option value="">全部状态</option>
            ${statuses.map((status) => `<option value="${esc(status)}" ${current.status === status ? "selected" : ""}>${esc(status)}</option>`).join("")}
          </select>
        </div>
        ${table([th("用户"), th("状态"), th("平台角色"), th("创建时间", "col-optional"), th("更新时间", "col-optional"), th("", "right")], body, "没有匹配的用户。")}
        ${pager("adminUsers", total, current.page, current.size, filtered.length)}
      </div>
    </div>
  </div>`;
}

function openAdminResetPassword(id) {
  const user = ((state.adminUsers && state.adminUsers.items) || []).find((item) => item.id === id);
  openModal("重置用户密码", `
    <p>为 <b>${esc(user ? user.email : id)}</b> 设置新密码：</p>
    ${notice("warn", "重置后该用户的所有旧会话立即失效，需要用新密码重新登录；平台不会再次显示此密码。")}
    <label class="field"><span class="label">新密码<span class="req-badge">必填</span></span><input id="admin-reset-password" type="password" autocomplete="new-password" minlength="8" maxlength="256" placeholder="至少 8 个字符"></label>
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="button" data-action="do-admin-reset-password" data-id="${esc(id)}">确认重置</button>`);
}

async function applyAdminResetPassword(id, button) {
  const input = $("#admin-reset-password");
  const password = input ? input.value : "";
  if (password.length < 8) {
    toast("新密码至少需要 8 个字符", "warn");
    if (input) input.focus();
    return;
  }
  setBusy(button, true);
  try {
    await api(`/users/${id}/reset-password`, { method: "POST", body: { new_password: password } });
    closeModal();
    toast("密码已重置，目标用户旧会话已失效", "ok");
    await loadAdminUsers(true);
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function confirmAdminToggleStatus(id, status) {
  const user = ((state.adminUsers && state.adminUsers.items) || []).find((item) => item.id === id);
  const disabling = status === "DISABLED";
  openModal(disabling ? "禁用用户" : "启用用户", `
    <p>${disabling ? `禁用后 <b>${esc(user ? user.email : id)}</b> 将无法登录，且现有会话立即失效。` : `启用后 <b>${esc(user ? user.email : id)}</b> 可以重新登录（旧会话不会恢复）。`}</p>
    ${disabling ? notice("warn", "禁用不会删除用户的空间成员关系与历史记录；可随时重新启用。") : ""}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn ${disabling ? "danger" : "primary"}" type="button" data-action="do-admin-status" data-id="${esc(id)}" data-status="${esc(status)}">${disabling ? "确认禁用" : "确认启用"}</button>`);
}

async function applyAdminToggleStatus(id, status, button) {
  setBusy(button, true);
  try {
    await api(`/users/${id}/status`, { method: "PATCH", body: { status } });
    closeModal();
    toast(status === "DISABLED" ? "用户已禁用" : "用户已启用", "ok");
    await loadAdminUsers(true);
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function renderSystemSettings() {
  if (state.systemError) {
    return `<div class="card"><div class="card-head"><div><div class="card-title">系统配置</div><div class="card-sub">页面优先于 Helm / 环境变量</div></div><div class="right"><span class="badge err">读取失败</span></div></div>
      <div class="card-body">${notice("err", esc(state.systemError))}
        <div class="form-actions"><button class="btn" type="button" data-action="refresh">重试</button></div>
      </div></div>`;
  }
  const groups = (state.system && state.system.groups) || [];
  if (!groups.length) {
    return `${emptyState("暂无系统设置", "设置项由服务端定义；请刷新或检查数据库迁移 0008。", `<button class="btn" type="button" data-action="refresh">刷新</button>`)}`;
  }
  const intro = notice("info", "保存后立即生效，无需重启。读取顺序：<b>页面（数据库）</b> → 环境变量 / Helm 种子 → 默认值。密码与 API Key 只写不读，页面只显示“已设置”。");
  const mailReady = !!(state.system && state.system.mail_ready);
  const testResult = state.systemTest ? notice(state.systemTest.tone, esc(state.systemTest.message)) : "";
  const testCard = `<div class="card">
    <div class="card-head"><div><div class="card-title">测试邮件</div><div class="card-sub">使用已保存的 SMTP 设置发送一封测试邮件；每分钟最多 5 次</div></div><div class="right"><span class="badge ${mailReady ? "ok" : "muted"}">${mailReady ? "SMTP 就绪" : "SMTP 未就绪"}</span></div></div>
    <div class="card-body">
      ${testResult}
      ${mailReady ? "" : notice("warn", "host、发件人未配置或邮件被关闭时无法发送；邀请仍会返回链接。")}
      <form class="inline-form" data-form="system-test-email">
        <label class="field grow">收件人邮箱<input name="to" type="email" placeholder="ops@example.com" autocomplete="off" required ${mailReady ? "" : "disabled"}></label>
        <button class="btn primary" type="submit" ${mailReady ? "" : "disabled"}>发送测试邮件</button>
      </form>
      <p class="hint">测试失败时会返回 SMTP_NOT_CONFIGURED / SMTP_AUTH_FAILED / SMTP_CONNECT_FAILED / SMTP_TLS_FAILED 等错误码。</p>
    </div>
  </div>`;
  return `${intro}
    <form class="stack-form" data-form="system-settings">
      ${groups.map(renderSystemGroup).join("")}
      <div class="form-actions">
        <button class="btn primary" type="submit">保存设置</button>
        <button class="btn" type="button" data-action="refresh">撤销并刷新</button>
        <span class="hint">留空的密码 / API Key 表示保留已有值；需要删除请点“清除”。</span>
      </div>
    </form>
    ${testCard}`;
}

function renderSystemSettingsForbidden() {
  return `<div class="card">
    <div class="card-head"><div><div class="card-title">系统配置</div><div class="card-sub">仅平台管理员可访问</div></div><div class="right"><span class="badge err">403</span></div></div>
    <div class="card-body">${notice("err", "当前账号不是平台管理员，无法查看或修改 SMTP、publicURL 与 AI 设置。请联系管理员授权。")}</div>
  </div>`;
}

async function loadSystemSettings() {
  state.systemError = "";
  state.systemTest = null;
  state.systemAITest = null;
  try {
    state.system = await api("/system/settings");
  } catch (err) {
    state.system = null;
    state.systemError = err.message;
  }
}

function collectSystemSettings(form) {
  const values = {};
  const groups = (state.system && state.system.groups) || [];
  for (const group of groups) {
    for (const item of group.items || []) {
      const input = field(form, item.key);
      if (!input) continue;
      if (item.secret) {
        // secret 留空=不修改，只有输入了新值才提交。
        if (input.value !== "") values[item.key] = input.value;
      } else if (item.type === "boolean") {
        const current = item.value === "true";
        if (input.checked !== current) values[item.key] = input.checked ? "true" : "false";
      } else {
        const current = item.value == null ? "" : String(item.value);
        if (input.value.trim() !== current) values[item.key] = input.value.trim();
      }
    }
  }
  return { values };
}

function applySystemResponse(data) {
  if (!data) return;
  state.system = {
    groups: data.groups || [],
    mail_ready: !!data.mail_ready,
    ai_ready: !!data.ai_ready,
  };
  state.systemError = "";
}

async function submitSystemSettings(form) {
  const payload = collectSystemSettings(form);
  if (!Object.keys(payload.values).length) {
    toast("没有变更", "ok");
    return;
  }
  const data = await api("/system/settings", { method: "PUT", body: payload });
  applySystemResponse(data);
  state.systemTest = null;
  state.systemAITest = null;
  renderCurrent();
  const count = (data.updated || []).length;
  toast(count ? `已保存 ${count} 项设置` : "没有变更", "ok");
}

function confirmSystemClear(key) {
  const item = systemItem(key);
  if (!item) return;
  openModal(`清除 ${item.label}`, `<p>清除后该项在页面显示“未设置”，并且不会自动回退到环境变量。如需使用环境变量，请删除数据库中的对应记录。</p>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-system-clear" data-key="${esc(key)}">确认清除</button>`);
}

async function clearSystemSetting(key) {
  const data = await api("/system/settings", { method: "PUT", body: { clear: [key] } });
  closeModal();
  applySystemResponse(data);
  state.systemTest = null;
  renderCurrent();
  toast("已清除", "ok");
}

async function submitSystemTestAI(button) {
  state.systemAITest = { tone: "info", message: "正在测试 AI 连接…" };
  renderCurrent();
  const btn = button && button.isConnected ? button : null;
  if (btn) setBusy(btn, true);
  try {
    const data = await api("/system/settings/test-ai", { method: "POST", body: {} });
    state.systemAITest = { tone: "ok", message: `AI 连接正常：${data.provider || "openai-compatible"} / ${data.model || ""}（已通过最小补全验证）` };
    toast("AI 连接测试通过", "ok");
  } catch (err) {
    state.systemAITest = { tone: "err", message: `AI 连接测试失败：${err.message}${err.code ? `（${err.code}）` : ""}` };
    toast(err.message, "err");
  } finally {
    renderCurrent();
  }
}

async function submitSystemTestEmail(form) {
  const to = field(form, "to").value.trim();
  try {
    const data = await api("/system/settings/test-email", { method: "POST", body: { to } });
    state.systemTest = { tone: "ok", message: `测试邮件已发送到 ${data.to || to}` };
    renderCurrent();
    toast("测试邮件已发送", "ok");
  } catch (err) {
    state.systemTest = { tone: "err", message: `${err.message}${err.code ? `（${err.code}）` : ""}` };
    renderCurrent();
    toast(err.message, "err");
  }
}

// ---------- 平台升级（P1-lite） ----------
async function loadSelf() {
  state.selfError = "";
  try {
    state.self = await api("/self");
  } catch (err) {
    state.self = null;
    state.selfError = err.message;
  }
  try {
    const data = await api("/self/upgrades");
    state.selfUpgrades = data.items || [];
  } catch {
    state.selfUpgrades = [];
  }
}

function renderPlatformForbidden() {
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">平台升级</div><div class="card-sub">仅平台管理员可访问</div></div><div class="right"><span class="badge err">403</span></div></div>
      <div class="card-body">${notice("err", "当前账号不是平台管理员，无法查看或执行平台自升级。请联系管理员使用 self-upgrade grant 授权。")}</div>
    </div>`;
}

function renderPlatform() {
  if (state.selfError) {
    return `<div class="card"><div class="card-body">${notice("err", "读取平台状态失败：" + esc(state.selfError))}</div></div>`;
  }
  const info = state.self || {};
  const active = info.active_upgrade || null;
  const running = !!(active && ["APPROVED", "RUNNING"].includes(active.status));
  const canPlan = !!(info.enabled && info.available && !running);
  const images = info.images || {};
  const recent = info.recent_upgrade || null;

  const current = `<div class="card">
      <div class="card-head">
        <div><div class="card-title">当前平台</div><div class="card-sub">${esc(info.namespace || "—")} / ${esc(info.deployment || "—")}</div></div>
        <div class="right"><span class="badge ${info.healthy ? "ok" : "warn"}">${info.healthy ? "Ready" : "未就绪"}</span></div>
      </div>
      <div class="card-body">
        <div class="summary-list">
          <div class="summary-row"><b>migrate image</b><span class="mono">${esc(images.migrate || "—")}</span></div>
          <div class="summary-row"><b>control-plane image</b><span class="mono">${esc(images.control_plane || "—")}</span></div>
          <div class="summary-row"><b>两镜像一致</b><span>${images.same ? '<span class="badge ok">是</span>' : (info.available ? '<span class="badge err">否，P1-lite 不可用</span>' : '<span class="badge muted">—</span>')}</span></div>
          <div class="summary-row"><b>副本 / Ready</b><span>${esc(info.replicas ?? "—")} / ${esc(info.ready_replicas ?? "—")}</span></div>
          <div class="summary-row"><b>Generation</b><span class="mono">${esc(info.observed_generation ?? "—")} / ${esc(info.generation ?? "—")}</span></div>
          <div class="summary-row"><b>镜像仓库</b><span class="mono">${esc(info.repository || "—")}</span></div>
          <div class="summary-row"><b>最近升级</b><span>${recent ? `${badge(recent.status)} <span class="mono">${esc(fmtTime(recent.created_at))}</span>` : "暂无"}</span></div>
        </div>
        ${info.message ? notice("warn", esc(info.message)) : ""}
      </div>
    </div>`;

  const warn = notice("warn", "本页只替换 migrate 与 control-plane 两个 image，不改副本/资源/Env/探针/Ingress；结构变更请用 Helm。注意：Helm 升级会覆盖镜像。0.1.4 起可在页面自升级；0.1.3 及更早（尤其私有仓库）必须先 helm upgrade 到 0.1.4。");
  const securityWarn = notice("warn", "安全边界：dispatcher 的 create jobs 仍是高权限，可间接运行任意镜像/引用 SA 或 Secret；生产请启用 PSA restricted、准入策略（jobPolicy）、NetworkPolicy，并对 create jobs 做审计告警。当前没有独立 audience 的 projected token。");

  const planForm = `<div class="card">
      <div class="card-head"><div><div class="card-title">新版本</div><div class="card-sub">只接受同仓库 digest：${esc(info.repository || "repo")}@sha256:&lt;64hex&gt;</div></div></div>
      <div class="card-body">
        ${warn}
        ${securityWarn}
        <form class="stack-form" data-form="self-plan">
          <label class="field">目标镜像 digest
            <input name="image" class="input mono" placeholder="${esc(info.repository || "registry/repo")}@sha256:..." autocomplete="off" required ${canPlan ? "" : "disabled"}>
          </label>
          <label class="field">原因（选填）
            <input name="reason" class="input" maxlength="200" placeholder="例如：修复登录会话 bug" ${canPlan ? "" : "disabled"}>
          </label>
          <div class="form-actions">
            <button class="btn primary" type="submit" ${canPlan ? "" : "disabled"}>生成计划</button>
            ${running ? '<span class="badge warn">已有进行中的升级</span>' : ""}
            ${!info.enabled ? '<span class="badge muted">开关未启用</span>' : ""}
            ${info.enabled && !info.available ? '<span class="badge err">无 in-cluster 凭据</span>' : ""}
          </div>
        </form>
      </div>
    </div>`;

  const planBox = active ? renderSelfActive(active) : "";
  const history = renderSelfHistory();
  return `${current}${planForm}${planBox}${history}`;
}

function renderSelfActive(upgrade) {
  const status = upgrade.status;
  const plan = status === "PENDING_CONFIRM";
  const timeline = [
    ["创建", fmtTime(upgrade.created_at)],
    ["过期", fmtTime(upgrade.expires_at)],
    ["开始", upgrade.started_at ? fmtTime(upgrade.started_at) : "—"],
    ["结束", upgrade.finished_at ? fmtTime(upgrade.finished_at) : "—"],
  ];
  const rows = timeline.map(([key, value]) => `<div class="summary-row"><b>${esc(key)}</b><span>${esc(value)}</span></div>`).join("");
  const head = `<div class="card-head">
      <div><div class="card-title">${plan ? "待确认计划" : "升级进行中"}</div><div class="card-sub">${esc(upgrade.namespace)} / ${esc(upgrade.deployment_name)}</div></div>
      <div class="right">${badge(status)}</div>
    </div>`;
  const compare = `<div class="card-body">
      <div class="summary-list">
        <div class="summary-row"><b>from</b><span class="mono">${esc(upgrade.from_image)}</span></div>
        <div class="summary-row"><b>to</b><span class="mono">${esc(upgrade.to_image)}</span></div>
        <div class="summary-row"><b>plan hash</b><span class="plan-hash">${esc(upgrade.plan_hash)}</span></div>
        ${rows}
        ${upgrade.job_name ? `<div class="summary-row"><b>Job</b><span class="mono">${esc(upgrade.job_name)}</span></div>` : ""}
        ${upgrade.error_code ? `<div class="summary-row"><b>错误码</b><span><span class="badge err">${esc(upgrade.error_code)}</span> ${esc(upgrade.error_detail || "")}</span></div>` : ""}
      </div>
      ${upgrade.job_name ? `<p class="hint">查看日志：<code class="mono">${esc(selfLogHint(upgrade))}</code></p>` : ""}
    </div>`;

  if (plan) {
    return `<div class="card">
      ${head}
      ${compare}
      <div class="card-body">
        <p class="hint">计划剩余有效时间：<b id="self-countdown">—</b></p>
        <form class="stack-form" data-form="self-confirm" data-id="${esc(upgrade.id)}" data-plan-hash="${esc(upgrade.plan_hash)}">
          <label class="check-field"><input type="checkbox" name="migration_ack" required> 我已阅读迁移风险：换镜像会触发 migrate initContainer，数据库 schema 会前滚且不自动回滚</label>
          <label class="field">备份单号 / pg_dump 位置（可空，留空视为未备份）
            <input name="backup_ref" class="input mono" maxlength="200" placeholder="例如：pgdump-20261220-1530">
          </label>
          <label class="field">输入 UPGRADE 确认
            <input name="confirm_text" class="input mono" autocomplete="off" placeholder="UPGRADE" required>
          </label>
          <div class="form-actions">
            <button id="self-confirm-btn" class="btn primary" type="submit">确认并创建升级 Job</button>
            <button class="btn danger" type="button" data-action="self-abort" data-id="${esc(upgrade.id)}">中止计划</button>
          </div>
        </form>
      </div>
    </div>`;
  }
  return `<div class="card">
      ${head}
      ${compare}
      <div class="card-body">
        ${notice("info", "Job 已创建，正在轮询 rollout 与 /readyz。失败会自动回滚镜像；请勿在此期间执行 Helm 升级。")}
        ${status === "APPROVED" ? `<button class="btn danger" type="button" data-action="self-abort" data-id="${esc(upgrade.id)}">中止（Job 可能已启动）</button>` : ""}
      </div>
    </div>`;
}

function renderSelfHistory() {
  const items = state.selfUpgrades || [];
  const rows = items.map((item) => [
    td(esc(fmtTime(item.created_at))),
    td(badge(item.status)),
    td(`${truncHtml(item.from_image, 34)}<div class="cell-sub mono">${truncHtml(item.to_image, 34, "")}</div>`),
    td(esc(item.job_name || "—"), "col-optional mono"),
    td(esc(item.error_code || "—"), "col-optional"),
  ]);
  return `<div class="card">
      <div class="card-head"><div><div class="card-title">升级历史</div><div class="card-sub">最近 50 条 system_upgrade</div></div><div class="right"><span class="badge outline">${items.length} 条</span></div></div>
      <div class="card-body tight">${table([th("时间"), th("状态"), th("from → to"), th("Job", "col-optional"), th("错误码", "col-optional")], rows, "暂无升级记录。")}</div>
    </div>`;
}

function selfLogHint(upgrade) {
  return `kubectl -n ${upgrade.namespace} logs job/${upgrade.job_name}`;
}

function startSelfCountdown() {
  if (state.selfCountdown) { clearInterval(state.selfCountdown); state.selfCountdown = null; }
  const node = $("#self-countdown");
  const active = state.self && state.self.active_upgrade;
  if (!node || !active || active.status !== "PENDING_CONFIRM") return;
  const tick = () => {
    const left = Math.floor((new Date(active.expires_at).getTime() - Date.now()) / 1000);
    if (left <= 0) {
      node.textContent = "已过期";
      node.classList.add("expired");
      const button = $("#self-confirm-btn");
      if (button) button.disabled = true;
      clearInterval(state.selfCountdown);
      state.selfCountdown = null;
      return;
    }
    const min = Math.floor(left / 60);
    node.textContent = `${min}m ${String(left % 60).padStart(2, "0")}s`;
  };
  tick();
  state.selfCountdown = setInterval(tick, 1000);
}

function scheduleSelfPoll() {
  if (state.selfTimer) clearTimeout(state.selfTimer);
  state.selfTimer = setTimeout(async () => {
    state.selfTimer = null;
    if (state.route.name !== "settings" || state.route.tab !== "platform") return;
    try {
      await loadSelf();
      renderCurrent();
    } catch (err) {
      toast(err.message, "err");
    }
  }, 2000);
}

async function submitSelfPlan(form) {
  const image = field(form, "image").value.trim();
  const reason = field(form, "reason").value.trim();
  await api("/self/upgrades/plan", { method: "POST", body: { image, reason } });
  toast("计划已生成，请确认", "ok");
  await loadSelf();
  renderCurrent();
}

async function submitSelfConfirm(form) {
  const id = form.dataset.id;
  const planHash = form.dataset.planHash;
  const confirmText = field(form, "confirm_text").value.trim();
  const ack = field(form, "migration_ack").checked;
  const backupRef = field(form, "backup_ref").value.trim();
  if (!ack) {
    toast("必须勾选迁移风险确认", "err");
    return;
  }
  if (confirmText !== "UPGRADE") {
    toast("请输入 UPGRADE 确认", "err");
    return;
  }
  await api(`/self/upgrades/${id}/confirm`, {
    method: "POST",
    body: { plan_hash: planHash, confirm_text: confirmText, migration_ack: ack, backup_ref: backupRef },
  });
  toast("升级 Job 已创建", "ok");
  await loadSelf();
  renderCurrent();
}

async function abortSelfUpgrade(id) {
  if (!window.confirm("确认中止该升级计划？")) return;
  await api(`/self/upgrades/${id}/abort`, { method: "POST" });
  toast("计划已中止", "ok");
  await loadSelf();
  renderCurrent();
}

// ---------- 抽屉与弹窗 ----------
// 焦点管理：打开时聚焦弹层内首个可交互元素，Tab 限制在弹层内，关闭后恢复原焦点。
const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';
let focusStack = [];

function dialogRoot() {
  const modal = $("#modal-root");
  if (modal && modal.children.length) return modal;
  const drawer = $("#drawer-root");
  if (drawer && drawer.children.length) return drawer;
  return null;
}

function visibleFocusables(root) {
  return [...root.querySelectorAll(FOCUSABLE)].filter((node) => node.offsetWidth || node.offsetHeight || node.getClientRects().length);
}

function rememberFocus() {
  focusStack.push(document.activeElement instanceof HTMLElement ? document.activeElement : null);
}

function restoreFocus() {
  const node = focusStack.pop();
  if (node && node.isConnected && typeof node.focus === "function") node.focus();
}

function focusDialog(root) {
  const panel = root.querySelector('[role="dialog"]') || root;
  const body = panel.querySelector(".modal-body, .drawer-body") || panel;
  const nodes = visibleFocusables(body);
  const first = panel.querySelector("[data-autofocus]") || nodes[0] || panel;
  if (!panel.hasAttribute("tabindex")) panel.setAttribute("tabindex", "-1");
  first.focus();
}

function trapDialogFocus(event) {
  if (event.key !== "Tab") return;
  const root = dialogRoot();
  if (!root) return;
  const nodes = visibleFocusables(root);
  if (!nodes.length) return;
  const first = nodes[0];
  const last = nodes[nodes.length - 1];
  if (event.shiftKey && (document.activeElement === first || !root.contains(document.activeElement))) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    first.focus();
  }
}

function openDrawer(title, sub, body, footer) {
  rememberFocus();
  $("#drawer-root").innerHTML = `<div class="drawer">
    <div class="drawer-scrim" data-action="close-drawer"></div>
    <div class="drawer-panel" role="dialog" aria-modal="true" aria-label="${esc(title)}">
      <div class="drawer-head">
        <div><h3>${esc(title)}</h3><p>${esc(sub)}</p></div>
        <button class="icon-btn" type="button" data-action="close-drawer" aria-label="关闭">×</button>
      </div>
      <div class="drawer-body">${body}</div>
      <div class="drawer-foot">${footer}</div>
    </div>
  </div>`;
  focusDialog($("#drawer-root"));
}

function closeDrawer() {
  const root = $("#drawer-root");
  if (!root || !root.children.length) return;
  root.replaceChildren();
  restoreFocus();
}

function openModal(title, body, footer) {
  rememberFocus();
  $("#modal-root").innerHTML = `<div class="modal">
    <div class="modal-scrim" data-action="close-modal"></div>
    <div class="modal-panel" role="dialog" aria-modal="true" aria-label="${esc(title)}">
      <div class="modal-head"><h3>${esc(title)}</h3><button class="icon-btn" type="button" data-action="close-modal" aria-label="关闭">×</button></div>
      <div class="modal-body">${body}</div>
      <div class="modal-foot">${footer}</div>
    </div>
  </div>`;
  focusDialog($("#modal-root"));
}

function closeModal() {
  const root = $("#modal-root");
  if (!root || !root.children.length) return;
  root.replaceChildren();
  state.runnerTokenSecret = null;
  state.agentTokenSecret = null;
  restoreFocus();
}

function toggleBlocks(selector, attribute, value) {
  for (const node of $$(selector)) node.hidden = node.dataset[attribute] !== value;
}

// ---------- 创建表单 ----------
function openProjectDrawer() {
  const sourceCreds = sourceCredentials();
  const regCreds = registryCredentials();
  const targets = state.targets;
  const first = sourceCreds[0];
  const target = targets[0];
  if (!sourceCreds.length) {
    openDrawer("新建项目", "项目需要绑定一个只读代码源凭证", `
      ${emptyState("还没有代码源凭证", "GitHub、自建 GitLab 或 SSH 只读凭证都可以；也可以先用内置示例项目。", `<a class="btn primary" href="#/resources/credentials">连接代码源</a>`)}
      <div class="form-actions"><a class="btn" href="#/start">先用示例项目</a></div>`, `
      <button class="btn" type="button" data-action="close-drawer">关闭</button>`);
    return;
  }
  openDrawer("新建项目", "3 组字段；自动探测分支、Dockerfile 与端口，高级项默认收起", `
    <form id="drawer-form" data-form="project" class="stack-form">
      <div class="form-section">
        <div class="form-section-title">1 · 代码来源</div>
        <div class="form-grid">
          <label class="field">源码凭证<select name="credential_id" data-project-cred required>
            ${sourceCreds.map((cred) => `<option value="${cred.id}" data-kind="${credentialProviderOf(cred)}" title="${esc(cred.fingerprint || "")}" ${first && cred.id === first.id ? "selected" : ""}>${esc(credentialProviderLabel(cred))} · ${esc(cred.fingerprint.slice(0, 10))}</option>`).join("")}
          </select></label>
          <label class="field"><span class="label">仓库 / 路径<span class="req-badge">必填</span></span><span class="tip" title="GitHub 填 owner/repo；GitLab 填 group/project；SSH 填服务器目录。">?</span>
            <input name="repo" placeholder="${first && first.type === "ssh" ? "/srv/repos/demo" : "acme/demo-node"}" required>
          </label>
          <label class="field" data-project-field="gitlab">GitLab 地址
            <input name="gitlab_endpoint" value="${esc(first && first.type === "gitlab" ? first.base_url || "" : "")}" placeholder="https://gitlab.example.com">
          </label>
          <label class="field" data-project-field="ssh">SSH 主机[:端口]
            <input name="ssh_host" placeholder="git.example.com:22">
          </label>
        </div>
        <div class="form-actions">
          <button class="btn" type="button" data-action="project-detect">自动探测分支 / Dockerfile</button>
          <div id="project-detect-result" class="row"></div>
        </div>
      </div>

      <div class="form-section">
        <div class="form-section-title">2 · 项目信息</div>
        <div class="form-grid">
          <label class="field">项目名称<input name="name" placeholder="demo-app" required></label>
          <label class="field">分支<span class="tip" title="默认使用仓库默认分支；探测后可确认。">?</span><input name="default_branch" value="main"></label>
          <label class="field">Dockerfile 路径<input name="dockerfile_path" value="Dockerfile"></label>
          <div class="field"><span class="label">探测结果</span><div id="project-detect-pills" class="demo-facts"><span>尚未探测</span></div></div>
        </div>
      </div>

      <div class="form-section">
        <div class="form-section-title">3 · 部署目标</div>
        <div class="form-grid">
          <label class="field">K8s target<select name="target_id">
            <option value="">稍后绑定</option>
            ${targets.map((item) => `<option value="${item.id}" ${target && item.id === target.id ? "selected" : ""}>${esc(item.name)} · ${esc(item.namespace)}</option>`).join("")}
          </select></label>
          <div class="field"><span class="label">Namespace</span><div class="hint">${target ? `来自 target：${esc(target.namespace)}` : "添加 target 后自动带出推荐 namespace"}</div></div>
        </div>
        <details class="advanced">
          <summary>高级：镜像仓库与命名</summary>
          <div class="advanced-body">
            <div class="form-grid">
              <label class="field">Harbor 凭证<select name="registry_credential_id">
                <option value="">不设置</option>
                ${regCreds.map((cred) => `<option value="${cred.id}" title="${esc(cred.fingerprint || "")}" ${regCreds.length === 1 ? "selected" : ""}>${esc(cred.fingerprint.slice(0, 10))}</option>`).join("")}
              </select></label>
              <label class="field">镜像仓库<input name="image_repository" placeholder="team/demo-app"></label>
            </div>
          </div>
        </details>
      </div>
    </form>`, `
    <button class="btn" type="button" data-action="close-drawer">取消</button>
    <button class="btn" type="button" data-action="project-recommend">使用推荐配置</button>
    <button class="btn primary" type="submit" form="drawer-form">校验并创建</button>`);
  syncProjectSourceFields();
}

function syncProjectSourceFields() {
  const form = $("#drawer-form");
  if (!form || form.dataset.form !== "project") return;
  const select = form.credential_id;
  if (!select) return;
  const option = select.options[select.selectedIndex];
  const kind = option ? option.dataset.kind : "";
  const cred = state.creds.find((item) => item.id === select.value);
  for (const node of $$("[data-project-field]", form)) {
    const fieldName = node.dataset.projectField;
    node.hidden = fieldName === "gitlab" ? kind !== "gitlab" : fieldName === "ssh" ? kind !== "ssh" : false;
  }
  const repo = field(form, "repo");
  if (repo) repo.placeholder = kind === "ssh" ? "/srv/repos/demo" : kind === "gitlab" ? "group/demo-node" : "acme/demo-node";
  const endpoint = field(form, "gitlab_endpoint");
  if (endpoint && kind === "gitlab" && !endpoint.value && cred && cred.base_url) endpoint.value = cred.base_url;
}

async function detectProject(button) {
  const form = $("#drawer-form");
  if (!form) return;
  const credentialID = field(form, "credential_id").value;
  const repo = field(form, "repo").value.trim();
  if (!repo) {
    toast("先填写仓库或路径再探测", "warn");
    return;
  }
  const cred = state.creds.find((item) => item.id === credentialID);
  const kind = cred ? { git: "github", gitlab: "gitlab", ssh: "ssh_path" }[cred.type] : "";
  setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/detect`, {
      method: "POST",
      body: {
        credential_id: credentialID,
        repo,
        dockerfile_path: field(form, "dockerfile_path").value.trim(),
        source_kind: kind === "ssh_path" ? "ssh_path" : kind,
        endpoint: kind === "gitlab" ? field(form, "gitlab_endpoint").value.trim() : kind === "ssh_path" ? field(form, "ssh_host").value.trim() : "",
        ref: field(form, "default_branch").dataset.touched ? field(form, "default_branch").value.trim() : "",
      },
    });
    if (!field(form, "name").value.trim()) field(form, "name").value = data.name || "";
    if (data.default_branch) field(form, "default_branch").value = data.default_branch;
    if (data.dockerfile_path) field(form, "dockerfile_path").value = data.dockerfile_path;
    const pills = [];
    pills.push(`<span>${data.dockerfile_found ? "Dockerfile 已找到" : "未找到 Dockerfile"}</span>`);
    if (data.expose_ports && data.expose_ports.length) pills.push(`<span>EXPOSE ${data.expose_ports.join(", ")}</span>`);
    pills.push(`<span>分支 ${esc(data.default_branch)}</span>`);
    const node = $("#project-detect-pills");
    if (node) node.innerHTML = pills.join("");
    const result = $("#project-detect-result");
    if (result) result.innerHTML = `<span class="badge ${data.dockerfile_found ? "ok" : "warn"}">${data.dockerfile_found ? "探测通过" : "Dockerfile 未找到"}</span><span class="hint">项目名与分支已自动填好；端口 ${esc(data.port)}（${esc(data.port_source)}）</span>`;
    toast("探测完成", data.dockerfile_found ? "ok" : "warn");
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

function recommendProjectForm() {
  const form = $("#drawer-form");
  if (!form) return;
  const repo = field(form, "repo").value.trim();
  const base = repo.split("/").filter(Boolean).pop() || "demo-app";
  const slug = base.toLowerCase().replace(/\.git$/, "").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") || "demo-app";
  if (!field(form, "name").value.trim()) field(form, "name").value = slug;
  if (!field(form, "default_branch").value.trim()) field(form, "default_branch").value = "main";
  if (!field(form, "dockerfile_path").value.trim()) field(form, "dockerfile_path").value = "Dockerfile";
  if (!field(form, "target_id").value && state.targets.length) field(form, "target_id").value = state.targets[0].id;
  const registry = field(form, "registry_credential_id");
  if (registry && !registry.value && registryCredentials().length === 1) registry.value = registryCredentials()[0].id;
  toast("已填入推荐值，未覆盖你已修改的字段", "ok");
}

function credentialStepList(items) {
  return items.map((item, index) => `<div class="cred-step"><span class="n">${index + 1}</span><div>${item}</div></div>`).join("");
}

function credentialTestBox() {
  const result = state.credentialTest;
  if (!result) return `<div id="cred-test-slot"></div>`;
  let inner = "";
  if (result.ok) {
    inner = `<div class="test-result ok"><b>连接成功</b> · ${result.latency_ms}ms · 可读取 ${result.repo_count} 个仓库${result.default_branch ? ` · 默认分支 ${esc(result.default_branch)}` : ""}${result.dockerfile_found ? " · 找到 Dockerfile" : ""}. ${esc(result.message || "")}</div>`;
  } else {
    inner = `<div class="test-result err"><b>${esc(errorTitle(result.code))}</b> · <span class="code">${esc(result.code || "CONNECTION_FAILED")}</span><div>${esc(result.message || "连接失败")}</div><button class="help-inline-link" type="button" data-action="open-help" data-tab="error" data-code="${esc(result.code || "")}">这是什么 / 怎么解决</button></div>`;
  }
  return `<div id="cred-test-slot">${inner}</div>`;
}

function openCredentialWizard(provider = "github", generated = null) {
  const meta = CREDENTIAL_PROVIDERS.find((item) => item.key === provider) || CREDENTIAL_PROVIDERS[0];
  let body = "";
  let footer = "";
  if (provider === "github") {
    body = `<div class="notice info">只需 <b>Contents: Read</b>；不需要 OAuth。后续可选 OAuth，但 MVP 用 PAT 权限更小、可随时撤销。</div>
      ${credentialStepList([
        `打开深链 <a href="https://github.com/settings/personal-access-tokens/new" target="_blank" rel="noopener noreferrer">github.com/settings/personal-access-tokens/new</a>（或 Settings → Developer settings → Personal access tokens → Fine-grained tokens）。`,
        `Token name 填 <code>fast-cicd-readonly</code>；Repository access 选 <b>Only select repositories</b>，只勾选目标仓库。`,
        `Repository permissions → <b>Contents: Read-only</b>；Metadata 自动只读；不要勾 Actions / Secrets / Administration。`,
        `Generate token 后复制 <code>github_pat_</code> 开头的字符串（只显示一次）；<code>ghp_</code> 是 classic token，建议重生成。`,
      ])}
      <form id="cred-wizard-form" data-form="credential" data-provider="github" class="stack-form">
        <label class="field">Fine-grained token<span class="tip" title="以 github_pat_ 开头。仅需 Contents: Read，不要使用带 repo 全权限的 classic token。">?</span>
          <input name="token" type="password" autocomplete="off" placeholder="github_pat_••••" required>
        </label>
        <label class="field">仓库（owner/repo，可选但推荐）<input name="repo" placeholder="acme/demo-node"></label>
        <label class="field">可见性
          ${visibilitySelect()}
          <span class="secret-note">仅本人：只有你能在项目里选择；空间共享：空间内 member 及以上可使用。</span>
        </label>
        <input type="hidden" name="base_url" value="">
        ${credentialTestBox()}
      </form>`;
    footer = `<button class="btn" type="button" data-action="close-drawer">取消</button>
      <button class="btn" type="button" data-action="credential-test" data-provider="github">测试连接</button>
      <button class="btn primary" type="submit" form="cred-wizard-form">保存凭证</button>`;
  } else if (provider === "gitlab") {
    body = `<div class="notice info">不需要 OAuth，也不需要管理员账号。Project Token 权限最小；同群组多仓库可用 Group Token。</div>
      ${credentialStepList([
        `先填实例根地址：包含 <code>https://</code>，不要以 <code>/</code> 结尾，集群内需能解析。`,
        `Project Token 深链：<code>{base}/&lt;group&gt;/&lt;project&gt;/-/settings/access_tokens</code>；Group：<code>{base}/groups/&lt;group&gt;/-/settings/access_tokens</code>；Personal：<code>{base}/-/user_settings/personal_access_tokens</code>。 <button class="help-inline-link" type="button" data-action="gitlab-token-link">按当前地址打开</button>`,
        `角色选 <b>Reporter</b>；scope 必须勾 <code>read_repository</code>，需要读分支/项目信息时加 <code>read_api</code>；不要 <code>write_repository</code> 或 <code>api</code>。`,
        `生成后复制 <code>glpat-</code> 开头的 token（只显示一次）。`,
      ])}
      <form id="cred-wizard-form" data-form="credential" data-provider="gitlab" class="stack-form">
        <label class="field">GitLab 地址<span class="tip" title="自建实例根地址，包含 http/https，不要以 / 结尾。集群内需能解析并访问。">?</span>
          <input name="base_url" placeholder="https://gitlab.example.com" required>
        </label>
        <label class="field">Token 类型
          <select name="token_kind"><option value="gitlab_project_token">Project Access Token（推荐）</option><option value="gitlab_group_token">Group Access Token</option><option value="gitlab_personal_token">Personal Access Token（临时验证）</option></select>
        </label>
        <label class="field">项目路径（group/project，可选但推荐）<input name="repo" placeholder="platform/demo-node"></label>
        <label class="field">Access Token<span class="tip" title="以 glpat- 开头。至少需要 read_repository；需要读 API 时加 read_api。">?</span>
          <input name="token" type="password" autocomplete="off" placeholder="glpat-••••" required>
        </label>
        <label class="field">可见性
          ${visibilitySelect()}
        </label>
        ${credentialTestBox()}
      </form>`;
    footer = `<button class="btn" type="button" data-action="close-drawer">取消</button>
      <button class="btn" type="button" data-action="credential-test" data-provider="gitlab">测试连接</button>
      <button class="btn primary" type="submit" form="cred-wizard-form">保存凭证</button>`;
  } else {
    const saved = generated || state.generatedSSH;
    body = `<div class="notice info">私钥由平台生成或你粘贴，均只写不回读；公钥只读，不能推送。主机会校验 known_hosts 指纹，不跳过校验。</div>
      ${credentialStepList([
        `生成密钥或粘贴已有只读私钥；GitHub 仓库 → Settings → Deploy keys，GitLab 项目 → Settings → Repository → Deploy keys。`,
        `只勾选读权限，不要勾 write access；仓库地址使用 <code>git@host:group/repo.git</code> 或 <code>ssh://git@host:2222/group/repo.git</code>。`,
        `粘贴 known_hosts（或 <code>ssh-keyscan host</code> 的输出）后测试连接；失败按错误码处理，不无限重试。`,
      ])}
      ${saved ? `<div class="test-result ok"><b>已生成只读密钥</b><div class="mono mono-wrap">${esc(saved.public_key)}</div><div class="secret-note">指纹 ${esc(saved.fingerprint)} · 凭证 <span data-full="${esc(saved.credential_id)}">${esc(saved.credential_id.slice(0, 8))}</span>；私钥已加密保存，不会再次显示。</div></div>` : ""}
      <form id="cred-wizard-form" data-form="credential" data-provider="ssh" class="stack-form">
        <input type="hidden" name="credential_id" value="${saved ? esc(saved.credential_id) : ""}">
        <div class="form-grid">
          <label class="field">用户名<input name="username" value="git" placeholder="git"></label>
          <label class="field">主机（host[:port]）<input name="host" placeholder="git.example.com:22" required></label>
        </div>
        <label class="field">known_hosts 条目<span class="tip" title="必填。用 ssh-keyscan git.example.com 获取；平台会校验主机指纹，拒绝跳过校验。">?</span>
          <textarea name="known_hosts" rows="2" placeholder="git.example.com ssh-ed25519 AAAA..."></textarea>
        </label>
        ${saved ? `<input type="hidden" name="private_key" value="">` : `<label class="field">私钥（只写不读）<textarea name="private_key" rows="6" placeholder="粘贴 SSH 私钥（OpenSSH / PEM）"></textarea></label>`}
        <label class="field">可见性
          ${visibilitySelect()}
          ${saved ? `<span class="secret-note">密钥已保存；测试通过后可直接关闭。</span>` : ""}
        </label>
        ${credentialTestBox()}
      </form>`;
    footer = saved
      ? `<button class="btn" type="button" data-action="close-drawer">完成</button>
        <button class="btn primary" type="button" data-action="credential-test" data-provider="ssh">测试已保存凭证</button>`
      : `<button class="btn" type="button" data-action="close-drawer">取消</button>
        <button class="btn" type="button" data-action="ssh-generate">生成只读密钥</button>
        <button class="btn" type="button" data-action="credential-test" data-provider="ssh">测试连接</button>
        <button class="btn primary" type="submit" form="cred-wizard-form">保存凭证</button>`;
  }
  openDrawer(`连接 ${meta.title}`, meta.sub + " · 只读接入，密钥只写不回读", body, footer);
}

function openCredentialDrawer(type = "") {
  const preferred = type || "registry";
  openDrawer("其他凭证类型", "镜像仓库、BuildKit secret 与 K8s 凭证；代码源请使用 provider 向导", `
    <form id="drawer-form" data-form="credential" class="stack-form">
      <div class="form-grid">
        <label class="field">类型<select name="type" data-cred-type>
          <option value="registry" ${preferred === "registry" ? "selected" : ""}>registry（镜像仓库）</option>
          <option value="kubeconfig" ${preferred === "kubeconfig" ? "selected" : ""}>kubeconfig</option>
          <option value="sa_token" ${preferred === "sa_token" ? "selected" : ""}>ServiceAccount token</option>
          <option value="build_secret" ${preferred === "build_secret" ? "selected" : ""}>build_secret</option>
        </select></label>
        <label class="field">可见性${visibilitySelect()}</label>
      </div>

      <div data-cred="registry">
        <div class="form-grid">
          <label class="field"><span class="label">Registry 主机<span class="req-badge">必填</span></span><input name="registry" placeholder="harbor.example.com" required></label>
          <label class="field">用户名<input name="registry_username" autocomplete="off"></label>
          <label class="field wide"><span class="label">密码<span class="req-badge">必填</span></span><input name="registry_password" type="password" autocomplete="new-password" required></label>
        </div>
      </div>
      <div data-cred="kubeconfig" hidden>
        <label class="field"><span class="label">kubeconfig<span class="req-badge">必填</span></span><textarea name="kubeconfig" rows="8" required></textarea></label>
      </div>
      <div data-cred="sa_token" hidden>
        <div class="form-grid">
          <label class="field"><span class="label">API Server<span class="req-badge">必填</span></span><input name="api_server" placeholder="https://198.51.100.10:6443" required></label>
          <label class="field"><span class="label">Token<span class="req-badge">必填</span></span><textarea name="sa_token" rows="4" required></textarea></label>
          <label class="field wide">CA PEM<textarea name="ca_pem" rows="4"></textarea></label>
        </div>
      </div>
      <div data-cred="build_secret" hidden>
        <label class="field"><span class="label">Secret 值<span class="req-badge">必填</span></span><input name="secret_value" type="password" autocomplete="off" required></label>
      </div>
    </form>`, `
    <button class="btn" type="button" data-action="close-drawer">取消</button>
    <button class="btn primary" type="submit" form="drawer-form">创建凭证</button>`);
}

function openCredentialRotate(id) {
  const cred = state.creds.find((item) => item.id === id);
  if (!cred) return;
  const type = cred.type;
  const labels = { git: "GitHub PAT", gitlab: "GitLab Access Token", registry: "镜像仓库凭证", ssh: "SSH 只读密钥", kubeconfig: "kubeconfig", sa_token: "ServiceAccount token", build_secret: "BuildKit secret" };
  let fields = "";
  if (type === "git") {
    fields = `<label class="field">新的 GitHub Token<input name="token" type="password" autocomplete="off" placeholder="github_pat_••••" required></label>`;
  } else if (type === "gitlab") {
    fields = `<label class="field">GitLab 地址<input name="base_url" value="${esc(cred.base_url || "")}" placeholder="https://gitlab.example.com"></label>
      <label class="field">新的 Access Token<input name="token" type="password" autocomplete="off" placeholder="glpat-••••" required></label>`;
  } else if (type === "registry") {
    fields = `<div class="form-grid">
        <label class="field">Registry 主机<input name="registry" placeholder="harbor.example.com" required></label>
        <label class="field">用户名<input name="registry_username" autocomplete="off"></label>
        <label class="field wide">密码<input name="registry_password" type="password" autocomplete="new-password" required></label>
      </div>`;
  } else if (type === "ssh") {
    fields = `<label class="field">用户名<input name="username" value="git" placeholder="git" required></label>
      <label class="field">known_hosts<textarea name="known_hosts" rows="2" placeholder="git.example.com ssh-ed25519 AAAA..."></textarea></label>
      <label class="field">新的私钥（只写不读）<textarea name="private_key" rows="6" placeholder="粘贴 SSH 私钥（OpenSSH / PEM）" required></textarea></label>`;
  } else if (type === "kubeconfig") {
    fields = `<label class="field">新的 kubeconfig<textarea name="kubeconfig" rows="8" required></textarea></label>`;
  } else if (type === "sa_token") {
    fields = `<div class="form-grid">
        <label class="field wide">API Server<input name="api_server" placeholder="https://198.51.100.10:6443" required></label>
        <label class="field wide">新的 Token<textarea name="sa_token" rows="4" required></textarea></label>
        <label class="field wide">CA PEM<textarea name="ca_cert_pem" rows="4"></textarea></label>
      </div>`;
  } else if (type === "build_secret") {
    fields = `<label class="field">新的 Secret 值<input name="secret_value" type="password" autocomplete="off" required></label>`;
  } else {
    fields = `<div class="notice warn">该凭证类型暂不支持在界面轮换。</div>`;
  }
  const uses = cred.usage_count || 0;
  const usageNotice = uses
    ? `<div class="notice warn">该凭证当前被 <b>${uses}</b> 处 target/项目引用；轮换后后续构建与部署会立即使用新内容，旧内容失效。建议轮换后先执行一次 target 权限自检或项目校验。</div>`
    : `<div class="notice info">该凭证当前未被 target 或项目引用。</div>`;
  const body = `<div class="notice info">轮换会全量替换密钥内容并重新计算指纹，旧密钥立即失效；凭证 ID、可见性与已授权用途保持不变。</div>
    ${usageNotice}
    <div class="summary-list">
      <div class="summary-row"><b>凭证类型</b><span>${esc(labels[type] || type)}</span></div>
      <div class="summary-row"><b>当前指纹</b><span class="mono">${esc(cred.fingerprint || "—")}</span></div>
      <div class="summary-row"><b>可见性</b><span>${esc(cred.visibility)}</span></div>
    </div>
    <form id="drawer-form" data-form="credential-rotate" data-id="${cred.id}" data-type="${esc(type)}" class="stack-form">${fields}</form>`;
  openDrawer("轮换凭证", `${credentialProviderLabel(cred)} · 只写不回读`, body, `
    <button class="btn" type="button" data-action="close-drawer">取消</button>
    <button class="btn primary" type="submit" form="drawer-form">确认轮换</button>`);
}

function openTargetDrawer(preset = "", projectID = "") {
  const namespace = preset || "demo-node";
  const name = preset || "dev";
  openDrawer("接入 Kubernetes 集群", "支持 K3s 与标准 K8s：使用 namespace 级 SA token 或 kubeconfig；推荐值可直接保存", `
    <div class="rec-panel">
      <div class="rec-row"><b>Namespace</b><span>${esc(namespace)} <span class="hint">来自项目名</span></span></div>
      <div class="rec-row"><b>配额</b><span>Small · 1 vCPU / 1 GiB <span class="hint">空间默认</span></span></div>
      <div class="rec-row"><b>IngressClass</b><span>traefik <span class="hint">K3s 默认；标准 K8s 可改为 nginx 等</span></span></div>
      <div class="rec-row"><b>域名后缀</b><span>example.com <span class="hint">示例，请换成你的域名</span></span></div>
    </div>
    <form id="drawer-form" data-form="target" data-project="${esc(projectID)}" class="stack-form">
      <div class="form-section">
        <div class="form-section-title">基本信息</div>
        <div class="form-grid">
          <label class="field"><span class="label">名称<span class="req-badge">必填</span></span><input name="name" value="${esc(name)}" placeholder="dev" required></label>
          <label class="field"><span class="label">Namespace<span class="req-badge">必填</span></span><span class="tip" title="项目部署的隔离空间，默认与项目名一致；配额限制 CPU / 内存上限。">?</span><input name="namespace" value="${esc(namespace)}" placeholder="demo-node" required></label>
          <label class="field">IngressClass<input name="ingress_class" placeholder="traefik（K3s 默认）/ nginx"><span class="hint">留空默认 traefik；标准 K8s 按实际 IngressClass 修改</span></label>
          <label class="field">Base Domain<input name="base_domain" placeholder="example.com"></label>
        </div>
      </div>
      <div class="form-section">
        <div class="form-section-title">集群认证</div>
        <div class="form-grid">
          <label class="field wide">认证方式<select name="auth_type" data-auth-type>
            <option value="sa_token">ServiceAccount token</option>
            <option value="kubeconfig">kubeconfig</option>
          </select></label>
        </div>
        <div data-auth="sa_token">
          <div class="form-grid">
            <label class="field wide"><span class="label">API Server<span class="req-badge">必填</span></span><input name="api_server" placeholder="https://198.51.100.10:6443" required></label>
            <label class="field wide"><span class="label">SA Token<span class="req-badge">必填</span></span><textarea name="token" rows="3" required></textarea></label>
            <label class="field wide">集群 CA PEM<textarea name="ca" rows="3"></textarea></label>
          </div>
        </div>
        <div data-auth="kubeconfig" hidden>
          <label class="field"><span class="label">kubeconfig<span class="req-badge">必填</span></span><textarea name="kubeconfig" rows="8" required></textarea></label>
        </div>
      </div>
    </form>`, `
    <button class="btn" type="button" data-action="close-drawer">取消</button>
    <button class="btn primary" type="submit" form="drawer-form">使用推荐配置并保存</button>`);
}

// ---------- 表单提交 ----------
async function submitProject(form) {
  const credentialID = field(form, "credential_id").value;
  const cred = state.creds.find((item) => item.id === credentialID);
  const kind = cred ? { git: "github", gitlab: "gitlab", ssh: "ssh_path" }[cred.type] : "";
  if (!kind) throw new Error("请先选择源码凭证");
  const repo = field(form, "repo").value.trim();
  if (!repo) throw new Error("请填写仓库或路径");
  const branch = field(form, "default_branch").value.trim() || "main";
  const body = {
    name: field(form, "name").value.trim(),
    source_kind: kind,
    repo_ref: kind === "ssh_path" ? branch : repo,
    endpoint: kind === "gitlab" ? field(form, "gitlab_endpoint").value.trim() : kind === "ssh_path" ? field(form, "ssh_host").value.trim() : "",
    path: kind === "ssh_path" ? repo : "",
    default_branch: branch,
    dockerfile_path: field(form, "dockerfile_path").value.trim() || "Dockerfile",
    credential_id: credentialID,
    registry_credential_id: field(form, "registry_credential_id").value,
    target_id: field(form, "target_id").value,
    image_repository: field(form, "image_repository").value.trim(),
  };
  const data = await api(`/spaces/${state.space.id}/projects`, { method: "POST", body });
  closeDrawer();
  toast("项目已创建，下一步开始构建", "ok");
  await loadBase();
  await loadOnboarding();
  const id = data.project && data.project.id;
  if (id) navigate(`#/projects/${id}/builds`);
  else renderCurrent();
}

async function submitCredential(form) {
  if (form.dataset.provider) {
    await submitProviderCredential(form);
    return;
  }
  const type = form.type.value;
  let payload = {};
  if (type === "registry") {
    payload = { registry: form.registry.value.trim(), username: form.registry_username.value.trim(), password: form.registry_password.value };
    if (!payload.registry || !payload.password) throw new Error("registry 需要主机、用户名与密码");
  } else if (type === "git") {
    payload = { token: form.git_token.value.trim() };
    if (!payload.token) throw new Error("GitHub token 不能为空");
  } else if (type === "gitlab") {
    payload = { token: form.gitlab_token.value.trim() };
    if (!payload.token) throw new Error("GitLab token 不能为空");
  } else if (type === "ssh") {
    payload = { username: form.ssh_username.value.trim(), private_key: form.ssh_private_key.value, known_hosts: form.ssh_known_hosts.value.trim() };
    if (!payload.username || !payload.private_key) throw new Error("SSH 需要用户名与私钥");
  } else if (type === "kubeconfig") {
    payload = { kubeconfig: form.kubeconfig.value };
    if (!payload.kubeconfig.trim()) throw new Error("kubeconfig 不能为空");
  } else if (type === "sa_token") {
    payload = { api_server: form.api_server.value.trim(), token: form.sa_token.value.trim(), ca_cert_pem: form.ca_pem.value.trim() };
    if (!payload.api_server || !payload.token) throw new Error("SA token 需要 API Server 与 token");
  } else if (type === "build_secret") {
    payload = { value: form.secret_value.value };
    if (!payload.value) throw new Error("build_secret 值不能为空");
  }
  await api(`/spaces/${state.space.id}/credentials`, {
    method: "POST",
    body: { type, visibility: form.visibility.value, payload },
  });
  closeDrawer();
  toast("凭证已创建", "ok");
  await loadBase();
  renderCurrent();
}

async function submitCredentialRotate(form) {
  const id = form.dataset.id;
  const type = form.dataset.type;
  let payload = {};
  if (type === "registry") {
    payload = { registry: field(form, "registry").value.trim(), username: field(form, "registry_username").value.trim(), password: field(form, "registry_password").value };
    if (!payload.registry || !payload.password) throw new Error("registry 需要主机、用户名与密码");
  } else if (type === "git") {
    payload = { token: field(form, "token").value.trim() };
    if (!payload.token) throw new Error("GitHub token 不能为空");
  } else if (type === "gitlab") {
    payload = { token: field(form, "token").value.trim(), base_url: field(form, "base_url").value.trim() };
    if (!payload.token) throw new Error("GitLab token 不能为空");
  } else if (type === "ssh") {
    payload = { username: field(form, "username").value.trim(), private_key: field(form, "private_key").value, known_hosts: field(form, "known_hosts").value.trim() };
    if (!payload.username || !payload.private_key) throw new Error("SSH 需要用户名与私钥");
  } else if (type === "kubeconfig") {
    payload = { kubeconfig: field(form, "kubeconfig").value };
    if (!payload.kubeconfig.trim()) throw new Error("kubeconfig 不能为空");
  } else if (type === "sa_token") {
    payload = { api_server: field(form, "api_server").value.trim(), token: field(form, "sa_token").value.trim(), ca_cert_pem: field(form, "ca_cert_pem").value.trim() };
    if (!payload.api_server || !payload.token) throw new Error("SA token 需要 API Server 与 token");
  } else if (type === "build_secret") {
    payload = { value: field(form, "secret_value").value };
    if (!payload.value) throw new Error("build_secret 值不能为空");
  } else {
    throw new Error("该凭证类型暂不支持轮换");
  }
  await api(`/spaces/${state.space.id}/credentials/${id}`, { method: "PATCH", body: { payload } });
  closeDrawer();
  toast("凭证已轮换，旧密钥已失效", "ok");
  await loadBase();
  renderCurrent();
}

async function submitProjectEdit(form) {
  const projectId = form.dataset.project;
  const body = {
    name: field(form, "name").value.trim(),
    default_branch: field(form, "default_branch").value.trim(),
    dockerfile_path: field(form, "dockerfile_path").value.trim() || "Dockerfile",
    image_repository: field(form, "image_repository").value.trim(),
  };
  const targetSelect = field(form, "target_id");
  if (targetSelect) body.target_id = targetSelect.value;
  const timeoutInput = field(form, "build_timeout_seconds");
  if (timeoutInput) {
    const raw = timeoutInput.value.trim();
    // 留空提交 0，后端据此清除项目级超时并回退全局默认。
    body.build_timeout_seconds = raw === "" ? 0 : Number(raw);
  }
  const concurrencyInput = field(form, "max_concurrent_builds");
  if (concurrencyInput) {
    const raw = concurrencyInput.value.trim();
    body.max_concurrent_builds = raw === "" ? 0 : Number(raw);
  }
  const registrySelect = field(form, "registry_credential_id");
  if (registrySelect) body.registry_credential_id = registrySelect.value;
  const autoDeployToggle = field(form, "auto_deploy_enabled");
  if (autoDeployToggle) body.auto_deploy_enabled = autoDeployToggle.checked;
  const autoDeployRefsInput = field(form, "auto_deploy_refs");
  if (autoDeployRefsInput) {
    body.auto_deploy_refs = autoDeployRefsInput.value
      .split(/[,，\s]+/)
      .map((item) => item.trim())
      .filter(Boolean);
  }
  // 定时发布窗口：开关 + 起止时间 + 星期 + 时区。
  const windowToggle = field(form, "deploy_window_enabled");
  if (windowToggle) {
    clearFieldErrors(form);
    body.deploy_window_enabled = windowToggle.checked;
    const startInput = field(form, "deploy_window_start");
    const endInput = field(form, "deploy_window_end");
    if (startInput) body.deploy_window_start = startInput.value || "";
    if (endInput) body.deploy_window_end = endInput.value || "";
    const days = Array.from(form.querySelectorAll("[data-deploy-window-day]:checked")).map((node) => node.value);
    body.deploy_window_days = days.join(",");
    const tzInput = field(form, "deploy_window_tz");
    if (tzInput) body.deploy_window_tz = tzInput.value.trim();
    if (windowToggle.checked) {
      if (!body.deploy_window_start || !body.deploy_window_end) {
        if (startInput) setFieldError(startInput, !body.deploy_window_start ? "启用窗口时必须填写开始时间" : "");
        if (endInput) setFieldError(endInput, !body.deploy_window_end ? "启用窗口时必须填写结束时间" : "");
        throw new Error("启用定时发布窗口时必须填写起止时间");
      }
      if (body.deploy_window_start === body.deploy_window_end) {
        if (startInput) setFieldError(startInput, "开始与结束时间不能相同");
        throw new Error("定时发布窗口的开始与结束时间不能相同");
      }
    }
  }
  if (!body.name) throw new Error("项目名称不能为空");
  await api(`/spaces/${state.space.id}/projects/${projectId}`, { method: "PATCH", body });
  toast("项目设置已更新", "ok");
  state.loadedAt.details[projectId] = 0;
  delete state.projectRefs[projectId];
  if (state.buildDrafts[projectId]) state.buildDrafts[projectId].ref = "";
  await loadBase();
  await Promise.all([
    loadProjectDetail(projectId, true),
    loadProjectImages(projectId, true),
    loadProjectEnvironments(projectId, true).catch(() => {}),
  ]);
  renderCurrent();
}

async function validateProject(button) {
  const projectId = button.dataset.project;
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/projects/${projectId}/validate`, { method: "POST", body: {} });
    toast("项目校验通过，已可构建", "ok");
  } catch (err) {
    showApiError(err);
  } finally {
    state.loadedAt.details[projectId] = 0;
    await loadBase();
    await loadProjectDetail(projectId, true).catch(() => {});
    setBusy(button, false);
    renderCurrent();
  }
}

function providerFormRequest(provider, form) {
  const request = { provider };
  if (provider === "github") {
    request.token = field(form, "token").value.trim();
    request.repo = field(form, "repo").value.trim();
  } else if (provider === "gitlab") {
    request.token = field(form, "token").value.trim();
    request.repo = field(form, "repo").value.trim();
    request.base_url = field(form, "base_url").value.trim();
  } else if (provider === "ssh") {
    request.username = field(form, "username").value.trim();
    request.host = field(form, "host").value.trim();
    request.known_hosts = field(form, "known_hosts").value.trim();
    request.credential_id = field(form, "credential_id") ? field(form, "credential_id").value : "";
    const key = field(form, "private_key");
    request.private_key = key ? key.value : "";
  }
  return request;
}

async function testSavedCredential(button, id) {
  const cred = state.creds.find((item) => item.id === id);
  if (!cred) return;
  setBusy(button, true);
  try {
    const result = await api(`/spaces/${state.space.id}/credentials/test`, {
      method: "POST",
      body: { credential_id: id, provider: credentialProviderOf(cred) },
    });
    if (result.ok) toast("连接成功", "ok");
    else toast(result.message || "连接失败", "err");
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

async function testProviderConnection(button, provider) {
  const form = $("#cred-wizard-form");
  if (!form) return;
  setBusy(button, true);
  try {
    const result = await api(`/spaces/${state.space.id}/credentials/test`, {
      method: "POST",
      body: providerFormRequest(provider, form),
    });
    state.credentialTest = result;
    if (result.ok && provider === "ssh") {
      const credentialID = field(form, "credential_id") ? field(form, "credential_id").value : "";
      if (credentialID) {
        await api(`/spaces/${state.space.id}/credentials/${credentialID}`, {
          method: "PATCH",
          body: { known_hosts: field(form, "known_hosts").value.trim(), username: field(form, "username").value.trim() },
        }).catch(() => {});
      }
    }
    const slot = $("#cred-test-slot");
    if (slot) slot.innerHTML = credentialTestBox();
    if (result.ok) toast("连接成功，可以保存凭证", "ok");
    else toast(result.message || "连接失败", "err");
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

async function submitProviderCredential(form) {
  const provider = form.dataset.provider;
  const credentialID = field(form, "credential_id") ? field(form, "credential_id").value : "";
  if (provider === "ssh" && credentialID) {
    closeDrawer();
    toast("SSH 只读密钥已保存", "ok");
    await loadBase();
    renderCurrent();
    return;
  }
  if (!state.credentialTest || !state.credentialTest.ok) {
    toast("请先测试连接，成功后再保存", "warn");
    return;
  }
  let type = "github_pat";
  let payload = {};
  if (provider === "github") {
    payload = { token: field(form, "token").value.trim() };
  } else if (provider === "gitlab") {
    type = field(form, "token_kind").value;
    payload = { token: field(form, "token").value.trim(), base_url: field(form, "base_url").value.trim() };
  } else if (provider === "ssh") {
    type = "ssh_key";
    payload = {
      username: field(form, "username").value.trim(),
      host: field(form, "host").value.trim(),
      private_key: field(form, "private_key").value,
      known_hosts: field(form, "known_hosts").value.trim(),
    };
  }
  await api(`/spaces/${state.space.id}/credentials`, {
    method: "POST",
    body: { type, visibility: field(form, "visibility").value, payload },
  });
  closeDrawer();
  state.credentialTest = null;
  toast("凭证已保存；明文不会再次显示", "ok");
  await loadBase();
  renderCurrent();
}

function openGitLabTokenPage() {
  const form = $("#cred-wizard-form");
  if (!form) return;
  const base = field(form, "base_url").value.trim().replace(/\/+$/, "");
  if (!base) {
    toast("先填写 GitLab 地址", "warn");
    return;
  }
  const kind = field(form, "token_kind").value;
  const repo = field(form, "repo").value.trim().replace(/^\/+|\/+$/g, "");
  let path = "/-/user_settings/personal_access_tokens";
  if (kind === "gitlab_project_token" && repo) path = `/${repo}/-/settings/access_tokens`;
  else if (kind === "gitlab_group_token" && repo) path = `/groups/${repo.split("/")[0]}/-/settings/access_tokens`;
  else if (kind === "gitlab_project_token" && !repo) {
    toast("Project Token 需要先填写 group/project 路径", "warn");
    return;
  }
  window.open(base + path, "_blank", "noopener,noreferrer");
}

async function generateSSHKey(button) {
  const form = $("#cred-wizard-form");
  const host = form && field(form, "host") ? field(form, "host").value.trim() : "";
  if (!host) {
    toast("先填写主机（host[:port]）再生成密钥，便于后续复用已保存凭证", "warn");
    return;
  }
  setBusy(button, true);
  try {
    const result = await api(`/spaces/${state.space.id}/credentials/ssh-key`, {
      method: "POST",
      body: {
        visibility: form ? field(form, "visibility").value : "private",
        username: form && field(form, "username") ? field(form, "username").value.trim() || "git" : "git",
        host,
        known_hosts: form && field(form, "known_hosts") ? field(form, "known_hosts").value.trim() : "",
      },
    });
    state.generatedSSH = {
      credential_id: result.credential.id,
      public_key: result.public_key,
      fingerprint: result.fingerprint,
    };
    state.credentialTest = null;
    toast("已生成只读密钥，请复制公钥添加 Deploy Key", "ok");
    await loadBase();
    openCredentialWizard("ssh", state.generatedSSH);
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

async function submitTarget(form) {
  const type = form.auth_type.value;
  const auth = type === "kubeconfig"
    ? { auth_type: "kubeconfig", kubeconfig: form.kubeconfig.value }
    : { auth_type: "sa_token", api_server: form.api_server.value.trim(), token: form.token.value.trim(), ca_cert_pem: form.ca.value.trim() };
  const created = await api(`/spaces/${state.space.id}/targets`, {
    method: "POST",
    body: {
      name: form.name.value.trim(),
      namespace: form.namespace.value.trim(),
      ingress_class: form.ingress_class.value.trim(),
      base_domain: form.base_domain.value.trim(),
      auth,
    },
  });
  const projectID = form.dataset.project || "";
  let bound = false;
  if (projectID && created && created.id && can("project.update")) {
    try {
      await api(`/spaces/${state.space.id}/projects/${projectID}`, { method: "PATCH", body: { target_id: created.id } });
      state.loadedAt.details[projectID] = 0;
      bound = true;
    } catch (err) {
      showApiError(err);
    }
  }
  bumpFlowClicks();
  closeDrawer();
  toast(bound ? "K8s 目标已创建并绑定到项目" : "K8s 目标已创建", "ok");
  await loadBase();
  renderCurrent();
}

function bumpFlowClicks() {
  const next = Number(sessionStorage.getItem("fc.flow.clicks") || 0) + 1;
  sessionStorage.setItem("fc.flow.clicks", String(next));
}

async function onboardingAction(action, goOverview = false) {
  try {
    state.onboarding = await api(`/spaces/${state.space.id}/onboarding`, { method: "PATCH", body: { action } });
    if (goOverview) {
      const message = { skip: "已跳过引导，稍后可在侧栏「快速开始」继续", complete: "引导已完成" }[action];
      if (message) toast(message, "ok");
      navigate("#/overview");
    } else {
      toast({ skip: "已跳过引导；侧栏入口仍然保留", resume: "已恢复引导", complete: "引导已完成", reset: "引导状态已重置" }[action] || "已更新", "ok");
      renderCurrent();
    }
  } catch (err) {
    showApiError(err);
  }
}

// 「继续第 N 步」要先恢复引导，再跳到下一步的真实入口，而不是停留在原地。
async function resumeOnboarding() {
  try {
    state.onboarding = await api(`/spaces/${state.space.id}/onboarding`, { method: "PATCH", body: { action: "resume" } });
  } catch (err) {
    showApiError(err);
    return;
  }
  toast("已恢复引导，继续下一步", "ok");
  const next = ((state.onboarding && state.onboarding.steps) || []).find((step) => !step.done);
  if (!next) {
    renderCurrent();
    return;
  }
  if (next.href) {
    navigate(next.href);
    return;
  }
  const action = stepAction(next.key);
  if (action.href) navigate(action.href);
  else await handleAction(action.action, null);
}

async function createDemo() {
  if (state.demoBusy) return;
  state.demoBusy = true;
  renderCurrent();
  try {
    const body = { template: "demo-node" };
    const regs = registryCredentials();
    if (regs.length === 1) body.registry_credential_id = regs[0].id;
    if (state.targets.length === 1) body.target_id = state.targets[0].id;
    await api(`/spaces/${state.space.id}/demo-projects`, { method: "POST", body });
    bumpFlowClicks();
    toast("示例项目已创建；下一步开始构建", "ok");
    await loadBase();
    await loadOnboarding();
  } catch (err) {
    showApiError(err);
  } finally {
    state.demoBusy = false;
    renderCurrent();
  }
}

async function buildDemo() {
  const project = demoProject();
  if (!project) return;
  const registry = project.registry_credential_id || (registryCredentials()[0] && registryCredentials()[0].id);
  if (!registry) {
    toast("示例构建需要一个 registry（镜像仓库）凭证", "err");
    openCredentialDrawer("registry");
    return;
  }
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${project.id}/builds`, {
      method: "POST",
      body: { ref: "main", registry_credential_id: registry, build_args: {} },
    });
    bumpFlowClicks();
    toast(data.deduplicated ? "命中幂等键，复用已有构建" : "构建已触发", "ok");
    navigate(`#/builds/${data.build.id}?from=start`);
  } catch (err) {
    showApiError(err);
  }
}

async function demoBuildId(project) {
  const step = onboardingStep("build");
  if (step && step.done && step.href) return step.href.split("/").pop();
  try {
    const detail = await api(`/spaces/${state.space.id}/projects/${project.id}`);
    const success = (detail.builds || []).find((build) => build.status === "SUCCEEDED");
    return success ? success.id : "";
  } catch {
    return "";
  }
}

async function deployDemo() {
  const project = demoProject();
  if (!project) return;
  const buildID = await demoBuildId(project);
  if (!buildID) {
    toast("还没有成功构建，先点「开始构建」", "warn");
    return;
  }
  navigate(`#/deploy?project=${project.id}&build=${buildID}&demo=1`);
}

async function startBuild() {
  if (demoProject() && onboardingStep("build") && !onboardingStep("build").done) {
    await buildDemo();
    return;
  }
  const project = state.projects[0];
  if (!project) {
    openProjectDrawer();
    return;
  }
  navigate(`#/projects/${project.id}`);
}

async function startDeploy() {
  if (demoProject() && onboardingStep("build") && onboardingStep("build").done) {
    await deployDemo();
    return;
  }
  navigate("#/deploy");
}

function confirmResetDemo(id) {
  openModal("重置示例", `<p>清空该示例项目的构建与部署记录，保留项目本身；引导第 3/4 步会回到未完成。</p>
    ${notice("warn", "不会删除真实项目或其他 namespace 工作负载。")}`,
  `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="demo-reset" data-id="${esc(id)}">确认重置</button>`);
}

async function resetDemo(id) {
  if (!id) return;
  closeModal();
  try {
    await api(`/spaces/${state.space.id}/demo-projects/${id}/reset`, { method: "POST", body: {} });
    toast("示例已重置", "ok");
    await loadBase();
    await loadOnboarding();
    renderCurrent();
  } catch (err) {
    showApiError(err);
  }
}

function confirmDeleteDemo(id) {
  openModal("删除示例", `<p>删除示例项目及其构建、部署记录，操作不可恢复。</p>
    <label class="check-field"><input id="demo-delete-ack" type="checkbox"><span>我确认删除该示例项目</span></label>`,
  `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-delete-demo" data-id="${esc(id)}">确认删除</button>`);
}

async function deleteDemo(id) {
  const ack = $("#demo-delete-ack");
  if (!ack || !ack.checked) {
    toast("请先勾选确认", "warn");
    return;
  }
  try {
    await api(`/spaces/${state.space.id}/demo-projects/${id}`, { method: "DELETE", body: {} });
    closeModal();
    toast("示例已删除", "ok");
    await loadBase();
    await loadOnboarding();
    renderCurrent();
  } catch (err) {
    showApiError(err);
  }
}

async function submitBuild(form) {
  const projectId = form.dataset.project;
  const project = projectOf(projectId);
  if (project && project.status !== "READY") {
    toast("项目尚未通过校验，请先重新校验项目", "warn");
    return;
  }
  const draft = syncBuildDraftFromForm(form);
  const refInput = field(form, "ref");
  const ref = (refInput ? refInput.value.trim() : "") || draft.ref || "";
  const buildArgs = {};
  for (const row of draft.args) {
    const key = String(row.key || "").trim();
    if (!row.enabled || !key) continue;
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(key)) {
      toast(`构建参数名不合法：${key}`, "warn");
      return;
    }
    if (String(row.value || "").length > 4096) {
      toast(`构建参数值过长：${key}`, "warn");
      return;
    }
    buildArgs[key] = String(row.value || "");
  }
  if (Object.keys(buildArgs).length > 50) {
    toast("构建参数最多 50 个", "warn");
    return;
  }
  const body = { ref, build_args: buildArgs };
  const registryInput = field(form, "registry_credential_id");
  if (registryInput && registryInput.value) body.registry_credential_id = registryInput.value;
  if (!body.registry_credential_id && !(project && project.registry_credential_id)) {
    toast("构建前需要镜像仓库凭证，先创建一个", "warn");
    openCredentialDrawer("registry");
    return;
  }
  const scan = state.dockerScan && state.dockerScan.projectId === projectId ? state.dockerScan : null;
  if (scan) {
    const paths = scan.items.filter((item) => scan.selected.includes(item));
    if (paths.length) body.dockerfile_paths = paths;
  }
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/builds`, { method: "POST", body });
  toast(data.deduplicated ? "命中幂等键，复用已有构建" : "构建已触发", "ok");
  state.dockerScan = null;
  state.loadedAt.details[projectId] = 0;
  if (state.buildDrafts[projectId]) state.buildDrafts[projectId].ref = "";
  navigate(`#/builds/${data.build.id}`);
}

async function scanDockerfiles(button) {
  const projectId = button.dataset.project;
  const form = button.closest('[data-form="build"]') || $('[data-form="build"]');
  const refInput = form ? field(form, "ref") : null;
  const ref = refInput ? refInput.value.trim() : "";
  setBusy(button, true);
  try {
    const query = ref ? `?ref=${encodeURIComponent(ref)}` : "";
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/dockerfiles${query}`);
    const items = data.items || [];
    const current = data.current || "";
    const selected = items.includes(current) ? [current] : items.length ? [items[0]] : [];
    state.dockerScan = { projectId, ref: data.ref || ref, items, current, selected, error: "" };
    const slot = $("#build-dockerfiles");
    if (slot) slot.innerHTML = dockerScanHTML(projectId, projectOf(projectId));
    if (!items.length) toast("未扫描到 Dockerfile", "warn");
  } catch (err) {
    state.dockerScan = { projectId, ref, items: [], current: "", selected: [], error: err.message || "扫描失败" };
    const slot = $("#build-dockerfiles");
    if (slot) slot.innerHTML = dockerScanHTML(projectId, projectOf(projectId));
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

async function refreshProjectRefs(button) {
  const projectId = button.dataset.project;
  setBusy(button, true);
  try {
    const entry = await loadProjectRefs(projectId, true);
    if (entry.error) toast(entry.error, "err");
    else toast("分支列表已更新", "ok");
  } finally {
    setBusy(button, false);
    renderCurrent();
  }
}

function addBuildArg(button) {
  const form = button.closest('[data-form="build"]') || $('[data-form="build"]');
  if (!form) return;
  const projectId = form.dataset.project;
  const draft = syncBuildDraftFromForm(form);
  if (draft.args.length >= 50) {
    toast("构建参数最多 50 个", "warn");
    return;
  }
  draft.args.push({ key: "", value: "", enabled: true });
  saveBuildArgs(projectId, draft.args);
  renderCurrent();
  const inputs = $$('[data-build-arg-key]');
  if (inputs.length) inputs[inputs.length - 1].focus();
}

function removeBuildArg(button) {
  const form = button.closest('[data-form="build"]') || $('[data-form="build"]');
  if (!form) return;
  const projectId = form.dataset.project;
  const draft = syncBuildDraftFromForm(form);
  const index = Number(button.dataset.index);
  if (!Number.isInteger(index) || index < 0 || index >= draft.args.length) return;
  draft.args.splice(index, 1);
  saveBuildArgs(projectId, draft.args);
  renderCurrent();
}

function fillBuildArg(button) {
  const form = $('[data-form="build"]');
  if (!form) return;
  const projectId = form.dataset.project;
  const draft = syncBuildDraftFromForm(form);
  const key = (button.dataset.argKey || "VERSION").trim() || "VERSION";
  const value = button.dataset.value || "";
  let row = draft.args.find((item) => item.key.trim().toLowerCase() === key.toLowerCase());
  if (!row) {
    if (draft.args.length >= 50) {
      toast("构建参数最多 50 个", "warn");
      return;
    }
    row = { key, value: "", enabled: true };
    draft.args.push(row);
  }
  row.key = row.key.trim() || key;
  row.value = value;
  row.enabled = true;
  saveBuildArgs(projectId, draft.args);
  renderCurrent();
}

const ROLE_DESCRIPTIONS = {
  owner: "空间所有者：全部权限，负责转让与删除空间",
  admin: "运营：构建、部署与共享凭证，不能邀请/改成员",
  member: "成员：创建项目、构建、部署，可管理自己的 private 凭证",
  viewer: "只读：查看项目、构建、部署与审计，不能写操作",
};

// owner 不出现在可邀请/可分配角色里；默认选中 member 而不是 admin。
function roleOptions(selectedID = "") {
  const roles = state.roles.filter((role) => role.name !== "owner");
  const fallback = roles.find((role) => role.name === "member") || roles.find((role) => !role.is_system) || roles[0];
  const picked = roles.some((role) => role.id === selectedID) ? selectedID : fallback ? fallback.id : "";
  return roles
    .map((role) => `<option value="${esc(role.id)}" ${role.id === picked ? "selected" : ""}>${esc(role.name)} · ${esc(role.description || ROLE_DESCRIPTIONS[role.name] || "自定义角色")}</option>`)
    .join("");
}

function roleOptionHints() {
  const roles = state.roles.filter((role) => role.name !== "owner");
  if (!roles.length) return "";
  return `<p class="hint">可邀请角色：${roles.map((role) => `<b>${esc(role.name)}</b> ${esc(ROLE_DESCRIPTIONS[role.name] || role.description || "自定义角色")}`).join("；")}</p>`;
}

function openMemberModal() {
  openModal("添加成员", `
    <form id="member-form" data-form="member" class="stack-form">
      <label class="field">邮箱<input name="email" type="email" placeholder="member@example.com" autocomplete="off" required></label>
      <label class="field">角色<select name="role_id" required>${roleOptions("")}</select></label>
      ${roleOptionHints()}
      <p class="hint">已注册邮箱会直接加入空间；未注册邮箱会创建 72 小时有效、单次使用的邀请。owner 唯一，不能通过邀请或添加变更。</p>
    </form>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="submit" form="member-form">提交</button>`);
}

async function copyInviteLink(url) {
  if (!url) return;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(url);
    } else {
      const input = document.createElement("textarea");
      input.value = url;
      input.className = "clipboard-helper";
      document.body.append(input);
      input.select();
      const ok = document.execCommand("copy");
      input.remove();
      if (!ok) throw new Error("copy failed");
    }
    toast("邀请链接已复制", "ok");
  } catch {
    toast("复制失败，请手动选择链接复制", "err");
  }
}

function showInviteResult(data, title = "邀请已创建") {
  const link = data.invite_url || "";
  const mail = data.email_sent
    ? notice("ok", "邀请邮件已发送。")
    : notice("warn", "未配置 SMTP，未发送邮件。请复制下方链接，通过安全渠道发送给被邀请人。");
  openModal(title, `
    <div class="stack">
      ${mail}
      <label class="field">邀请链接（仅显示一次）
        <input id="invite-link" type="text" readonly value="${esc(link)}">
      </label>
      <p class="hint">链接 72 小时内有效、只能使用一次；重发会立即使旧链接失效。被邀请人的登录/注册邮箱必须与 ${esc(data.invitation ? data.invitation.email : "邀请邮箱")} 一致。</p>
    </div>`, `
    <button class="btn" type="button" data-action="close-modal">关闭</button>
    <button class="btn primary" type="button" data-action="copy-invite" data-url="${esc(link)}">复制邀请链接</button>`);
}

async function submitMember(form) {
  const data = await api(`/spaces/${state.space.id}/members`, {
    method: "POST",
    body: { email: form.email.value.trim(), role_id: form.role_id.value },
  });
  closeModal();
  await loadBase();
  renderCurrent();
  if (data && data.status === "invited") {
    toast("邀请已创建", "ok");
    showInviteResult(data);
    return;
  }
  toast("成员已加入", "ok");
}

function confirmRevokeInvite(id) {
  openModal("撤销邀请", `<p>撤销后该邀请链接立即失效，被邀请人将无法再接受。已加入的成员不受影响。</p>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-revoke-invite" data-id="${esc(id)}">确认撤销</button>`);
}

async function revokeInvite(id) {
  await api(`/spaces/${state.space.id}/invitations/${id}`, { method: "DELETE", body: {} });
  closeModal();
  toast("邀请已撤销", "ok");
  await loadBase();
  renderCurrent();
}

async function resendInvite(id) {
  const data = await api(`/spaces/${state.space.id}/invitations/${id}/resend`, { method: "POST", body: {} });
  await loadBase();
  renderCurrent();
  toast("邀请已重发，旧链接已失效", "ok");
  showInviteResult(data, "邀请已重发");
}

async function submitSpace(form) {
  const space = await api("/spaces", { method: "POST", body: { name: field(form, "name").value.trim(), type: "team" } });
  toast("空间已创建", "ok");
  await loadMe();
  const created = state.spaces.find((item) => item.id === space.id) || space;
  await selectSpace(created);
  navigate("#/overview");
}

// ---------- 向导交互 ----------
function field(form, name) {
  return form.elements.namedItem(name);
}

function setFieldError(input, message) {
  if (!input) return;
  const label = input.closest("label") || input.parentElement;
  if (!label) return;
  // 折叠面板里的字段出错时自动展开，否则用户看不到提示。
  if (message) {
    const panel = input.closest("details");
    if (panel) panel.open = true;
  }
  input.classList.toggle("invalid", !!message);
  let node = label.querySelector(".field-error");
  if (!node) {
    node = document.createElement("span");
    node.className = "field-error";
    label.append(node);
  }
  node.textContent = message || "";
}

function clearFieldErrors(form) {
  if (!form) return;
  for (const node of form.querySelectorAll(".field-error")) node.textContent = "";
  for (const node of form.querySelectorAll(".invalid")) node.classList.remove("invalid");
}

function showApiError(err) {
  toast((err && err.message) || "操作失败", "err");
  const details = (err && err.details) || [];
  const code = (err && err.code) || "";
  const help = ERROR_HELP[code];
  if (help || details.length) {
    const helpBody = help
      ? `<div class="notice info"><b>${esc(help.title)}</b><div>${esc(help.what)}</div><ol>${help.steps.map((step) => `<li>${esc(step)}</li>`).join("")}</ol></div>`
      : "";
    openModal("操作未完成", `<p>${esc((err && err.message) || "请求失败")}</p>
      ${code ? `<p class="hint">错误码 <span class="help-code">${esc(code)}</span></p>` : ""}
      ${helpBody}
      ${details.length ? `<ul class="issue-list">${details.map((item) => `<li class="error">${esc(item)}</li>`).join("")}</ul>` : ""}`,
      `<button class="btn" type="button" data-action="open-help" data-tab="error" data-code="${esc(code)}">这是什么 / 怎么解决</button>
       <button class="btn primary" type="button" data-action="close-modal">关闭</button>`);
  }
}

function setBusy(node, busy) {
  if (!node) return;
  if (busy) {
    node.dataset.label = node.textContent;
    node.disabled = true;
    node.textContent = "处理中…";
    return;
  }
  node.disabled = false;
  if (node.dataset.label) {
    node.textContent = node.dataset.label;
    delete node.dataset.label;
  }
}

// 读取当前步骤表单并合并进 wizard.raw；返回错误信息数组。
function syncWizardForm() {
  const wizard = state.wizard;
  const form = $("#wizard-form");
  if (!wizard || !wizard.raw || !form) return [];
  clearFieldErrors(form);
  const spec = JSON.parse(JSON.stringify(wizard.raw));
  const errors = [];
  let firstErrorInput = null;
  const fail = (input, message) => {
    setFieldError(input, message);
    if (!firstErrorInput && input) firstErrorInput = input;
    errors.push(message);
  };
  const toInt = (input, fallback, min, max) => {
    const raw = input.value.trim();
    if (!raw) return fallback;
    const n = Number(raw);
    if (!Number.isInteger(n) || n < min || n > max) {
      fail(input, `需为 ${min}–${max} 的整数`);
      return fallback;
    }
    return n;
  };

  if (wizard.step === 1) {
    const name = form.app_name.value.trim();
    if (!name) fail(form.app_name, "应用名不能为空");
    else if (!/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(name)) fail(form.app_name, "需符合 DNS-1123：小写字母、数字与连字符");
    spec.app = { ...(spec.app || {}), name };
    spec.replicas = toInt(form.replicas, 1, 1, 50);
    spec.image = { ...(spec.image || {}), image_pull_policy: form.image_pull_policy.value };
    spec.strategy = { type: form.strategy.value };
    const existingPort = (spec.ports && spec.ports[0]) || {};
    const cport = toInt(form.container_port, 0, 1, 65535);
    if (!cport) fail(form.container_port, "容器端口不能为空");
    const sport = toInt(form.service_port, cport || existingPort.service_port || 0, 1, 65535);
    spec.ports = [{
      name: existingPort.name || "http",
      container_port: cport || existingPort.container_port || 0,
      service_port: sport || cport || existingPort.service_port || 0,
      protocol: existingPort.protocol || "TCP",
    }];
    spec.resources = {
      requests: { cpu: form.cpu_req.value.trim(), memory: form.mem_req.value.trim() },
      limits: { cpu: form.cpu_lim.value.trim(), memory: form.mem_lim.value.trim() },
    };
  } else if (wizard.step === 2) {
    const ingress = {
      enabled: form.ingress_enabled.checked,
      tls: form.ingress_tls.checked,
      host: form.ingress_host.value.trim(),
      path: form.ingress_path.value.trim() || "/",
      path_type: form.ingress_path_type.value,
      tls_secret: form.ingress_tls_secret.value.trim(),
    };
    if (ingress.enabled && !ingress.host) fail(form.ingress_host, "启用 Ingress 时必须填写 host");
    spec.ingress = ingress;
    // 环境变量：结构化行是唯一数据源（高级 JSON 视图只读同步），空白行保留为待填行。
    const envItems = [];
    const envDrafts = [];
    const envNameRe = /^[A-Za-z_][A-Za-z0-9_]*$/;
    const seenEnvNames = new Set();
    Array.from(form.querySelectorAll("[data-env-row]")).forEach((row, index) => {
      const nameInput = row.querySelector("[data-env-name]");
      const kindSel = row.querySelector("[data-env-kind]");
      const valueInput = row.querySelector("[data-env-value]");
      const refNameInput = row.querySelector("[data-env-ref-name]");
      const refKeyInput = row.querySelector("[data-env-ref-key]");
      const name = nameInput ? nameInput.value.trim() : "";
      const kind = kindSel ? kindSel.value : "value";
      const value = valueInput ? valueInput.value : "";
      const refName = refNameInput ? refNameInput.value.trim() : "";
      const refKey = refKeyInput ? refKeyInput.value.trim() : "";
      const label = `环境变量 ${index + 1}`;
      if (!name && !value.trim() && !refName && !refKey) {
        // 空白行也保留值来源等选择，避免重渲染后回到“明文值”。
        const draft = { name: "", value: kind === "value" ? value : "" };
        if (kind === "secret") draft.secret_ref = { name: "", key: "" };
        else if (kind === "cm") draft.config_map_ref = { name: "", key: "" };
        envDrafts.push(draft);
        return;
      }
      if (!name) fail(nameInput, `${label}：名称不能为空`);
      else if (!envNameRe.test(name)) fail(nameInput, `${label}：名称只能包含字母、数字、下划线，且不以数字开头`);
      else if (seenEnvNames.has(name)) fail(nameInput, `${label}：变量名 ${name} 重复`);
      if (name) seenEnvNames.add(name);
      // 校验失败也保留该行内容，避免切换示例或重渲染时丢失用户输入。
      const item = { name };
      if (kind === "secret") {
        if (!refName) fail(refNameInput, `${label}：Secret 名称不能为空`);
        if (!refKey) fail(refKeyInput, `${label}：Secret 键名不能为空`);
        item.secret_ref = { name: refName, key: refKey };
      } else if (kind === "cm") {
        if (!refName) fail(refNameInput, `${label}：ConfigMap 名称不能为空`);
        if (!refKey) fail(refKeyInput, `${label}：ConfigMap 键名不能为空`);
        item.config_map_ref = { name: refName, key: refKey };
      } else {
        item.value = value;
      }
      envItems.push(item);
    });
    spec.env = envItems;
    wizard.envDrafts = envDrafts;
    wizard.envRowsExtra = envDrafts.length;
    if (form.env) form.env.value = JSON.stringify(spec.env, null, 2);
    // 存储卷 + ConfigMap / Secret：结构化行与 spec 双向同步，空白行不写入 spec。
    const dnsLabel = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
    const configKeyRe = /^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$/;
    const blockedPath = (path) => path === "/" || ["/proc", "/sys", "/dev"].some((blocked) => path === blocked || path.startsWith(blocked + "/"));
    const blockedHostPath = (path) => path === "/" || ["/boot", "/dev", "/etc", "/proc", "/root", "/run", "/sys", "/var/run", "/var/lib/kubelet", "/var/lib/rancher", "/var/lib/docker", "/var/lib/containerd"].some((blocked) => path === blocked || path.startsWith(blocked + "/"));
    const hostPathTypes = ["", "DirectoryOrCreate", "Directory", "FileOrCreate", "File"];
    const appName = (spec.app && spec.app.name) || "";
    // 挂载路径全局查重：PVC、hostPath、ConfigMap、Secret 的挂载不能互相覆盖。
    const mountRefs = [];
    const rows = Array.from(form.querySelectorAll("[data-volume-row]"));
    const volumes = [];
    const mounts = [];
    const usedNames = new Set();
    let emptyRows = 0;
    rows.forEach((row, index) => {
      const nameInput = row.querySelector("[data-vol-name]");
      const sourceInput = row.querySelector("[data-vol-source]");
      const targetInput = row.querySelector("[data-vol-target]");
      const pathInput = row.querySelector("[data-vol-path]");
      const subInput = row.querySelector("[data-vol-sub]");
      const roInput = row.querySelector("[data-vol-ro]");
      const name = nameInput ? nameInput.value.trim() : "";
      const source = sourceInput ? sourceInput.value : "pvc";
      const target = targetInput ? targetInput.value.trim() : "";
      const mountPath = pathInput ? pathInput.value.trim() : "";
      const subPath = subInput ? subInput.value.trim() : "";
      const readOnly = !!(roInput && roInput.checked);
      if (!name && !target && !mountPath && !subPath) {
        emptyRows += 1;
        return;
      }
      const label = `存储卷 ${index + 1}`;
      if (!name) fail(nameInput, `${label}：卷名不能为空`);
      else if (!dnsLabel.test(name)) fail(nameInput, `${label}：卷名需符合 DNS-1123`);
      else if (usedNames.has(name)) fail(nameInput, `${label}：卷名重复`);
      usedNames.add(name);
      const isHostPath = source.startsWith("hostPath:");
      if (!target) fail(targetInput, `${label}：${isHostPath ? "宿主机路径" : "PVC 名"}不能为空`);
      else if (isHostPath) {
        if (!target.startsWith("/")) fail(targetInput, `${label}：hostPath 必须是绝对路径`);
        else if (blockedHostPath(target)) fail(targetInput, `${label}：禁止使用系统路径 ${target}`);
        else if (target.split("/").includes("..")) fail(targetInput, `${label}：hostPath 不得包含 ..`);
      } else if (!dnsLabel.test(target)) fail(targetInput, `${label}：PVC 名需符合 DNS-1123`);
      if (!mountPath) fail(pathInput, `${label}：挂载路径不能为空`);
      else if (!mountPath.startsWith("/")) fail(pathInput, `${label}：挂载路径必须是绝对路径`);
      else if (blockedPath(mountPath)) fail(pathInput, `${label}：禁止挂载到 ${mountPath}`);
      else if (mountPath.split("/").includes("..")) fail(pathInput, `${label}：挂载路径不得包含 ..`);
      if (mountPath) mountRefs.push({ path: mountPath, input: pathInput, label });
      if (subPath) {
        if (subPath.startsWith("/")) fail(subInput, `${label}：subPath 不能是绝对路径`);
        else if (subPath.split("/").includes("..")) fail(subInput, `${label}：subPath 不得包含 ..`);
      }
      if (name) {
        if (isHostPath) {
          const hostType = source.slice("hostPath:".length);
          if (!hostPathTypes.includes(hostType)) fail(sourceInput, `${label}：hostPath 类型不受支持`);
          volumes.push({ name, host_path: { path: target, ...(hostType ? { type: hostType } : {}) } });
        } else {
          volumes.push({ name, persistent_volume_claim: { claim_name: target, read_only: readOnly } });
        }
        mounts.push({ name, mount_path: mountPath, sub_path: subPath, read_only: readOnly });
      }
    });
    if (volumes.length) spec.volumes = volumes; else delete spec.volumes;
    if (mounts.length) spec.volume_mounts = mounts; else delete spec.volume_mounts;
    wizard.volumeRowsExtra = emptyRows;

    // ConfigMap / Secret 行：名称、可选挂载路径与键值对；空行不写入 spec。
    const collectManaged = (kind, rowLabel) => {
      const prefix = kind === "cm" ? "cm" : "sec";
      const dataKey = kind === "cm" ? "data" : "string_data";
      const items = [];
      const pairExtras = {};
      const seenNames = new Set();
      let blankRows = 0;
      const managedRows = Array.from(form.querySelectorAll(`[data-${prefix}-row]`));
      managedRows.forEach((row, index) => {
        const nameInput = row.querySelector(`[data-${prefix}-name]`);
        const mountInput = row.querySelector(`[data-${prefix}-mount]`);
        const name = nameInput ? nameInput.value.trim() : "";
        const mountPath = mountInput ? mountInput.value.trim() : "";
        const data = {};
        let blankPairs = 0;
        const seenKeys = new Set();
        Array.from(row.querySelectorAll("[data-pair-row]")).forEach((pair) => {
          const keyInput = pair.querySelector(`[data-${prefix}-key]`);
          const valueInput = pair.querySelector(`[data-${prefix}-value]`);
          const key = keyInput ? keyInput.value.trim() : "";
          const value = valueInput ? valueInput.value : "";
          if (!key && !value) {
            blankPairs += 1;
            return;
          }
          if (!key) fail(keyInput, `${rowLabel} ${index + 1}：键名不能为空`);
          else if (!configKeyRe.test(key)) fail(keyInput, `${rowLabel} ${index + 1}：键名只能包含字母、数字、点、下划线或 -`);
          else if (seenKeys.has(key)) fail(keyInput, `${rowLabel} ${index + 1}：键名重复`);
          seenKeys.add(key);
          data[key] = value;
        });
        if (!name && !mountPath && !Object.keys(data).length) {
          blankRows += 1;
          return;
        }
        const itemIndex = items.length;
        if (blankPairs) pairExtras[itemIndex] = blankPairs;
        if (!name) fail(nameInput, `${rowLabel} ${index + 1}：名称不能为空`);
        else if (!dnsLabel.test(name)) fail(nameInput, `${rowLabel} ${index + 1}：名称需符合 DNS-1123`);
        else if (appName && name !== appName && !name.startsWith(appName + "-")) fail(nameInput, `${rowLabel} ${index + 1}：名称必须等于 ${appName} 或以「${appName}-」开头`);
        else if (seenNames.has(name)) fail(nameInput, `${rowLabel} ${index + 1}：名称重复`);
        seenNames.add(name);
        const item = { name };
        if (mountPath) {
          if (!mountPath.startsWith("/")) fail(mountInput, `${rowLabel} ${index + 1}：挂载路径必须是绝对路径`);
          else if (blockedPath(mountPath)) fail(mountInput, `${rowLabel} ${index + 1}：禁止挂载到 ${mountPath}`);
          else if (mountPath.split("/").includes("..")) fail(mountInput, `${rowLabel} ${index + 1}：挂载路径不得包含 ..`);
          item.mount_path = mountPath;
          mountRefs.push({ path: mountPath, input: mountInput, label: `${rowLabel} ${index + 1}` });
        }
        if (Object.keys(data).length) item[dataKey] = data;
        items.push(item);
      });
      return { items, pairExtras, blankRows };
    };
    const cms = collectManaged("cm", "ConfigMap");
    const secs = collectManaged("sec", "Secret");
    if (cms.items.length) spec.config_maps = cms.items; else delete spec.config_maps;
    if (secs.items.length) spec.secrets = secs.items; else delete spec.secrets;
    wizard.cmRowsExtra = cms.blankRows;
    wizard.secRowsExtra = secs.blankRows;
    wizard.cmPairExtras = cms.pairExtras;
    wizard.secPairExtras = secs.pairExtras;
    // envFrom：整组把 ConfigMap / Secret 注入容器环境变量。
    const envFromItems = [];
    let envFromBlank = 0;
    const envFromNameRe = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
    const envFromPrefixRe = /^[A-Za-z_][A-Za-z0-9_]*$/;
    Array.from(form.querySelectorAll("[data-ef-row]")).forEach((row, index) => {
      const kindSel = row.querySelector("[data-ef-kind]");
      const nameInput = row.querySelector("[data-ef-name]");
      const prefixInput = row.querySelector("[data-ef-prefix]");
      const kind = kindSel ? kindSel.value : "config_map";
      const name = nameInput ? nameInput.value.trim() : "";
      const prefix = prefixInput ? prefixInput.value.trim() : "";
      const label = `envFrom ${index + 1}`;
      if (!name && !prefix) {
        envFromBlank += 1;
        return;
      }
      if (!name) fail(nameInput, `${label}：名称不能为空`);
      else if (!envFromNameRe.test(name)) fail(nameInput, `${label}：名称需符合 DNS-1123`);
      if (prefix && !envFromPrefixRe.test(prefix)) fail(prefixInput, `${label}：前缀只能包含字母、数字、下划线，且不以数字开头`);
      const item = {};
      if (prefix) item.prefix = prefix;
      if (kind === "secret") item.secret_ref = name;
      else item.config_map_ref = name;
      envFromItems.push(item);
    });
    if (envFromItems.length) spec.env_from = envFromItems; else delete spec.env_from;
    wizard.envFromRowsExtra = envFromBlank;
    // 全局挂载路径查重：存储卷、ConfigMap、Secret 之间不得互相覆盖。
    const mountOwner = new Map();
    mountRefs.forEach((ref) => {
      if (mountOwner.has(ref.path)) fail(ref.input, `${ref.label}：挂载路径与「${mountOwner.get(ref.path)}」重复`);
      else mountOwner.set(ref.path, ref.label);
    });
  } else if (wizard.step === 3) {
    const path = form.probe_path.value.trim();
    if (!path) fail(form.probe_path, "Readiness 路径不能为空");
    const cport = (spec.ports && spec.ports[0] && spec.ports[0].container_port) || 0;
    const pport = toInt(form.probe_port, 0, 1, 65535);
    if (!pport) fail(form.probe_port, "Readiness 端口不能为空");
    else if (cport && pport !== cport) fail(form.probe_port, `端口必须是容器端口 ${cport}`);
    const probes = {
      readiness: {
        path,
        port: pport,
        initial_delay_seconds: toInt(form.probe_initial, 0, 0, 3600),
        period_seconds: toInt(form.probe_period, 10, 1, 3600),
        timeout_seconds: toInt(form.probe_timeout, 1, 1, 3600),
        failure_threshold: toInt(form.probe_failure, 3, 1, 100),
      },
    };
    const livePath = form.live_path.value.trim();
    if (livePath) {
      probes.liveness = { path: livePath, port: toInt(form.live_port, pport || cport, 1, 65535) };
    }
    spec.probes = probes;
  }
  wizard.raw = spec;
  // 错误定位：把焦点与视口移到第一个出错的字段，避免错误提示在折叠面板里看不到。
  if (firstErrorInput) {
    try {
      firstErrorInput.focus({ preventScroll: true });
      firstErrorInput.scrollIntoView({ block: "center", behavior: "smooth" });
    } catch { /* 老浏览器忽略平滑滚动 */ }
  }
  return errors;
}

function acceptWizardRecommendations() {
  const wizard = state.wizard;
  if (!wizard || !wizard.recommended) {
    toast("当前没有可用的推荐值快照", "warn");
    return;
  }
  wizard.raw = JSON.parse(JSON.stringify(wizard.recommended));
  wizard.dirty = true;
  if (wizard.plan) wizard.planState = { usable: false, invalidated: true };
  toast("已恢复为模型推荐值，请重新确认", "ok");
  renderCurrent();
}

function addVolumeRow() {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  wizard.volumeRowsExtra = (Number(wizard.volumeRowsExtra) || 0) + 1;
  wizard.sections = { ...(wizard.sections || {}), storage: true };
  renderCurrent();
}

function removeVolumeRow(index) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  const rows = Array.from(document.querySelectorAll("[data-volume-row]"));
  const target = rows[index];
  const nameInput = target ? target.querySelector("[data-vol-name]") : null;
  const name = nameInput ? nameInput.value.trim() : "";
  syncWizardForm();
  const spec = wizard.raw;
  if (index < volumeRowPairs(spec).length && name) {
    spec.volumes = (spec.volumes || []).filter((item) => item.name !== name);
    spec.volume_mounts = (spec.volume_mounts || []).filter((item) => item.name !== name);
    if (!spec.volumes.length) delete spec.volumes;
    if (!spec.volume_mounts.length) delete spec.volume_mounts;
  } else {
    wizard.volumeRowsExtra = Math.max(0, (Number(wizard.volumeRowsExtra) || 0) - 1);
  }
  renderCurrent();
}

function addEnvFromRow() {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  const existing = ((wizard.raw.env_from || []).length) + (Number(wizard.envFromRowsExtra) || 0);
  if (existing >= 20) {
    toast("envFrom 数量不能超过 20", "warn");
    return;
  }
  wizard.envFromRowsExtra = (Number(wizard.envFromRowsExtra) || 0) + 1;
  wizard.sections = { ...(wizard.sections || {}), envfrom: true };
  renderCurrent();
}

function removeEnvFromRow(index) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  syncWizardForm();
  const spec = wizard.raw;
  const list = Array.isArray(spec.env_from) ? spec.env_from : [];
  if (index < list.length) {
    const next = list.slice(0, index).concat(list.slice(index + 1));
    if (next.length) spec.env_from = next; else delete spec.env_from;
  } else {
    wizard.envFromRowsExtra = Math.max(0, (Number(wizard.envFromRowsExtra) || 0) - 1);
  }
  renderCurrent();
}

// ConfigMap / Secret 行与键值对的增删：先 sync 吸收已输入内容，再改动 spec 后重渲染。
const maxManagedObjects = 20;
const maxManagedEntries = 50;

function addManagedRow(kind) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  const spec = wizard.raw;
  const existing = ((kind === "cm" ? spec.config_maps : spec.secrets) || []).length
    + Math.max(0, Number(kind === "cm" ? wizard.cmRowsExtra : wizard.secRowsExtra) || 0);
  if (existing >= maxManagedObjects) {
    toast(`${kind === "cm" ? "ConfigMap" : "Secret"} 数量不能超过 ${maxManagedObjects}`, "warn");
    return;
  }
  if (kind === "cm") wizard.cmRowsExtra = (Number(wizard.cmRowsExtra) || 0) + 1;
  else wizard.secRowsExtra = (Number(wizard.secRowsExtra) || 0) + 1;
  wizard.sections = { ...(wizard.sections || {}), config: true };
  renderCurrent();
}

function removeManagedRow(kind, index) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  syncWizardForm();
  const spec = wizard.raw;
  const listKey = kind === "cm" ? "config_maps" : "secrets";
  const dataKey = kind === "cm" ? "data" : "string_data";
  const list = spec[listKey] || [];
  const shiftExtras = (extras) => {
    const next = {};
    Object.entries(extras || {}).forEach(([key, value]) => {
      const n = Number(key);
      if (n === index) return;
      next[n > index ? n - 1 : n] = value;
    });
    return next;
  };
  if (index < list.length) {
    const next = list.slice(0, index).concat(list.slice(index + 1));
    if (next.length) spec[listKey] = next; else delete spec[listKey];
    if (kind === "cm") wizard.cmPairExtras = shiftExtras(wizard.cmPairExtras);
    else wizard.secPairExtras = shiftExtras(wizard.secPairExtras);
  } else if (kind === "cm") {
    wizard.cmRowsExtra = Math.max(0, (Number(wizard.cmRowsExtra) || 0) - 1);
  } else {
    wizard.secRowsExtra = Math.max(0, (Number(wizard.secRowsExtra) || 0) - 1);
  }
  renderCurrent();
}

function addManagedPair(kind, rowIndex) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  const spec = wizard.raw;
  const dataKey = kind === "cm" ? "data" : "string_data";
  const extrasKey = kind === "cm" ? "cmPairExtras" : "secPairExtras";
  const rowsExtraKey = kind === "cm" ? "cmRowsExtra" : "secRowsExtra";
  const list = spec[kind === "cm" ? "config_maps" : "secrets"] || [];
  const derived = rowIndex < list.length ? Object.keys(list[rowIndex][dataKey] || {}).length : 0;
  const extras = wizard[extrasKey] = wizard[extrasKey] || {};
  const blank = Math.max(0, Number(extras[rowIndex]) || 0);
  if (derived + blank >= maxManagedEntries) {
    toast("单个对象的键不能超过 " + maxManagedEntries, "warn");
    return;
  }
  // 对空行添加键值：空行本身保留为待填行，键值写在空行内。
  if (rowIndex >= list.length && !extras[rowIndex] && !(Number(wizard[rowsExtraKey]) > 0)) return;
  extras[rowIndex] = blank + 1;
  renderCurrent();
}

function removeManagedPair(kind, rowIndex, pairIndex) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  syncWizardForm();
  const spec = wizard.raw;
  const dataKey = kind === "cm" ? "data" : "string_data";
  const list = spec[kind === "cm" ? "config_maps" : "secrets"] || [];
  const extrasKey = kind === "cm" ? "cmPairExtras" : "secPairExtras";
  const extras = wizard[extrasKey] = wizard[extrasKey] || {};
  if (rowIndex < list.length) {
    const data = list[rowIndex][dataKey];
    const keys = data ? Object.keys(data) : [];
    if (pairIndex < keys.length) {
      delete data[keys[pairIndex]];
      if (!Object.keys(data).length) delete list[rowIndex][dataKey];
    } else {
      extras[rowIndex] = Math.max(0, (Number(extras[rowIndex]) || 0) - 1);
    }
  } else {
    extras[rowIndex] = Math.max(0, (Number(extras[rowIndex]) || 0) - 1);
  }
  renderCurrent();
}

// ---------- 向导：结构化 env 编辑与配置示例（预设） ----------
function addEnvRow() {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  if (!Array.isArray(wizard.envDrafts)) wizard.envDrafts = [];
  const existing = (Array.isArray(wizard.raw.env) ? wizard.raw.env.length : 0) + wizard.envDrafts.length;
  if (existing >= 50) {
    toast("环境变量数量不能超过 50", "warn");
    return;
  }
  wizard.envDrafts.push({ name: "", value: "" });
  wizard.envRowsExtra = wizard.envDrafts.length;
  renderCurrent();
}

function removeEnvRow(index) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  syncWizardForm();
  const list = Array.isArray(wizard.raw.env) ? wizard.raw.env : [];
  if (Number.isInteger(index) && index >= 0 && index < list.length) {
    wizard.raw.env = list.slice(0, index).concat(list.slice(index + 1));
  } else {
    const draftIdx = index - list.length;
    if (Array.isArray(wizard.envDrafts) && draftIdx >= 0 && draftIdx < wizard.envDrafts.length) {
      wizard.envDrafts.splice(draftIdx, 1);
    }
    wizard.envRowsExtra = Array.isArray(wizard.envDrafts) ? wizard.envDrafts.length : Math.max(0, (Number(wizard.envRowsExtra) || 0) - 1);
  }
  renderCurrent();
}

function toggleWizardSection(section) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw || !section) return;
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  const spec = wizard.raw;
  let hasContent = false;
  if (section === "storage") hasContent = volumeRowPairs(spec).length > 0;
  else if (section === "config") hasContent = managedRowList(spec, "cm").length + managedRowList(spec, "sec").length > 0;
  else if (section === "envfrom") hasContent = (spec.env_from || []).length > 0;
  const current = wizardSectionOpen(wizard, section, hasContent);
  wizard.sections = { ...(wizard.sections || {}), [section]: !current };
  renderCurrent();
}

// 配置示例：把常见组合一键写入规格，用户只需在预填值上少量修改。
function wizardPreset(preset, data = {}) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw) return;
  // 先吸收当前输入；即使存在校验问题也继续载入示例（示例本身就是修复入口）。
  syncWizardForm();
  const spec = wizard.raw;
  const appName = (spec.app && spec.app.name) || "app";
  const project = projectOf(wizard.projectId);
  const envs = project ? projectEnvironmentsOf(project.id) : [];
  const envInfo = envs.find((item) => item.name === wizard.environment);
  const target = state.targets.find((item) => item.id === ((envInfo && envInfo.target_id) || (project && project.target_id)));
  const baseDomain = (target && target.base_domain) || "";
  const containerPort = (spec.ports && spec.ports[0] && spec.ports[0].container_port) || 0;
  const fallbackHost = `${appName}.${baseDomain || "example.com"}`;
  let message = "";
  switch (preset) {
    case "ingress-https": {
      const prev = spec.ingress || {};
      spec.ingress = {
        enabled: true,
        tls: true,
        host: prev.host || fallbackHost,
        path: prev.path || "/",
        path_type: prev.path_type || "Prefix",
        tls_secret: prev.tls_secret || `${appName}-tls`,
      };
      message = `已载入 HTTPS 示例：${spec.ingress.host}`;
      break;
    }
    case "ingress-http": {
      const prev = spec.ingress || {};
      spec.ingress = {
        enabled: true,
        tls: false,
        host: prev.host || fallbackHost,
        path: prev.path || "/",
        path_type: prev.path_type || "Prefix",
        tls_secret: "",
      };
      message = `已载入仅 HTTP 示例：${spec.ingress.host}`;
      break;
    }
    case "ingress-off":
      spec.ingress = { enabled: false, tls: false, host: "", path: "/", path_type: "Prefix", tls_secret: "" };
      message = "已关闭对外访问，仅集群内 Service 可用";
      break;
    case "volume-data": {
      const volumes = Array.isArray(spec.volumes) ? spec.volumes : [];
      if (volumes.some((item) => item && item.name === "data")) {
        message = "已存在名为 data 的存储卷";
        break;
      }
      spec.volumes = volumes.concat([{ name: "data", persistent_volume_claim: { claim_name: `${appName}-data`, read_only: false } }]);
      spec.volume_mounts = (Array.isArray(spec.volume_mounts) ? spec.volume_mounts : []).concat([{ name: "data", mount_path: "/data", sub_path: "", read_only: false }]);
      message = `已添加 data 卷（PVC ${appName}-data），请确认名称与集群一致`;
      break;
    }
    case "env-basic": {
      spec.env = Array.isArray(spec.env) ? spec.env : [];
      const names = new Set(spec.env.map((item) => item && item.name));
      let added = 0;
      Object.entries({ APP_ENV: "production", TZ: "Asia/Shanghai", LOG_LEVEL: "info" }).forEach(([name, value]) => {
        if (!names.has(name)) { spec.env.push({ name, value }); added += 1; }
      });
      message = added ? `已补充 ${added} 个基础环境变量` : "基础环境变量已存在";
      break;
    }
    case "env-web": {
      spec.env = Array.isArray(spec.env) ? spec.env : [];
      if (spec.env.some((item) => item && item.name === "PORT")) {
        message = "PORT 已存在";
        break;
      }
      const port = String(containerPort || 8080);
      spec.env.push({ name: "PORT", value: port });
      message = `已添加 PORT=${port}`;
      break;
    }
    case "env-timezone": {
      spec.env = Array.isArray(spec.env) ? spec.env : [];
      const existing = spec.env.find((item) => item && item.name === "TZ");
      if (existing) existing.value = "Asia/Shanghai";
      else spec.env.push({ name: "TZ", value: "Asia/Shanghai" });
      message = "已设置 TZ=Asia/Shanghai";
      break;
    }
    case "port-80":
    case "port-3000":
    case "port-8080": {
      const port = Number(preset.split("-")[1]);
      const prev = (spec.ports && spec.ports[0]) || {};
      spec.ports = [{ name: prev.name || "http", container_port: port, service_port: port, protocol: prev.protocol || "TCP" }];
      message = `已设置容器/Service 端口为 ${port}`;
      break;
    }
    case "res-small":
    case "res-standard":
    case "res-large": {
      const map = {
        "res-small": ["100m", "128Mi", "500m", "512Mi"],
        "res-standard": ["250m", "256Mi", "1", "1Gi"],
        "res-large": ["500m", "512Mi", "2", "2Gi"],
      };
      const [cpuReq, memReq, cpuLim, memLim] = map[preset];
      spec.resources = { requests: { cpu: cpuReq, memory: memReq }, limits: { cpu: cpuLim, memory: memLim } };
      message = "已载入资源配置示例，可按实际压测调整";
      break;
    }
    case "probe-healthz":
    case "probe-ready":
    case "probe-root": {
      const pathMap = { "probe-healthz": "/healthz", "probe-ready": "/ready", "probe-root": "/" };
      const prev = (spec.probes && spec.probes.readiness) || {};
      spec.probes = {
        ...(spec.probes || {}),
        readiness: {
          ...prev,
          path: pathMap[preset],
          port: containerPort || prev.port || 80,
          initial_delay_seconds: prev.initial_delay_seconds || 0,
          period_seconds: prev.period_seconds || 10,
          timeout_seconds: prev.timeout_seconds || 1,
          failure_threshold: prev.failure_threshold || 3,
        },
      };
      message = `Readiness 路径已设为 ${pathMap[preset]}`;
      break;
    }
    case "liveness-livez": {
      spec.probes = {
        ...(spec.probes || {}),
        liveness: { path: "/livez", port: containerPort || 80 },
      };
      message = "已启用 Liveness /livez";
      break;
    }
    case "cm-example": {
      const name = `${appName}-config`;
      spec.config_maps = Array.isArray(spec.config_maps) ? spec.config_maps : [];
      if (spec.config_maps.some((item) => item && item.name === name)) {
        message = `已存在 ConfigMap ${name}`;
        break;
      }
      spec.config_maps.push({ name, data: { APP_ENV: "production", LOG_LEVEL: "info" } });
      wizard.sections = { ...(wizard.sections || {}), config: true };
      message = `已添加 ConfigMap ${name} 示例，可直接改键值`;
      break;
    }
    case "secret-example": {
      const name = `${appName}-secret`;
      spec.secrets = Array.isArray(spec.secrets) ? spec.secrets : [];
      if (spec.secrets.some((item) => item && item.name === name)) {
        message = `已存在 Secret ${name}`;
        break;
      }
      spec.secrets.push({ name, string_data: { API_KEY: "replace-with-secret" } });
      wizard.sections = { ...(wizard.sections || {}), config: true };
      message = `已添加 Secret ${name} 示例，请替换示例值`;
      break;
    }
    case "envfrom": {
      const kind = data.kind === "secret" ? "secret" : "config_map";
      const name = String(data.name || "").trim();
      if (!name) break;
      spec.env_from = Array.isArray(spec.env_from) ? spec.env_from : [];
      const exists = spec.env_from.some((item) => item && (item.secret_ref === name || item.config_map_ref === name));
      if (exists) {
        message = `已在 envFrom 中引用 ${name}`;
        break;
      }
      spec.env_from.push(kind === "secret" ? { secret_ref: name } : { config_map_ref: name });
      wizard.sections = { ...(wizard.sections || {}), envfrom: true };
      message = `已整组注入 ${name}`;
      break;
    }
    default:
      return;
  }
  wizard.dirty = true;
  renderCurrent();
  if (message) toast(message, "ok");
}

function wizardGoto(step) {
  const wizard = state.wizard;
  if (!wizard) return;
  if (step > 1 && !wizard.raw) {
    toast("请先在步骤 1 生成 AppSpec", "warn");
    return;
  }
  if (wizard.step <= 3) syncWizardForm();
  if (wizard.plan && wizard.dirty) wizard.planState = { usable: false, invalidated: true };
  wizard.step = Math.min(4, Math.max(1, step));
  renderCurrent();
}

function wizardNext() {
  const wizard = state.wizard;
  if (!wizard) return;
  if (!wizard.raw) {
    toast("请先在步骤 1 生成 AppSpec", "warn");
    return;
  }
  if (syncWizardForm().length) {
    toast("请先修正表单错误", "err");
    return;
  }
  if (wizard.plan && wizard.dirty) wizard.planState = { usable: false, invalidated: true };
  wizard.step = Math.min(4, wizard.step + 1);
  renderCurrent();
}

function wizardPrev() {
  const wizard = state.wizard;
  if (!wizard) return;
  if (wizard.step <= 3) syncWizardForm();
  if (wizard.plan && wizard.dirty) wizard.planState = { usable: false, invalidated: true };
  wizard.step = Math.max(1, wizard.step - 1);
  renderCurrent();
}

async function wizardGenerate(button) {
  const wizard = state.wizard;
  if (!wizard) return;
  const projectSelect = $("[data-wizard-project]");
  const buildSelect = $("[data-wizard-build]");
  const artifactSelect = $("[data-wizard-artifact]");
  const syncInput = $("[data-wizard-sync]");
  const aiSelect = $("[data-wizard-ai]");
  const envSelect = $("[data-wizard-env]");
  const projectId = projectSelect ? projectSelect.value : wizard.projectId;
  const buildId = buildSelect ? buildSelect.value : wizard.buildId;
  const artifactId = artifactSelect ? artifactSelect.value : (wizard.artifactId || "");
  const syncCluster = syncInput ? syncInput.checked : wizard.syncCluster !== false;
  const aiProvider = aiSelect ? aiSelect.value : (wizard.aiProvider || "auto");
  const environment = envSelect ? envSelect.value : (wizard.environment || "");
  wizard.environment = environment;
  if (!projectId || (!buildId && !artifactId)) {
    toast("请选择项目与成功构建", "warn");
    return;
  }
  setBusy(button, true);
  try {
    await generateWizardSpec(projectId, buildId, artifactId, { syncCluster, aiProvider, environment });
    toast(`AppSpec 已生成（填充率 ${Math.round((state.wizard.flowFillRate || 0) * 100)}%）`, "ok");
    renderCurrent();
  } catch (err) {
    wizard.error = err.message;
    showApiError(err);
    renderCurrent();
  } finally {
    setBusy(button, false);
  }
}

async function generateWizardSpec(projectId, buildId, artifactId = "", options = {}) {
  const body = {};
  if (buildId) body.build_id = buildId;
  if (artifactId) body.artifact_id = artifactId;
  if (options.syncCluster === false) body.sync_cluster = false;
  if (options.aiProvider && options.aiProvider !== "auto") body.ai_provider = options.aiProvider;
  if (options.environment) body.environment = options.environment;
  const data = await api(`/spaces/${state.space.id}/projects/${projectId}/specs/generate`, {
    method: "POST",
    body,
  });
  Object.assign(state.wizard, {
    projectId,
    buildId,
    artifactId,
    environment: options.environment || "",
    step: 1,
    raw: data.spec.app_spec,
    recommended: JSON.parse(JSON.stringify(data.spec.app_spec)),
    specId: data.spec.id,
    evidence: data.evidence,
    validation: data.validation,
    artifact: data.artifact,
    ai: data.ai,
    clusterSync: data.cluster_sync || (data.evidence && data.evidence.cluster_sync) || null,
    syncCluster: options.syncCluster !== false,
    aiProvider: options.aiProvider || "auto",
    plan: null,
    planState: null,
    dirty: false,
    error: "",
    volumeRowsExtra: 0,
    envFromRowsExtra: 0,
    cmRowsExtra: 0,
    secRowsExtra: 0,
    cmPairExtras: {},
    secPairExtras: {},
    flowFillRate: data.fill_rate || 0,
  });
  state.loadedAt.details[projectId] = 0;
  return data;
}

// 示例项目「一键部署」：自动生成并确认 AppSpec，但仍需用户点击最终「确认并部署」。
async function autoDemoWizard() {
  const wizard = state.wizard;
  if (!wizard || !wizard.projectId || !wizard.buildId) return;
  try {
    await generateWizardSpec(wizard.projectId, wizard.buildId, wizard.artifactId || "");
    const data = await api(`/specs/${wizard.specId}/confirm`, { method: "POST", body: {} });
    wizard.plan = { ...data.plan, manifest: data.manifest, diff: data.diff };
    wizard.planState = data.state;
    wizard.planWarnings = data.plan_warnings || [];
    wizard.validation = { ...(wizard.validation || {}), status: "CONFIRMED" };
    wizard.step = 4;
    wizard.dirty = false;
    toast("推荐配置与 DeployPlan 已就绪；确认后部署", "ok");
  } catch (err) {
    wizard.error = err.message || "自动生成失败，请手动检查";
    toast("自动生成失败，已回到手动步骤", "warn");
  }
}

async function saveWizardSpec(announce) {
  const wizard = state.wizard;
  if (!wizard || !wizard.raw || !wizard.specId) return false;
  if (syncWizardForm().length) return false;
  const data = await api(`/specs/${wizard.specId}`, {
    method: "PATCH",
    body: { app_spec: wizard.raw },
  });
  wizard.raw = data.spec.app_spec;
  wizard.specId = data.spec.id;
  wizard.planWarnings = [];
  wizard.validation = data.validation;
  wizard.evidence = data.evidence;
  wizard.dirty = false;
  if (wizard.plan) wizard.planState = { usable: false, invalidated: true };
  if (announce) toast("已保存并重新校验", "ok");
  return true;
}

async function wizardSave(button) {
  setBusy(button, true);
  try {
    if (!state.wizard || !state.wizard.specId) {
      toast("请先生成 AppSpec", "warn");
      return;
    }
    if (!(await saveWizardSpec(true))) {
      toast("请先修正表单错误", "err");
      return;
    }
    renderCurrent();
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(button, false);
  }
}

async function wizardConfirm(button) {
  const wizard = state.wizard;
  if (!wizard) return;
  if (!wizard.raw || !wizard.specId) {
    toast("请先生成 AppSpec", "warn");
    return;
  }
  const wizardProject = projectOf(wizard.projectId);
  if (wizardProject && !wizardProject.target_id) {
    wizard.step = 1;
    wizard.error = "部署前置检查未通过：项目未绑定 Kubernetes target，请先补齐再确认。";
    toast("项目未绑定 Kubernetes target，无法生成 DeployPlan", "err");
    renderCurrent();
    return;
  }
  setBusy(button, true);
  try {
    if (!(await saveWizardSpec(false))) {
      toast("请先修正表单错误", "err");
      return;
    }
    const data = await api(`/specs/${wizard.specId}/confirm`, { method: "POST", body: {} });
    wizard.plan = { ...data.plan, manifest: data.manifest, diff: data.diff };
    wizard.planState = data.state;
    wizard.planWarnings = data.plan_warnings || [];
    wizard.validation = { ...(wizard.validation || {}), status: "CONFIRMED" };
    wizard.dirty = false;
    wizard.step = 4;
    toast("DeployPlan 已生成，请在有效期内确认部署", "ok");
    renderCurrent();
  } catch (err) {
    showApiError(err);
    try {
      const fresh = await api(`/specs/${wizard.specId}`);
      wizard.raw = fresh.spec.app_spec || wizard.raw;
      wizard.validation = fresh.spec.validation || wizard.validation;
      wizard.evidence = fresh.spec.evidence || wizard.evidence;
    } catch { /* 保留原状态 */ }
    renderCurrent();
  } finally {
    setBusy(button, false);
  }
}

async function wizardDeploy(button) {
  const wizard = state.wizard;
  if (!wizard || !wizard.plan) return;
  if (wizard.planState && wizard.planState.usable === false) {
    toast("DeployPlan 已失效或过期，请重新确认", "err");
    return;
  }
  setBusy(button, true);
  try {
    const data = await api(`/plans/${wizard.plan.plan_hash}/deploy`, { method: "POST", body: {} });
    if (data.status === "pending_approval" || (data.approval && !data.deployment)) {
      bumpFlowClicks();
      toast(`已提交环境审批，需要 ${data.approval?.required_approvals || 1} 位审批人同意`, "ok");
      state.loadedAt.deps = {};
      navigate(`#/projects/${wizard.projectId}/deployments`);
      return;
    }
    bumpFlowClicks();
    toast("部署已提交，正在执行", "ok");
    state.loadedAt.deps = {};
    navigate(`#/deployments/${data.deployment.id}`);
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function wizardChangeProject(projectId) {
  const wizard = state.wizard;
  if (!wizard) return;
  Object.assign(wizard, {
    projectId,
    buildId: "",
    artifactId: "",
    raw: null,
    specId: null,
    evidence: null,
    validation: null,
    artifact: null,
    plan: null,
    planState: null,
    dirty: false,
    error: "",
    volumeRowsExtra: 0,
    envDrafts: [],
    envRowsExtra: 0,
    envExpanded: false,
    envFromRowsExtra: 0,
    sections: {},
    cmRowsExtra: 0,
    secRowsExtra: 0,
    cmPairExtras: {},
    secPairExtras: {},
  });
  try {
    await Promise.all([
      loadProjectDetail(projectId, true),
      loadProjectImages(projectId, true),
      loadProjectEnvironments(projectId, true).catch(() => {}),
    ]);
  } catch (err) {
    toast(err.message, "err");
  }
  const envNames = projectEnvironmentsOf(projectId).map((env) => env.name);
  wizard.environment = envNames.includes(wizard.environment) ? wizard.environment : (envNames[0] || "");
  const detail = detailOf(projectId);
  const builds = ((detail && detail.builds) || []).filter((build) => build.status === "SUCCEEDED");
  if (builds.length) wizard.buildId = builds[0].id;
  const images = projectImagesOf(projectId);
  if (images.length) {
    const matched = images.find((img) => img.build_id === wizard.buildId) || images[0];
    wizard.artifactId = matched.id;
    if (!wizard.buildId) wizard.buildId = matched.build_id;
  }
  renderCurrent();
}

// ---------- 构建 / 部署动作 ----------
async function cancelBuild(id) {
  try {
    await api(`/builds/${id}/cancel`, { method: "POST", body: {} });
    toast("已请求取消构建", "warn");
    await loadBuild(id, true).catch(() => {});
    if (state.route.name === "build" && state.route.id === id) renderCurrent();
  } catch (err) {
    showApiError(err);
  }
}

async function rebuild(projectId, ref, buildID = "") {
  const project = projectOf(projectId);
  if (project && project.status !== "READY") {
    toast("项目尚未通过校验，请先在项目页重新校验", "warn");
    return;
  }
  const registryID = (project && project.registry_credential_id) || (registryCredentials()[0] && registryCredentials()[0].id) || "";
  if (!registryID) {
    toast("构建前需要镜像仓库凭证，先创建一个", "warn");
    openCredentialDrawer("registry");
    return;
  }
  let buildArgs = {};
  if (buildID) {
    const detail = detailOf(projectId);
    const projectBuild = ((detail && detail.builds) || []).find((item) => item.id === buildID);
    const loaded = state.buildData && state.buildData.data && state.buildData.data.build;
    const source = projectBuild || (loaded && loaded.id === buildID ? loaded : null);
    buildArgs = parseBuildArgsObject(source && source.build_args);
  }
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/builds`, {
      method: "POST",
      body: { ref: ref || "", registry_credential_id: registryID, build_args: buildArgs },
    });
    toast(data.deduplicated ? "命中幂等键，复用已有构建" : "构建已触发", "ok");
    state.loadedAt.details[projectId] = 0;
    navigate(`#/builds/${data.build.id}`);
  } catch (err) {
    showApiError(err);
  }
}

async function previewRollback(id, targetRevision = 0) {
  try {
    const body = { apply: false };
    if (Number(targetRevision) > 0) body.target_revision = Number(targetRevision);
    const data = await api(`/deployments/${id}/rollback`, { method: "POST", body });
    const targetRev = data.target_revision || data.previous_revision;
    const diff = data.diff || {};
    const diffText = diff.app_spec_diff || "";
    const digestNotice = diff.digest_changed === undefined
      ? ""
      : diff.digest_changed
        ? notice("info", `镜像 digest 将变更：${truncHtml(diff.current_image_digest, 24)} → ${truncHtml(diff.target_image_digest, 24)}`)
        : notice("ok", "镜像 digest 不变。");
    const diffHTML = diffText
      ? `<details class="advanced" open><summary>AppSpec 差异（当前 revision ${esc(diff.current_revision)} → 目标 revision ${esc(diff.target_revision)}）</summary><div class="advanced-body"><pre class="log">${esc(diffText)}</pre></div></details>`
      : (diff.app_spec_changed === false ? notice("ok", "AppSpec 与当前 revision 无差异。") : "");
    openModal("确认回滚", `
      <p>将回滚到历史成功 revision <b>${esc(targetRev)}</b>，复用历史镜像 digest：</p>
      <p class="mono">${truncHtml(data.target_digest || data.previous_digest, 34, "")}</p>
      ${digestNotice}
      ${diffHTML}
      ${notice("warn", "回滚会创建新的 deployment revision，不重新构建；确认后立即执行。")}
      <details class="advanced"><summary>回滚将应用的清单</summary><div class="advanced-body"><pre class="log">${esc(data.manifest || "")}</pre></div></details>
    `, `<button class="btn" type="button" data-action="close-modal">取消</button>
      <button class="btn danger" type="button" data-action="do-rollback" data-id="${esc(id)}" data-target-revision="${esc(targetRev)}">确认回滚</button>`);
  } catch (err) {
    showApiError(err);
  }
}

async function applyRollback(id, targetRevision = 0) {
  const button = $('[data-action="do-rollback"]');
  setBusy(button, true);
  try {
    const body = { apply: true };
    if (Number(targetRevision) > 0) body.target_revision = Number(targetRevision);
    const data = await api(`/deployments/${id}/rollback`, { method: "POST", body });
    closeModal();
    toast("回滚已提交", "ok");
    state.loadedAt.deps = {};
    navigate(`#/deployments/${data.deployment.id}`);
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function previewPromote(id, projectId, env) {
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/environments/${encodeURIComponent(env)}/promote`, {
      method: "POST",
      body: { apply: false, from_deployment_id: id },
    });
    const needsApproval = !!data.approval_required;
    openModal(`晋级到 ${env}`, `
      <p>从 <b>${esc(data.from_environment || "上一环境")}</b> 的成功部署晋级到 <b>${esc(env)}</b>，复用镜像 digest，不重新构建：</p>
      <p class="mono">${truncHtml(data.source_deployment && data.source_deployment.image_digest, 34, "")}</p>
      ${needsApproval
        ? notice("warn", `目标环境开启了审批保护：需要 <b>${esc(String(data.required_approvals || 1))}</b> 位不同审批人同意（发起人不能审批自己的请求）；确认后只提交审批，审批通过后才会部署。`)
        : notice("warn", "将为目标环境重新生成 AppSpec、创建 DeployPlan 并部署到该环境 target；确认后立即执行。")}
      <details class="advanced" ${data.diff ? "open" : ""}><summary>目标环境清单差异</summary><div class="advanced-body"><pre class="log">${esc(data.diff || data.manifest || "")}</pre></div></details>
    `, `<button class="btn" type="button" data-action="close-modal">取消</button>
      <button class="btn primary" type="button" data-action="do-promote" data-id="${esc(id)}" data-project="${esc(projectId)}" data-env="${esc(env)}">${needsApproval ? "提交审批" : "确认晋级并部署"}</button>`);
  } catch (err) {
    showApiError(err);
  }
}

async function applyPromote(id, projectId, env) {
  const button = $('[data-action="do-promote"]');
  setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/environments/${encodeURIComponent(env)}/promote`, {
      method: "POST",
      body: { apply: true, from_deployment_id: id },
    });
    closeModal();
    if (data.status === "pending_approval" || (data.approval && !data.deployment)) {
      toast(`已提交晋级审批，需要 ${data.approval?.required_approvals || 1} 位审批人同意`, "ok");
      state.loadedAt.deps = {};
      navigate(`#/projects/${projectId}/deployments`);
      return;
    }
    toast(`已晋级到 ${env}`, "ok");
    state.loadedAt.deps = {};
    navigate(`#/deployments/${data.deployment.id}`);
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function openApprovalDecisionModal(projectId, approvalId, decision) {
  const entry = state.projectApprovals[projectId];
  const item = ((entry && entry.items) || []).find((approval) => approval.id === approvalId);
  const isApprove = decision === "APPROVE";
  openModal(isApprove ? "同意环境审批" : "拒绝环境审批", `
    <p>${isApprove ? "同意后计入该请求的审批人数；达到要求人数时平台会立即创建并执行部署。" : "拒绝会立即结束该审批请求，不会执行部署。"}</p>
    ${item ? `<p class="hint">目标环境 <b>${esc(item.target_environment)}</b> · 同意 ${(item.votes || []).filter((vote) => vote.decision === "APPROVE").length}/${esc(String(item.required_approvals || 1))} · digest ${truncHtml(item.image_digest, 19)}</p>` : ""}
    <label class="field">审批意见（可选）<textarea id="approval-comment" maxlength="500" rows="3" placeholder="填写审批说明"></textarea></label>
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn ${isApprove ? "primary" : "danger"}" type="button" data-action="do-approval-decision" data-decision="${esc(decision)}" data-id="${esc(approvalId)}" data-project="${esc(projectId)}">${isApprove ? "确认同意" : "确认拒绝"}</button>`);
}

async function applyApprovalDecision(projectId, approvalId, decision, button) {
  setBusy(button, true);
  try {
    const commentNode = $("#approval-comment");
    const comment = commentNode ? commentNode.value.trim() : "";
    const path = decision === "APPROVE" ? "approve" : "reject";
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/approvals/${approvalId}/${path}`, {
      method: "POST",
      body: { comment },
    });
    closeModal();
    if (data.deployment) {
      toast(decision === "APPROVE" ? "审批通过，部署已执行" : "已拒绝", "ok");
      state.loadedAt.deps = {};
      navigate(`#/deployments/${data.deployment.id}`);
      return;
    }
    if (decision === "REJECT") toast("已拒绝该审批请求", "ok");
    else if (data.status === "APPROVED") toast("审批已通过，正在执行部署", "ok");
    else toast("已同意，等待其他审批人处理", "ok");
    await loadProjectApprovals(projectId, true).catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function remindApproval(projectId, approvalId, button) {
  setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/approvals/${approvalId}/remind`, {
      method: "POST",
      body: {},
    });
    toast(`已催办审批（第 ${data.approval?.reminder_count || 1} 次）`, "ok");
    await loadProjectApprovals(projectId, true).catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function cancelApproval(projectId, approvalId, button) {
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/projects/${projectId}/approvals/${approvalId}/cancel`, {
      method: "POST",
      body: { comment: "" },
    });
    toast("审批请求已取消", "ok");
    await loadProjectApprovals(projectId, true).catch(() => {});
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function executeApproval(projectId, approvalId, button) {
  setBusy(button, true);
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/approvals/${approvalId}/execute`, {
      method: "POST",
      body: {},
    });
    toast("已重新执行审批通过的部署", "ok");
    state.loadedAt.deps = {};
    if (data.deployment) navigate(`#/deployments/${data.deployment.id}`);
    else renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function previewRetry(id) {
  try {
    const data = await api(`/deployments/${id}/retry`, { method: "POST", body: { apply: false } });
    openModal("重试部署", `
      <p>沿用该部署的同一 spec 重新生成 plan（不修改 spec、不新增 spec revision）：</p>
      <p class="mono" data-full="${esc(data.plan.plan_hash || "")}">plan ${esc(shortDigest(data.plan.plan_hash, 20))}</p>

      ${data.approval_required
        ? notice("warn", `目标环境开启了审批保护：需要 <b>${esc(String(data.required_approvals || 1))}</b> 位不同审批人同意；确认后只提交审批，审批通过后才会部署。`)
        : notice("warn", "确认后立即执行，会创建新的 deployment revision。")}
      <details class="advanced" ${data.plan.diff_yaml ? "open" : ""}><summary>与原清单的差异</summary><div class="advanced-body"><pre class="log">${esc(data.plan.diff_yaml || "无变更")}</pre></div></details>
    `, `<button class="btn" type="button" data-action="close-modal">取消</button>
      <button class="btn primary" type="button" data-action="do-retry" data-id="${esc(id)}">${data.approval_required ? "提交审批" : "确认重试"}</button>`);
  } catch (err) {
    showApiError(err);
  }
}

async function applyRetry(id) {
  const button = $('[data-action="do-retry"]');
  setBusy(button, true);
  try {
    const data = await api(`/deployments/${id}/retry`, { method: "POST", body: { apply: true } });
    closeModal();
    if (data.status === "pending_approval" || (data.approval && !data.deployment)) {
      toast(`已提交环境审批，需要 ${data.approval?.required_approvals || 1} 位审批人同意`, "ok");
      const projectId = state.deployment && state.deployment.data && state.deployment.data.deployment.project_id;
      state.loadedAt.deps = {};
      if (projectId) navigate(`#/projects/${projectId}/deployments`);
      else renderCurrent();
      return;
    }
    toast("重试已提交", "ok");
    state.loadedAt.deps = {};
    navigate(`#/deployments/${data.deployment.id}`);
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function probeTarget(id) {
  try {
    const data = await api(`/spaces/${state.space.id}/targets/${id}/probe`, { method: "POST", body: {} });
    const warnings = (data && data.probe && data.probe.warnings) || [];
    toast(warnings.length ? `自检通过，配额快照已刷新（${warnings.length} 条提示）` : "目标权限自检通过，配额快照已刷新", "ok");
  } catch (err) {
    showApiError(err);
  }
  await loadBase();
  renderCurrent();
}

function confirmDeleteTarget(id) {
  openModal("删除 K8s 目标", `
    <p>删除后该 target 不再出现在列表中；已被部署计划或部署记录引用的 target 不能删除。</p>
    ${notice("warn", "删除 target 不会撤销其凭证，凭证需在「凭证与仓库」中单独撤销。")}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-delete-target" data-id="${esc(id)}">确认删除</button>`);
}

async function deleteTarget(id) {
  const button = $('[data-action="do-delete-target"]');
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/targets/${id}`, { method: "DELETE", body: {} });
    closeModal();
    toast("target 已删除", "ok");
    await loadBase();
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function confirmRevoke(id) {
  const cred = (state.creds || []).find((item) => item.id === id);
  let data = null;
  try {
    data = await api(`/spaces/${state.space.id}/credentials/${id}/references`);
  } catch {
    data = null;
  }
  const refs = (data && data.references) || {};
  const targets = refs.targets || [];
  const sourceProjects = refs.source_projects || [];
  const registryProjects = refs.registry_projects || [];
  const total = data ? Number(data.total || 0) : Number((cred && cred.usage_count) || 0);
  const listItem = (label, name) => `<li>${esc(label)}：${esc(name)}</li>`;
  const refList = total
    ? `<div class="notice warn"><b>该凭证仍被 ${total} 处引用：</b><ul style="margin:6px 0 0 18px">${targets.slice(0, 8).map((item) => listItem("Target", `${item.name}（${item.namespace}）`)).join("")}${sourceProjects.slice(0, 8).map((item) => listItem("项目源码", item.name)).join("")}${registryProjects.slice(0, 8).map((item) => listItem("项目镜像仓库", item.name)).join("")}${total > 16 ? `<li>… 另有 ${total - 16} 处</li>` : ""}</ul><p style="margin:8px 0 0">强制撤销后，这些引用将在下次构建或部署时失败；请确认已准备替代凭证或即将同步解除引用。</p></div>`
    : notice("info", "该凭证当前未被 target 或项目引用。");
  openModal("撤销凭证", `
    <p>撤销后使用该凭证的项目与目标将无法继续构建或部署，操作不可恢复。</p>
    ${refList}
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn danger" type="button" data-action="do-revoke" data-id="${esc(id)}" data-force="${total > 0 ? "1" : "0"}">${total > 0 ? "仍然强制撤销" : "确认撤销"}</button>`);
}

async function revokeCredential(id, force = false) {
  const button = $('[data-action="do-revoke"]');
  setBusy(button, true);
  try {
    await api(`/spaces/${state.space.id}/credentials/${id}${force ? "?force=true" : ""}`, { method: "DELETE", body: {} });
    closeModal();
    toast(force ? "凭证已强制撤销" : "凭证已撤销", "ok");
    await loadBase();
    renderCurrent();
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

async function openCredentialReferences(id) {
  const cred = (state.creds || []).find((item) => item.id === id);
  try {
    const data = await api(`/spaces/${state.space.id}/credentials/${id}/references`);
    const refs = data.references || {};
    const targetRows = (refs.targets || []).map((item) => [
      td(esc(item.name)),
      td(`<span class="mono">${esc(item.namespace || "—")}</span>`),
      td(badge(item.status || "—")),
    ]);
    const projectRows = [
      ...(refs.source_projects || []).map((item) => [td(`<a href="#/projects/${esc(item.id)}">${esc(item.name)}</a>`), td("项目源码")]),
      ...(refs.registry_projects || []).map((item) => [td(`<a href="#/projects/${esc(item.id)}">${esc(item.name)}</a>`), td("项目镜像仓库")]),
    ];
    openModal(`引用关系 · ${cred ? credentialProviderLabel(cred) : "凭证"}`, `<div class="stack">
      <div class="summary-list">
        <div class="summary-row"><b>凭证 ID</b><span class="mono">${esc(id)}</span></div>
        <div class="summary-row"><b>状态</b><span>${data.revoked ? `<span class="badge err">已撤销</span>` : `<span class="badge ok">有效</span>`}</span></div>
        <div class="summary-row"><b>引用总数</b><span>${esc(String(data.total || 0))} 处</span></div>
      </div>
      ${notice("info", "引用关系来自当前空间的 target 与项目配置；历史构建/部署记录不阻止撤销，但下次使用该凭证的操作会失败。")}
      <div class="card"><div class="card-head"><div><div class="card-title">K8s Target</div><div class="card-sub">引用该凭证进行集群部署与自检</div></div></div>
        <div class="card-body tight">${table([th("Target"), th("Namespace"), th("状态")], targetRows, "没有 target 引用该凭证。")}</div></div>
      <div class="card"><div class="card-head"><div><div class="card-title">项目</div><div class="card-sub">源码凭证 / 镜像仓库凭证引用</div></div></div>
        <div class="card-body tight">${table([th("项目"), th("引用位置")], projectRows, "没有项目引用该凭证。")}</div></div>
    </div>`, `<button class="btn primary" type="button" data-action="close-modal">关闭</button>`);
  } catch (err) {
    showApiError(err);
  }
}

// ---------- 侧栏 ----------
function toggleNav() {
  const app = $("#app-panel");
  if (!app) return;
  const open = !app.classList.contains("nav-open");
  app.classList.toggle("nav-open", open);
  const menu = $("#menu-btn");
  if (menu) menu.setAttribute("aria-expanded", String(open));
  const scrim = $("#scrim");
  if (scrim) scrim.hidden = !open;
}

function closeNav() {
  const app = $("#app-panel");
  if (app) app.classList.remove("nav-open");
  const menu = $("#menu-btn");
  if (menu) menu.setAttribute("aria-expanded", "false");
  const scrim = $("#scrim");
  if (scrim) scrim.hidden = true;
}

// ---------- 刷新 ----------
async function refreshCurrent() {
  const current = state.route;
  cleanupView();
  try {
    await loadBase();
    await reloadSpaceIdentity();
  } catch (err) {
    toast(err.message, "err");
  }
  const required = requiredPermission(current);
  if (required && required !== "__platform_admin__" && !can(required)) {
    toast("权限已变化，已按最新角色重建导航", "warn");
    await route();
    return;
  }
  try {
    if (current.name === "overview") {
      const projects = state.projects.slice(0, 6);
      await Promise.allSettled(projects.map((project) => loadProjectDetail(project.id, true)));
      await Promise.allSettled(projects.map((project) => loadProjectDeps(project.id, true)));
    } else if (current.name === "project") {
      await loadProjectDetail(current.id, true);
      await loadProjectDeps(current.id, true);
      await loadProjectImages(current.id, true);
      if (current.tab === "builds" || current.tab === "settings") await loadProjectRefs(current.id, true);
      if (current.tab === "settings" && can("project.read")) await loadProjectWebhook(current.id, true).catch(() => {});
      if (can("project.read")) await loadProjectEnvironments(current.id, true).catch(() => {});
      if (can("project.read")) await loadProjectPreviews(current.id, true).catch(() => {});
      if (current.tab === "data_tasks" && can("data_task.read")) await loadProjectDataTasks(current.id, true).catch(() => {});
      if (can("deployment.read")) await loadProjectApprovals(current.id, true).catch(() => {});
      if (current.tab === "cluster") {
        const selected = state.projectCluster[current.id];
        if (selected && selected.deploymentId) {
          await loadDeploymentStatus(selected.deploymentId, true).catch(() => {});
          await loadDeploymentYaml(selected.deploymentId, undefined, true).catch(() => {});
        }
      }
    } else if (current.name === "builds") {
      await loadAllBuilds(true);
    } else if (current.name === "build") {
      await loadBuild(current.id, true);
    } else if (current.name === "deployments") {
      await loadAllDeps(true);
    } else if (current.name === "deployment") {
      await loadDeployment(current.id, true);
    } else if (current.name === "deploy" && state.wizard && state.wizard.projectId) {
      await loadProjectDetail(state.wizard.projectId, true);
    } else if (current.name === "settings" && current.tab === "platform") {
      await loadSelf();
    } else if (current.name === "settings" && current.tab === "system") {
      await loadSystemSettings();
    } else if (current.name === "settings" && current.tab === "users") {
      await loadAdminUsers();
    } else if (current.name === "settings" && current.tab === "runners" && can("runner.read")) {
      await loadRunners();
    } else if (current.name === "settings" && current.tab === "cli") {
      await Promise.allSettled([
        loadMyAgentTokens(),
        can("agent_token.read") ? loadAgentTokens() : Promise.resolve(),
      ]);
    }
    renderCurrent();
    toast("已刷新", "ok");
  } catch (err) {
    toast(err.message, "err");
  }
}

// ---------- 列表筛选 ----------
let filterTimer = null;

function setFilterValue(path, value) {
  const index = path.indexOf(".");
  const key = index > 0 ? path.slice(0, index) : path;
  const name = index > 0 ? path.slice(index + 1) : "q";
  const ls = listState(key);
  ls[name] = value;
  ls.page = 1;
}

function rerenderKeepingFocus(path) {
  renderCurrent();
  const input = document.querySelector(`[data-filter="${path}"]`);
  if (!input) return;
  input.focus();
  if (typeof input.setSelectionRange === "function") {
    const end = input.value.length;
    input.setSelectionRange(end, end);
  }
}

// ---------- 事件委托 ----------
async function handleAction(action, element) {
  switch (action) {
    case "toggle-nav": toggleNav(); break;
    case "close-nav": closeNav(); break;
    case "open-help": closeModal(); openHelp(element.dataset.tab || "start", element.dataset.code || ""); break;
    case "help-tab": openHelp(element.dataset.tab || "start"); break;
    case "copy-diag": await copyDiagnostics(); break;
    case "start-skip": await onboardingAction("skip", true); break;
    case "start-complete": await onboardingAction("complete", true); break;
    case "start-resume": await resumeOnboarding(); break;
    case "start-reload": await loadOnboarding(); renderCurrent(); break;
    case "start-project": openProjectDrawer(); break;
    case "start-build": await startBuild(); break;
    case "start-deploy": await startDeploy(); break;
    case "demo-create": await createDemo(); break;
    case "demo-build": await buildDemo(); break;
    case "demo-deploy": await deployDemo(); break;
    case "demo-reset": await resetDemo(element.dataset.id); break;
    case "demo-reset-confirm": confirmResetDemo(element.dataset.id); break;
    case "demo-delete": confirmDeleteDemo(element.dataset.id); break;
    case "do-delete-demo": await deleteDemo(element.dataset.id); break;
    case "credential-wizard": state.credentialTest = null; state.generatedSSH = null; openCredentialWizard(element.dataset.provider || "github"); break;
    case "credential-test": await testProviderConnection(element, element.dataset.provider || "github"); break;
    case "credential-references": await openCredentialReferences(element.dataset.id); break;
    case "test-credential": await testSavedCredential(element, element.dataset.id); break;
    case "ssh-generate": await generateSSHKey(element); break;
    case "gitlab-token-link": openGitLabTokenPage(); break;
    case "refresh": await refreshCurrent(); break;
    case "page": {
      const key = element.dataset.key;
      if (!key) break;
      listState(key).page = Number(element.dataset.page) || 1;
      renderCurrent();
      break;
    }
    case "dense": {
      const key = element.dataset.key;
      if (!key) break;
      const ls = listState(key);
      ls.dense = !ls.dense;
      renderCurrent();
      break;
    }
    case "project-drawer": openProjectDrawer(); break;
    case "env-add": envAdd(element.dataset.project); break;
    case "env-remove": envRemove(element.dataset.project, Number(element.dataset.index)); break;
    case "auto-deploy-rule-add": openAutoDeployRuleModal(element.dataset.project); break;
    case "auto-deploy-rule-edit": openAutoDeployRuleModal(element.dataset.project, element.dataset.rule); break;
    case "auto-deploy-rule-delete": confirmDeleteAutoDeployRule(element.dataset.project, element.dataset.rule); break;
    case "auto-deploy-rule-delete-confirm": await deleteAutoDeployRule(element.dataset.project, element.dataset.rule); break;
    case "auto-deploy-rule-preview": openAutoDeployRulePreviewModal(element.dataset.project); break;
    case "data-task-add": openDataTaskModal(element.dataset.project); break;
    case "data-task-edit": openDataTaskModal(element.dataset.project, element.dataset.task); break;
    case "data-task-delete": confirmDeleteDataTask(element.dataset.project, element.dataset.task); break;
    case "data-task-delete-confirm": await deleteDataTask(element.dataset.project, element.dataset.task); break;
    case "data-task-run": await runDataTask(element.dataset.project, element.dataset.task, element); break;
    case "data-task-rollback": confirmRollbackDataTask(element.dataset.project, element.dataset.task, element.dataset.run); break;
    case "data-task-rollback-confirm": await rollbackDataTask(element.dataset.project, element.dataset.task, element.dataset.run, element); break;
    case "data-task-log": await showDataTaskRunLog(element.dataset.project, element.dataset.task, element.dataset.run); break;
    case "env-move-up": envMove(element.dataset.project, Number(element.dataset.index), -1); break;
    case "env-move-down": envMove(element.dataset.project, Number(element.dataset.index), 1); break;
    case "project-detect": await detectProject(element); break;
    case "validate-project": await validateProject(element); break;
    case "project-recommend": recommendProjectForm(); break;
    case "credential-drawer": openCredentialDrawer(element.dataset.type || ""); break;
    case "rotate-credential": openCredentialRotate(element.dataset.id); break;
    case "scan-dockerfiles": await scanDockerfiles(element); break;
    case "refresh-project-refs": await refreshProjectRefs(element); break;
    case "add-build-arg": addBuildArg(element); break;
    case "remove-build-arg": removeBuildArg(element); break;
    case "fill-build-arg": fillBuildArg(element); break;
    case "target-drawer": openTargetDrawer(element.dataset.preset || "", element.dataset.project || ""); break;
    case "close-drawer": closeDrawer(); break;
    case "close-modal": closeModal(); break;
    case "deploy-new": navigate(element.dataset.project ? `#/deploy?project=${element.dataset.project}` : "#/deploy"); break;
    case "wizard-step": wizardGoto(Number(element.dataset.step)); break;
    case "wizard-next": wizardNext(); break;
    case "wizard-prev": wizardPrev(); break;
    case "wizard-generate": await wizardGenerate(element); break;
    case "wizard-accept-recs": acceptWizardRecommendations(); break;
    case "wizard-preset": wizardPreset(element.dataset.preset || "", { kind: element.dataset.kind || "", name: element.dataset.name || "" }); break;
    case "wizard-env-add": addEnvRow(); break;
    case "wizard-env-toggle-all": toggleEnvRows(element); break;
    case "wizard-env-remove": removeEnvRow(Number(element.dataset.index)); break;
    case "wizard-toggle-section": toggleWizardSection(element.dataset.section || ""); break;
    case "wizard-add-volume": addVolumeRow(); break;
    case "wizard-remove-volume": removeVolumeRow(Number(element.dataset.index)); break;
    case "wizard-add-envfrom": addEnvFromRow(); break;
    case "wizard-remove-envfrom": removeEnvFromRow(Number(element.dataset.index)); break;
    case "wizard-add-configmap": addManagedRow("cm"); break;
    case "wizard-remove-configmap": removeManagedRow("cm", Number(element.dataset.index)); break;
    case "wizard-add-cm-pair": addManagedPair("cm", Number(element.dataset.index)); break;
    case "wizard-remove-cm-pair": removeManagedPair("cm", Number(element.dataset.index), Number(element.dataset.pair)); break;
    case "wizard-add-secret": addManagedRow("sec"); break;
    case "wizard-remove-secret": removeManagedRow("sec", Number(element.dataset.index)); break;
    case "wizard-add-sec-pair": addManagedPair("sec", Number(element.dataset.index)); break;
    case "wizard-remove-sec-pair": removeManagedPair("sec", Number(element.dataset.index), Number(element.dataset.pair)); break;
    case "wizard-save": await wizardSave(element); break;
    case "wizard-confirm": await wizardConfirm(element); break;
    case "wizard-deploy": await wizardDeploy(element); break;
    case "cancel-build": await cancelBuild(element.dataset.id); break;
    case "rebuild": await rebuild(element.dataset.project, element.dataset.ref, element.dataset.build || ""); break;
    case "rollback": await previewRollback(element.dataset.id, element.dataset.revision || 0); break;
    case "retry": await previewRetry(element.dataset.id); break;
    case "promote": await previewPromote(element.dataset.id, element.dataset.project, element.dataset.env); break;
    case "do-promote": await applyPromote(element.dataset.id, element.dataset.project, element.dataset.env); break;
    case "approval-decide": openApprovalDecisionModal(element.dataset.project, element.dataset.id, element.dataset.decision); break;
    case "do-approval-decision": await applyApprovalDecision(element.dataset.project, element.dataset.id, element.dataset.decision, element); break;
    case "preview-close": confirmClosePreview(element.dataset.project, element.dataset.id, element.dataset.pr); break;
    case "do-close-preview": await closeProjectPreview(element.dataset.project, element.dataset.id, element); break;
    case "preview-renew": confirmRenewPreview(element.dataset.project, element.dataset.id, element.dataset.pr, element.dataset.ttl); break;
    case "preview-gate-refresh": await refreshPreviewGate(element.dataset.project, element.dataset.id, element); break;
    case "approval-remind": await remindApproval(element.dataset.project, element.dataset.id, element); break;
    case "approval-cancel": await cancelApproval(element.dataset.project, element.dataset.id, element); break;
    case "approval-execute": await executeApproval(element.dataset.project, element.dataset.id, element); break;
    case "admin-reset-password": openAdminResetPassword(element.dataset.id); break;
    case "do-admin-reset-password": await applyAdminResetPassword(element.dataset.id, element); break;
    case "admin-toggle-status": confirmAdminToggleStatus(element.dataset.id, element.dataset.status); break;
    case "do-admin-status": await applyAdminToggleStatus(element.dataset.id, element.dataset.status, element); break;
    case "open-forgot-password": openForgotPasswordModal(); break;
    case "do-forgot-password": await applyForgotPassword(element); break;
    case "reset-back":
      if (location.hash.startsWith("#/reset-password/")) history.replaceState(null, "", "#/overview");
      showLogin();
      break;
    case "artifact-attestation": await showArtifactAttestation(element.dataset.build, element.dataset.id); break;
    case "dep-status": await refreshDeploymentStatus(element.dataset.id); break;
    case "dep-yaml-mode": await loadDeploymentYaml(element.dataset.id, element.dataset.mode === "manifest" ? "manifest" : "live", true).catch(() => {}); break;
    case "dep-yaml-refresh": {
      const cur = deploymentYamlFor(element.dataset.id);
      await loadDeploymentYaml(element.dataset.id, cur ? cur.mode : "live", true).catch(() => {});
      break;
    }
    case "dep-yaml-copy": {
      const cur = deploymentYamlFor(element.dataset.id);
      if (cur && cur.text) await copyText(cur.text, "YAML");
      break;
    }
    case "cluster-refresh": {
      const current = state.route;
      const selected = current && current.name === "project" ? state.projectCluster[current.id] : null;
      if (selected && selected.deploymentId) {
        await Promise.allSettled([
          loadDeploymentStatus(selected.deploymentId, true),
          loadDeploymentYaml(selected.deploymentId, undefined, true),
        ]);
      }
      break;
    }
    case "dep-diagnostics": await loadDeploymentDiagnostics(element.dataset.id, true).catch(() => {}); break;
    case "pod-logs": await showPodLogs(element.dataset.id, element.dataset.pod, element.dataset.container, element.dataset.previous === "1"); break;
    case "pod-log-copy": {
      const log = state.podLog && state.podLog.deploymentId === element.dataset.id ? state.podLog : null;
      if (log && log.text) await copyText(log.text, "Pod 日志");
      break;
    }
    case "pod-logs-close": state.podLog = null; renderCurrent(); break;
    case "do-retry": await applyRetry(element.dataset.id); break;
    case "do-rollback": await applyRollback(element.dataset.id, element.dataset.targetRevision || 0); break;
    case "revoke-credential": await confirmRevoke(element.dataset.id); break;
    case "do-revoke": await revokeCredential(element.dataset.id, element.dataset.force === "1"); break;
    case "probe-target": await probeTarget(element.dataset.id); break;
    case "target-quota": openTargetQuotaModal(element.dataset.id); break;
    case "delete-target": confirmDeleteTarget(element.dataset.id); break;
    case "do-delete-target": await deleteTarget(element.dataset.id); break;
    case "self-abort": await abortSelfUpgrade(element.dataset.id); break;
    case "system-clear": confirmSystemClear(element.dataset.key); break;
    case "do-system-clear": await clearSystemSetting(element.dataset.key); break;
    case "system-test-ai": await submitSystemTestAI(element); break;
    case "member-drawer": openMemberModal(); break;
    case "webhook-rotate": confirmRotateWebhook(element.dataset.project); break;
    case "do-webhook-rotate": await rotateProjectWebhook(element.dataset.project, element); break;
    case "webhook-delete": confirmDeleteWebhook(element.dataset.project); break;
    case "do-webhook-delete": await deleteProjectWebhook(element.dataset.project); break;
    case "copy-webhook-secret":
      if (state.webhookSecret) await copyText(state.webhookSecret.secret, "Webhook 密钥");
      break;
    case "copy-webhook-url": await copyText(element.dataset.url || "", "Webhook 地址"); break;
    case "runner-drain-toggle": await toggleRunnerDraining(element); break;
    case "runner-token-create": openRunnerTokenCreate(); break;
    case "runner-token-issue": openRunnerTokenCreate(element.dataset.id || ""); break;
    case "do-runner-token-create": await applyRunnerTokenCreate(element); break;
    case "do-runner-token-rotate": await issueRunnerToken(element.dataset.id, element); break;
    case "runner-token-rotate": confirmRunnerTokenRotate(element.dataset.id); break;
    case "runner-token-revoke": confirmRunnerTokenRevoke(element.dataset.id); break;
    case "do-runner-token-revoke": await revokeRunnerToken(element.dataset.id, element); break;
    case "copy-runner-token": await copyText(state.runnerTokenSecret || "", "Runner Token"); break;
    case "agent-token-create": openAgentTokenCreate(); break;
    case "agent-token-revoke": confirmAgentTokenRevoke(element.dataset.id); break;
    case "do-agent-token-revoke": await revokeAgentToken(element.dataset.id, element); break;
    case "my-agent-token-revoke": confirmMyAgentTokenRevoke(element.dataset.id); break;
    case "do-my-agent-token-revoke": await revokeMyAgentToken(element.dataset.id, element); break;
    case "cli-auth-approve": await approveCliAuth(element); break;
    case "cli-auth-deny": await denyCliAuth(element); break;
    case "copy-agent-token": await copyText(state.agentTokenSecret || "", "Agent Token"); break;
    case "copy-cli": await copyText(element.dataset.text || "", element.dataset.label || "内容"); break;
    case "notify-create": openNotificationDrawer(null, element.dataset.project || ""); break;
    case "notify-edit": openNotificationDrawer(findNotificationChannel(element.dataset.id), element.dataset.project || ""); break;
    case "notify-test": await testNotificationChannel(element.dataset.id, element); break;
    case "notify-delete": confirmDeleteNotification(element.dataset.id); break;
    case "do-notify-delete": await deleteNotification(element.dataset.id); break;
    case "member-remove": await removeMember(element.dataset.id); break;
    case "role-create": openRoleModal(null); break;
    case "role-edit": openRoleModal(state.roles.find((r) => r.id === element.dataset.id) || null); break;
    case "role-view": openRoleModal(state.roles.find((r) => r.id === element.dataset.id) || null, true); break;
    case "role-delete": await deleteRole(element.dataset.id); break;
    case "copy-invite": await copyInviteLink(element.dataset.url); break;
    case "revoke-invite": confirmRevokeInvite(element.dataset.id); break;
    case "do-revoke-invite": await revokeInvite(element.dataset.id); break;
    case "resend-invite": await resendInvite(element.dataset.id); break;
    case "invite-accept": await acceptInvitation(); break;
    case "invite-switch-account": await switchInviteAccount(); break;
    case "invite-enter": await enterConsole(); break;
    case "invite-refresh": await openInvite(state.invite ? state.invite.token : ""); break;
    default: break;
  }
}

function onClick(event) {
  // 帮助气泡：点击页面其他区域关闭，避免多个气泡同时展开。
  const popSummary = event.target.closest("details.pop > summary");
  if (popSummary) {
    const current = popSummary.parentElement;
    $$("details.pop[open]").forEach((pop) => { if (pop !== current) pop.open = false; });
  } else if (!event.target.closest("details.pop")) {
    $$("details.pop[open]").forEach((pop) => { pop.open = false; });
  }
  const actionNode = event.target.closest("[data-action]");
  if (actionNode) {
    if (actionNode.tagName === "A" && actionNode.getAttribute("href")) return;
    event.preventDefault();
    handleAction(actionNode.dataset.action, actionNode).catch((err) => showApiError(err));
    if (actionNode.classList.contains("nav-item")) closeNav();
    return;
  }
  const navItem = event.target.closest(".nav-item");
  if (navItem) closeNav();
}

async function onSubmit(event) {
  const form = event.target;
  const kind = form.dataset.form;
  if (!kind) return;
  event.preventDefault();
  if (kind === "wizard") {
    wizardNext();
    return;
  }
  // 浏览器原生校验：required/min/max 不通过时聚焦第一个非法字段并中止提交。
  // 隐藏区块（如切换后的其他认证/凭证类型、未展开的高级项）里的控件不参与校验。
  const hiddenControls = [];
  if (typeof form.reportValidity === "function") {
    for (const el of Array.from(form.elements)) {
      if (!el.willValidate) continue;
      const hidden = el.closest("[hidden]") || (el.closest("details") && !el.closest("details").open);
      if (hidden) {
        hiddenControls.push(el);
        el.disabled = true;
      }
    }
    const valid = form.reportValidity();
    for (const el of hiddenControls) el.disabled = false;
    if (!valid) return;
  }
  const submit = form.querySelector('button[type="submit"]');
  setBusy(submit, true);
  try {
    if (kind === "project") await submitProject(form);
    else if (kind === "project-edit") await submitProjectEdit(form);
    else if (kind === "project-webhook") await submitProjectWebhook(form);
    else if (kind === "preview-renew") await submitPreviewRenew(form);
    else if (kind === "project-environments") await submitProjectEnvironments(form);
    else if (kind === "auto-deploy-rule") await submitAutoDeployRule(form);
    else if (kind === "auto-deploy-rule-preview") await submitAutoDeployRulePreview(form);
    else if (kind === "data-task") await submitDataTask(form);
    else if (kind === "change-password") await submitChangePassword(form);
    else if (kind === "credential") await submitCredential(form);
    else if (kind === "credential-rotate") await submitCredentialRotate(form);
    else if (kind === "target") await submitTarget(form);
    else if (kind === "build") await submitBuild(form);
    else if (kind === "member") await submitMember(form);
    else if (kind === "role") await submitRole(form);
    else if (kind === "agent-token") await submitAgentToken(form);
    else if (kind === "space") await submitSpace(form);
    else if (kind === "transfer") await submitTransfer(form);
    else if (kind === "self-plan") await submitSelfPlan(form);
    else if (kind === "self-confirm") await submitSelfConfirm(form);
    else if (kind === "system-settings") await submitSystemSettings(form);
    else if (kind === "system-test-email") await submitSystemTestEmail(form);
    else if (kind === "notification") await submitNotification(form);
    else if (kind === "invite-login") await submitInviteLogin(form);
    else if (kind === "invite-register") await submitInviteRegister(form);
    else if (kind === "reset-password") await submitResetPassword(form);
    else if (kind === "cli-auth-code") await submitCliAuthCode(form);
  } catch (err) {
    showApiError(err);
  } finally {
    setBusy(submit, false);
  }
}

function onInput(event) {
  const element = event.target;
  if (state.credentialTest && element.closest && element.closest("#cred-wizard-form")) {
    state.credentialTest = null;
    const slot = $("#cred-test-slot");
    if (slot) slot.innerHTML = "";
  }
  const buildForm = element.closest && element.closest('[data-form="build"]');
  if (buildForm) {
    syncBuildDraftFromForm(buildForm);
    refreshBuildVersionAdvisor(buildForm);
  }
  if (element.matches("[data-filter]")) {
    const path = element.dataset.filter;
    setFilterValue(path, element.value);
    if (filterTimer) clearTimeout(filterTimer);
    filterTimer = setTimeout(() => {
      filterTimer = null;
      rerenderKeepingFocus(path);
    }, 220);
    return;
  }
  if (element.matches("[data-env-filter]")) {
    applyEnvFilter(element.closest(".wz-card") || document);
    return;
  }
  if (state.wizard && element.closest('[data-form="wizard"]')) state.wizard.dirty = true;
}

async function onChange(event) {
  const element = event.target;
  if (state.credentialTest && element.closest && element.closest("#cred-wizard-form")) {
    state.credentialTest = null;
    const slot = $("#cred-test-slot");
    if (slot) slot.innerHTML = "";
  }
  const buildForm = element.closest && element.closest('[data-form="build"]');
  if (buildForm) {
    if (element.name === "ref" && state.dockerScan && state.dockerScan.projectId === buildForm.dataset.project) {
      state.dockerScan = null;
      const slot = $("#build-dockerfiles");
      if (slot) slot.innerHTML = "";
    }
    if (element.matches("[data-build-arg-enabled]")) {
      const row = element.closest("[data-build-arg-row]");
      if (row) row.classList.toggle("disabled", !element.checked);
    }
    syncBuildDraftFromForm(buildForm);
    refreshBuildVersionAdvisor(buildForm);
  }
  if (element.id === "space-select") {
    const space = state.spaces.find((item) => item.id === element.value);
    if (!space) return;
    await selectSpace(space);
    await route();
    return;
  }
  if (element.id === "cli-auth-space") {
    state.cliAuthSpaceID = element.value;
    const spaces = (state.cliAuth && state.cliAuth.spaces) || [];
    const selected = spaces.find((space) => space.id === element.value);
    const slot = $("#cli-auth-scopes");
    if (selected && slot) slot.innerHTML = renderCliAuthScopes(selected.scopes);
    return;
  }
  if (element.matches("[data-member-role]")) {
    await updateMemberRole(element.dataset.id, element.value);
    return;
  }
  if (element.matches("[data-cluster-dep]")) {
    const projectId = element.dataset.clusterDep;
    state.projectCluster[projectId] = { ...(state.projectCluster[projectId] || {}), deploymentId: element.value };
    state.deploymentYaml = null;
    state.podLog = null;
    if (state.route && state.route.name === "project" && state.route.id === projectId && state.route.query && state.route.query.get("dep")) {
      history.replaceState(null, "", `#/projects/${projectId}/cluster`);
      state.route = parseRoute();
    }
    renderCurrent();
    return;
  }
  if (element.matches("[data-filter]")) {
    setFilterValue(element.dataset.filter, element.value);
    renderCurrent();
    return;
  }
  if (element.matches("[data-env-approval]")) {
    const projectId = element.closest("[data-form='project-environments']")?.dataset.project;
    if (projectId) {
      syncEnvironmentDraft(projectId);
      renderCurrent();
    }
    return;
  }
  if (element.matches("[data-pager-size]")) {
    const key = element.dataset.key;
    if (key) {
      const ls = listState(key);
      ls.size = Number(element.value) || 10;
      ls.page = 1;
      renderCurrent();
    }
    return;
  }
  if (element.matches("[data-env-kind]")) {
    const row = element.closest("[data-env-row]");
    if (row) {
      const isValue = element.value === "value";
      const valField = row.querySelector("[data-env-value-field]");
      const refField = row.querySelector("[data-env-ref-field]");
      if (valField) valField.hidden = !isValue;
      if (refField) refField.hidden = isValue;
    }
    return;
  }
  if (element.matches("[data-ef-kind]")) {
    const row = element.closest("[data-ef-row]");
    const input = row && row.querySelector("[data-ef-name]");
    if (input) input.setAttribute("list", element.value === "secret" ? "wz-sec-names" : "wz-cm-names");
    return;
  }
  if (element.matches("[data-ingress-enabled]")) {
    const form = element.closest("form");
    if (form) {
      const fields = form.querySelector("[data-ingress-fields]");
      const off = form.querySelector("[data-ingress-off]");
      if (fields) fields.hidden = !element.checked;
      if (off) off.hidden = element.checked;
    }
    if (state.wizard) state.wizard.dirty = true;
    return;
  }
  if (element.matches("[data-ingress-tls]")) {
    const form = element.closest("form");
    const field = form && form.querySelector("[data-ingress-tls-field]");
    if (field) field.hidden = !element.checked;
    if (state.wizard) state.wizard.dirty = true;
    return;
  }
  if (element.matches("[data-wizard-project]")) {
    await wizardChangeProject(element.value);
    return;
  }
  if (element.matches("[data-wizard-sync]")) {
    if (state.wizard) state.wizard.syncCluster = element.checked;
    return;
  }
  if (element.matches("[data-wizard-env]")) {
    const wizard = state.wizard;
    if (!wizard) return;
    wizard.environment = element.value;
    if (wizard.specId || wizard.raw || wizard.plan) {
      Object.assign(wizard, {
        raw: null, recommended: null, specId: null, validation: null, evidence: null, plan: null, planState: null,
        sections: {}, envDrafts: [], envRowsExtra: 0, envExpanded: false, dirty: false, step: 1,
      });
      toast("已切换部署环境，请重新生成 AppSpec", "warn");
      renderCurrent();
    }
    return;
  }
  if (element.matches("[data-wizard-ai]")) {
    if (state.wizard) state.wizard.aiProvider = element.value;
    return;
  }
  if (element.matches("[data-notify-kind]")) {
    syncNotifyKindFields(element.closest("form"));
    return;
  }
  if (element.matches("[data-wizard-artifact]")) {
    if (state.wizard) {
      state.wizard.artifactId = element.value;
      const img = projectImagesOf(state.wizard.projectId).find((item) => item.id === element.value);
      if (img) {
        state.wizard.buildId = img.build_id;
        const buildSelect = $("[data-wizard-build]");
        if (buildSelect) buildSelect.value = img.build_id;
      }
      state.wizard.dirty = true;
    }
    return;
  }
  if (element.matches("[data-wizard-build]")) {
    if (state.wizard) {
      state.wizard.buildId = element.value;
      const images = projectImagesOf(state.wizard.projectId);
      const img = images.find((item) => item.id === state.wizard.artifactId && item.build_id === element.value) || images.find((item) => item.build_id === element.value);
      if (img) state.wizard.artifactId = img.id;
      const artifactSelect = $("[data-wizard-artifact]");
      if (artifactSelect && img) artifactSelect.value = img.id;
      state.wizard.dirty = true;
    }
    return;
  }
  if (element.matches("[data-dockerfile-pick]")) {
    const scan = state.dockerScan;
    if (!scan) return;
    const path = element.value;
    if (element.checked) {
      if (!scan.selected.includes(path)) scan.selected.push(path);
    } else {
      scan.selected = scan.selected.filter((item) => item !== path);
    }
    const slot = $("#build-dockerfiles");
    if (slot) slot.innerHTML = dockerScanHTML(scan.projectId, projectOf(scan.projectId));
    return;
  }
  if (element.matches("[data-project-cred]")) {
    syncProjectSourceFields();
    return;
  }
  if (element.name === "default_branch") {
    element.dataset.touched = "1";
    return;
  }
  if (element.matches("[data-project-source]")) {
    toggleBlocks("[data-source]", "source", element.value);
    return;
  }
  if (element.matches("[data-cred-type]")) {
    toggleBlocks("[data-cred]", "cred", element.value);
    return;
  }
  if (element.matches("[data-auth-type]")) {
    toggleBlocks("[data-auth]", "auth", element.value);
    return;
  }
  if (state.wizard && element.closest('[data-form="wizard"]')) state.wizard.dirty = true;
}

function onKeydown(event) {
  if (event.key === "Tab") {
    trapDialogFocus(event);
    return;
  }
  if (event.key !== "Escape") return;
  if ($("#modal-root").children.length) {
    closeModal();
    return;
  }
  if ($("#drawer-root").children.length) {
    closeDrawer();
    return;
  }
  closeNav();
}

// ---------- 邀请接受页 ----------
function inviteSummary(data) {
  return `<div class="summary-list">
    <div class="summary-row"><b>空间</b><span>${esc(data.space ? data.space.name : "—")}</span></div>
    <div class="summary-row"><b>角色</b><span><span class="badge outline">${esc(data.role)}</span></span></div>
    <div class="summary-row"><b>邀请人</b><span>${esc(data.invited_by || "—")}</span></div>
    <div class="summary-row"><b>被邀请邮箱</b><span class="mono">${esc(data.email_masked)}</span></div>
    <div class="summary-row"><b>有效期至</b><span>${esc(fmtTime(data.expires_at))}</span></div>
  </div>`;
}

function inviteLoginForm() {
  return `<div class="form-section-title">已有账号：登录后接受</div>
    <form data-form="invite-login" class="login-form">
      <label class="field"><span class="label">邮箱</span><input name="email" type="email" autocomplete="username" placeholder="必须与邀请邮箱一致" required></label>
      <label class="field"><span class="label">密码</span><input name="password" type="password" autocomplete="current-password" required></label>
      <button class="btn primary block" type="submit">登录并继续</button>
    </form>`;
}

function inviteRegisterForm() {
  return `<div class="form-section-title">首次使用：用邀请邮箱注册</div>
    <form data-form="invite-register" class="login-form">
      <label class="field"><span class="label">邮箱</span><input name="email" type="email" autocomplete="username" placeholder="必须与邀请邮箱一致" required></label>
      <label class="field"><span class="label">显示名称</span><input name="display_name" autocomplete="nickname" placeholder="可留空"></label>
      <label class="field"><span class="label">设置密码</span><input name="password" type="password" autocomplete="new-password" minlength="8" placeholder="至少 8 个字符" required></label>
      <button class="btn primary block" type="submit">注册并接受邀请</button>
    </form>
    <p class="hint">注册仅在有效邀请下开放，邮箱必须与邀请一致；不会创建未受邀账号。</p>`;
}

function renderInvite() {
  const card = $("#invite-card");
  if (!card || !state.invite) return;
  const { data, error, user, acceptError } = state.invite;
  if (error) {
    card.innerHTML = `<span class="badge err">邀请不可用</span>
      <h2>无法打开邀请</h2>
      <p class="sub">${esc(error.message || "邀请链接无效。")}</p>
      ${error.code ? `<p class="hint">错误码：<span class="mono">${esc(error.code)}</span></p>` : ""}
      <div class="form-actions"><a class="btn" href="#/overview">返回登录</a></div>`;
    return;
  }
  if (!data) {
    card.innerHTML = `<span class="badge ai">成员邀请</span><h2>正在加载邀请…</h2><p class="sub">请稍候。</p>`;
    return;
  }
  const status = data.status;
  let body = "";
  if (status === "pending") {
    body = `${inviteSummary(data)}
      ${user ? `<div class="divider"></div>
        ${notice("info", `当前登录：<b>${esc(user.email)}</b>。接受前会校验邮箱与邀请一致。`)}
        <div class="form-actions">
          <button class="btn primary" type="button" data-action="invite-accept">接受邀请</button>
          <button class="btn ghost" type="button" data-action="invite-switch-account">不是该邮箱？切换账号</button>
        </div>` : `<div class="divider"></div>${inviteLoginForm()}<div class="divider"></div>${inviteRegisterForm()}`}`;
  } else if (status === "accepted") {
    body = `${inviteSummary(data)}
      <div class="divider"></div>
      ${notice("ok", "该邀请已被接受，不能重复使用。")}
      <div class="form-actions"><button class="btn primary" type="button" data-action="invite-enter">进入控制台</button></div>
      ${user ? "" : `<div class="divider"></div>${inviteLoginForm()}`}`;
  } else if (status === "expired") {
    body = `${inviteSummary(data)}
      <div class="divider"></div>
      ${notice("warn", "邀请已过期（72 小时有效）。请联系空间管理员重发邀请，旧链接无法恢复。")}
      <div class="form-actions"><a class="btn" href="#/overview">返回登录</a></div>`;
  } else {
    body = `${inviteSummary(data)}
      <div class="divider"></div>
      ${notice("err", "邀请已被撤销。请联系空间管理员重新邀请。")}
      <div class="form-actions"><a class="btn" href="#/overview">返回登录</a></div>`;
  }
  if (acceptError) {
    const extra = acceptError.code === "INVITATION_EMAIL_MISMATCH"
      ? `<div class="form-actions"><button class="btn" type="button" data-action="invite-switch-account">切换账号</button></div>`
      : acceptError.code === "MEMBER_ALREADY_EXISTS"
        ? `<div class="form-actions"><button class="btn primary" type="button" data-action="invite-enter">进入控制台</button></div>`
        : `<div class="form-actions"><button class="btn" type="button" data-action="invite-refresh">刷新邀请状态</button></div>`;
    body += `${notice("err", `${esc(acceptError.message)}${acceptError.code ? ` <span class="mono">(${esc(acceptError.code)})</span>` : ""}`)}${extra}`;
  }
  card.innerHTML = `<span class="badge ai">成员邀请</span>
    <h2>${esc(data.space ? data.space.name : "加入空间")}</h2>
    <p class="sub">你被邀请以 <b>${esc(data.role)}</b> 身份加入，接受后即可访问该空间。</p>
    <div class="stack">${body}</div>`;
}

async function openInvite(token) {
  if (!token) {
    showLogin();
    return;
  }
  cleanupView();
  state.invite = { token, data: null, error: null, user: null, acceptError: null };
  $("#login-panel").hidden = true;
  $("#app-panel").hidden = true;
  $("#reset-panel").hidden = true;
  $("#invite-panel").hidden = false;
  renderInvite();
  try {
    state.invite.data = await api(`/invitations/${encodeURIComponent(token)}`, { silentAuth: true });
  } catch (err) {
    state.invite.error = err;
  }
  try {
    const me = await api("/me", { silentAuth: true });
    state.invite.user = me.user;
    state.user = me.user;
    state.spaces = me.spaces || [];
  } catch {
    state.invite.user = null;
    state.user = null;
  }
  renderInvite();
}

async function submitInviteLogin(form) {
  const token = state.invite ? state.invite.token : "";
  await api("/auth/login", { method: "POST", body: { email: form.email.value.trim(), password: form.password.value } });
  toast("已登录", "ok");
  await openInvite(token);
}

async function submitInviteRegister(form) {
  const token = state.invite ? state.invite.token : "";
  await api("/auth/register", {
    method: "POST",
    body: {
      email: form.email.value.trim(),
      password: form.password.value,
      display_name: form.display_name.value.trim(),
      invite_token: token,
    },
  });
  toast("注册成功，邀请已接受", "ok");
  await openInvite(token);
}

async function acceptInvitation() {
  if (!state.invite) return;
  const token = state.invite.token;
  try {
    const data = await api(`/invitations/${encodeURIComponent(token)}/accept`, { method: "POST", body: {}, silentAuth: true });
    toast("已加入空间", "ok");
    await enterConsole(data.invitation ? data.invitation.space_id : "");
  } catch (err) {
    if (["INVITATION_EXPIRED", "INVITATION_REVOKED", "INVITATION_ALREADY_ACCEPTED"].includes(err.code)) {
      await openInvite(token);
      state.invite.acceptError = err;
      renderInvite();
      return;
    }
    state.invite.acceptError = err;
    if (err.code === "AUTH_REQUIRED") {
      state.invite.user = null;
      state.user = null;
    }
    renderInvite();
  }
}

async function switchInviteAccount() {
  const token = state.invite ? state.invite.token : "";
  try {
    await api("/auth/logout", { method: "POST", body: {}, silentAuth: true });
  } catch { /* 清除本地状态即可重新登录 */ }
  state.user = null;
  state.spaces = [];
  state.space = null;
  await openInvite(token);
}

async function enterConsole(spaceID) {
  $("#invite-panel").hidden = true;
  showApp();
  try {
    await loadMe();
  } catch {
    showLogin();
    return;
  }
  if (spaceID) {
    const target = state.spaces.find((item) => item.id === spaceID);
    if (target) await selectSpace(target);
  }
  if (location.hash.startsWith("#/invite/")) history.replaceState(null, "", landingHash());
  await route();
}

// ---------- 登录 / 会话 ----------
function landingHash() {
  const ob = state.onboarding;
  if (ob && !ob.completed && !ob.skipped_at) return "#/start";
  return "#/overview";
}

async function submitLogin(event) {
  event.preventDefault();
  const form = event.target;
  const button = form.querySelector('button[type="submit"]');
  const error = $("#login-error");
  if (error) error.textContent = "";
  setBusy(button, true);
  try {
    await api("/auth/login", {
      method: "POST",
      body: { email: $("#login-email").value.trim(), password: $("#login-password").value },
    });
    showApp();
    await loadMe();
    if (!location.hash || location.hash === "#/overview") {
      history.replaceState(null, "", landingHash());
    }
    await route();
    toast("已登录", "ok");
  } catch (err) {
    if (error) error.textContent = err.message;
  } finally {
    setBusy(button, false);
  }
}

function openForgotPasswordModal() {
  openModal("找回密码", `
    <p>输入账号邮箱，平台会发送一次性重置链接（30 分钟内有效，只能使用一次）。</p>
    ${notice("info", "仅启用中的账号会收到邮件；若邮件服务未启用，请联系平台管理员在「设置与审计 → 用户」重置密码。")}
    <label class="field"><span class="label">邮箱<span class="req-badge">必填</span></span><input id="forgot-email" type="email" autocomplete="email" placeholder="you@example.com"></label>
  `, `<button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="button" data-action="do-forgot-password">发送重置邮件</button>`);
}

async function applyForgotPassword(button) {
  const input = $("#forgot-email");
  const email = input ? input.value.trim() : "";
  if (!email) {
    toast("请填写邮箱", "warn");
    if (input) input.focus();
    return;
  }
  setBusy(button, true);
  try {
    const data = await api("/auth/forgot-password", { method: "POST", body: { email } });
    closeModal();
    toast((data && data.message) || "如果该邮箱存在，重置邮件已发送，请检查收件箱", "ok");
  } catch (err) {
    showApiError(err);
    setBusy(button, false);
  }
}

function openResetPassword(token) {
  cleanupView();
  state.reset = { token: token || "", error: "" };
  $("#login-panel").hidden = true;
  $("#invite-panel").hidden = true;
  $("#app-panel").hidden = true;
  $("#reset-panel").hidden = false;
  renderResetPassword();
}

function renderResetPassword() {
  const card = $("#reset-card");
  if (!card) return;
  const reset = state.reset || { token: "", error: "" };
  card.innerHTML = `<span class="badge ai">重置密码</span>
    <h2>设置新密码</h2>
    <p class="sub">提交后该账号此前签发的所有旧会话立即失效，需要用新密码重新登录。</p>
    <form id="reset-password-form" data-form="reset-password" class="login-form">
      <label class="field"><span class="label">新密码</span>
        <input class="input" name="new_password" type="password" autocomplete="new-password" minlength="8" maxlength="256" required placeholder="至少 8 个字符">
      </label>
      <label class="field"><span class="label">确认新密码</span>
        <input class="input" name="confirm_password" type="password" autocomplete="new-password" minlength="8" maxlength="256" required placeholder="再次输入新密码">
      </label>
      <button class="btn primary lg block" type="submit">保存新密码</button>
    </form>
    <p id="reset-error" class="form-error" role="alert">${esc(reset.error || "")}</p>
    <p class="login-note">链接无效或已过期？<button class="help-inline-link" type="button" data-action="reset-back">返回登录重新申请</button></p>`;
}

async function submitResetPassword(form) {
  if (!state.reset) return;
  const next = field(form, "new_password").value;
  const confirmValue = field(form, "confirm_password").value;
  const errorNode = $("#reset-error");
  if (errorNode) errorNode.textContent = "";
  if (next !== confirmValue) {
    setFieldError(field(form, "confirm_password"), "两次输入的新密码不一致");
    if (errorNode) errorNode.textContent = "两次输入的新密码不一致";
    return;
  }
  try {
    await api("/auth/reset-password", {
      method: "POST",
      body: { token: state.reset.token, new_password: next },
      silentAuth: true,
    });
    toast("密码已重置，请使用新密码登录", "ok");
    if (location.hash.startsWith("#/reset-password/")) history.replaceState(null, "", "#/overview");
    showLogin();
  } catch (err) {
    if (errorNode) errorNode.textContent = err.message || "重置失败，请重新申请";
  }
}

function openChangePasswordModal() {
  openModal("修改密码", `<form id="change-password-form" data-form="change-password" class="stack-form">
      <p class="hint">修改后其他设备上已登录的旧会话会立即失效；当前浏览器会保持登录。</p>
      <label class="field">当前密码<input name="current_password" type="password" autocomplete="current-password" required></label>
      <label class="field">新密码<input name="new_password" type="password" autocomplete="new-password" minlength="8" maxlength="256" required><span class="hint">至少 8 个字符；建议使用密码管理器生成</span></label>
      <label class="field">确认新密码<input name="confirm_password" type="password" autocomplete="new-password" minlength="8" maxlength="256" required></label>
    </form>`, `
    <button class="btn" type="button" data-action="close-modal">取消</button>
    <button class="btn primary" type="submit" form="change-password-form">保存新密码</button>`);
}

async function submitChangePassword(form) {
  const current = field(form, "current_password").value;
  const next = field(form, "new_password").value;
  const confirmValue = field(form, "confirm_password").value;
  const confirmInput = field(form, "confirm_password");
  if (next !== confirmValue) {
    setFieldError(confirmInput, "两次输入的新密码不一致");
    throw new Error("两次输入的新密码不一致");
  }
  const data = await api("/me/password", {
    method: "POST",
    body: { current_password: current, new_password: next },
  });
  if (data.user) state.user = data.user;
  closeModal();
  toast("密码已修改，其他设备上的旧会话已失效", "ok");
  showApp();
}

async function logout() {
  try {
    await api("/auth/logout", { method: "POST", body: {} });
  } catch { /* 忽略登出错误，前端仍回到登录页 */ }
  state.user = null;
  state.spaces = [];
  state.space = null;
  state.wizard = null;
  state.projects = [];
  state.creds = [];
  state.targets = [];
  state.members = [];
  state.invitations = [];
  state.audit = [];
  state.invite = null;
  state.projectWebhooks = {};
  state.webhookSecret = null;
  state.projectEnvironments = {};
  state.projectApprovals = {};
  state.projectPreviews = {};
  state.adminUsers = null;
  state.runners = null;
  state.details = {};
  state.deps = {};
  state.projectImages = {};
  state.projectRefs = {};
  state.buildDrafts = {};
  state.dockerScan = null;
  state.buildData = null;
  state.deployment = null;
  state.depStatus = null;
  state.depDiagnostics = null;
  state.podLog = null;
  showLogin();
  if (location.hash !== "#/overview") history.replaceState(null, "", "#/overview");
}

async function checkHealth() {
  const badgeNode = $("#health");
  if (!badgeNode) return;
  try {
    const res = await fetch("/healthz", { credentials: "same-origin" });
    if (!res.ok) throw new Error("unhealthy");
    badgeNode.textContent = "服务正常";
    badgeNode.className = "badge ok";
  } catch {
    badgeNode.textContent = "服务异常";
    badgeNode.className = "badge err";
  }
}

// ---------- 启动 ----------
async function boot() {
  initFullTip();
  $("#login-form").addEventListener("submit", submitLogin);
  $("#logout").addEventListener("click", logout);
  $("#change-password").addEventListener("click", openChangePasswordModal);
  document.addEventListener("click", onClick);
  document.addEventListener("submit", onSubmit);
  document.addEventListener("input", onInput);
  document.addEventListener("change", onChange);
  document.addEventListener("keydown", onKeydown);
  window.addEventListener("hashchange", () => {
    const parsed = parseRoute();
    if (parsed.name === "invite") {
      openInvite(parsed.token);
      return;
    }
    if (parsed.name === "reset-password") {
      openResetPassword(parsed.token);
      return;
    }
    if (state.user) route();
    else showLogin();
  });
  window.addEventListener("resize", () => {
    if (window.innerWidth >= 900) closeNav();
  });
  checkHealth();
  const initial = parseRoute();
  if (initial.name === "invite") {
    await openInvite(initial.token);
    return;
  }
  if (initial.name === "reset-password") {
    openResetPassword(initial.token);
    return;
  }
  try {
    await loadMe();
    showApp();
    if (!location.hash || location.hash === "#/overview") {
      history.replaceState(null, "", landingHash());
    }
    await route();
  } catch {
    showLogin();
  }
}

boot();
