// SPDX-License-Identifier: Apache-2.0
// 控制台前端回归：分页器、部署详情状态、横向溢出、移动端菜单与部署向导状态保持。
// 用法：EMAIL=... PASSWORD=... BASE_URL=http://127.0.0.1:8080 npm run test:ui
import assert from "node:assert/strict";
import fs from "node:fs";
import { chromium } from "playwright-core";

const BASE_URL = (process.env.BASE_URL || "http://127.0.0.1:8080").replace(/\/$/, "");
const EMAIL = process.env.FAST_CICD_BOOTSTRAP_EMAIL || process.env.EMAIL || "";
const PASSWORD = process.env.FAST_CICD_BOOTSTRAP_PASSWORD || process.env.PASSWORD || "";

if (!EMAIL || !PASSWORD) {
  console.error("用法：EMAIL=... PASSWORD=... BASE_URL=http://127.0.0.1:8080 npm run test:ui");
  process.exit(2);
}

function chromePath() {
  const candidates = [
    process.env.CHROME_PATH,
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "/usr/bin/google-chrome",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
  ].filter(Boolean);
  const found = candidates.find((item) => fs.existsSync(item));
  if (!found) throw new Error("未找到 Chrome，请设置 CHROME_PATH 指向本机浏览器可执行文件");
  return found;
}

const errors = [];
function watchErrors(page, label) {
  page.on("pageerror", (err) => errors.push(`${label} pageerror: ${err.message}`));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(`${label} console: ${msg.text()}`);
  });
}

async function gotoHash(page, hash) {
  await page.evaluate((next) => { location.hash = next; }, hash);
  await page.waitForFunction(() => {
    const page = document.querySelector("#page");
    return page && page.textContent.trim().length > 50;
  });
}

async function waitPager(page) {
  await page.waitForSelector("select[data-pager-size]");
  await page.waitForFunction(() => document.querySelectorAll("#page tbody tr").length > 0);
}

async function pagerInfo(page) {
  return page.evaluate(() => ({
    info: (document.querySelector(".pager-info") || {}).textContent || "",
    current: (document.querySelector(".pager-nav .current") || {}).textContent || "",
    rows: document.querySelectorAll("#page table tbody tr").length,
    size: (document.querySelector("select[data-pager-size]") || {}).value || "",
    options: [...document.querySelectorAll("select[data-pager-size] option")].map((o) => o.value),
  }));
}

async function overflowX(page) {
  return page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
}

async function login(page) {
  await page.goto(BASE_URL, { waitUntil: "domcontentloaded" });
  const loginVisible = await page.locator("#login-panel").isVisible().catch(() => false);
  if (loginVisible) {
    await page.fill("#login-email", EMAIL);
    await page.fill("#login-password", PASSWORD);
    await page.click("#login-form button[type=submit]");
  }
  await page.waitForSelector("#app-panel:not([hidden])", { timeout: 15000 });
  await page.waitForFunction(() => document.querySelector("#page") && document.querySelector("#page").textContent.trim().length > 50);
  // 未登录时首屏探测 /me 的 401 是预期行为，登录成功后重新收集页面错误。
  errors.length = 0;
}

const browser = await chromium.launch({ executablePath: chromePath(), headless: true });
try {
  const desktop = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  const page = await desktop.newPage();
  watchErrors(page, "desktop");
  await login(page);

  // 项目列表：统计卡片、部署目标列、筛选器、READY 状态色与横向溢出。
  await gotoHash(page, "#/projects");
  await page.waitForSelector("select[data-filter='projects.flag']");
  const projectsText = await page.locator("#page").textContent();
  assert.match(projectsText, /已就绪/, "项目列表应展示就绪统计");
  assert.match(projectsText, /已绑定目标/, "项目列表应展示目标绑定统计");
  assert.match(projectsText, /部署目标/, "项目列表应展示部署目标列");
  assert.ok((await page.locator("#page .badge.ok").count()) > 0, "READY 项目应显示绿色 ok 徽章");
  assert.equal(await overflowX(page), 0, "项目列表页不应横向溢出");

  // 项目详情：概览环境晋级链、项目构建筛选与项目部署分页。
  const projectForTabs = await page.evaluate(async () => {
    const sid = state.space && state.space.id;
    if (!sid) return "";
    const res = await fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects`);
    const data = await res.json();
    return data.items && data.items[0] ? data.items[0].id : "";
  });
  assert.ok(projectForTabs, "需要至少一个项目来验证项目概览与分页筛选");
  await gotoHash(page, `#/projects/${projectForTabs}`);
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("部署环境与晋级链"));
  assert.match(await page.locator("#page").textContent(), /最近部署/, "项目概览应展示环境与最近部署");
  await gotoHash(page, `#/projects/${projectForTabs}/builds`);
  await page.waitForSelector("input[data-filter^='pbuilds:']");
  assert.match(await page.locator("#page").textContent(), /构建历史/);
  await gotoHash(page, `#/projects/${projectForTabs}/deployments`);
  await page.waitForSelector("input[data-filter^='pdeps:']");
  assert.match(await page.locator("#page").textContent(), /部署记录/);
  await gotoHash(page, "#/projects");

  // 审计：默认 10 条，选择 20 / 50 后列表与分页器同步，重渲染后保持。
  await gotoHash(page, "#/settings/audit");
  await waitPager(page);
  let info = await pagerInfo(page);
  assert.equal(info.size, "10", "审计默认每页条数应为 10");
  assert.deepEqual(info.options, ["10", "20", "50"]);
  assert.equal(info.rows, 10);
  assert.match(info.info, /第 1–10 条 \/ 共 20 条/);
  await page.selectOption("select[data-pager-size]", "20");
  await page.waitForFunction(() => document.querySelectorAll("#page table tbody tr").length === 20);
  info = await pagerInfo(page);
  assert.equal(info.size, "20");
  assert.equal(info.current, "1 / 1");
  assert.match(info.info, /第 1–20 条 \/ 共 20 条/);
  await page.evaluate(() => renderCurrent());
  info = await pagerInfo(page);
  assert.equal(info.size, "20", "重渲染后应保持 20");
  assert.equal(info.rows, 20);
  await page.selectOption("select[data-pager-size]", "50");
  await page.waitForFunction(() => document.querySelector("select[data-pager-size]").value === "50");
  info = await pagerInfo(page);
  assert.equal(info.size, "50");
  assert.equal(info.rows, 20);
  assert.equal(await overflowX(page), 0, "审计页不应横向溢出");

  // 凭证：默认 10，选择 20 生效且重渲染保持。
  await gotoHash(page, "#/resources/credentials");
  await waitPager(page);
  info = await pagerInfo(page);
  assert.equal(info.size, "10", "凭证页默认每页条数应为 10");
  assert.equal(info.rows, 6);
  await page.selectOption("select[data-pager-size]", "20");
  await page.waitForFunction(() => document.querySelector("select[data-pager-size]").value === "20");
  await page.evaluate(() => renderCurrent());
  info = await pagerInfo(page);
  assert.equal(info.size, "20", "凭证页重渲染后应保持 20");

  // 构建：10 / 20 / 50 切换均生效。
  await gotoHash(page, "#/builds");
  await waitPager(page);
  info = await pagerInfo(page);
  assert.equal(info.size, "10");
  assert.equal(info.rows, 10);
  await page.selectOption("select[data-pager-size]", "20");
  await page.waitForFunction(() => document.querySelectorAll("#page table tbody tr").length === 20);
  info = await pagerInfo(page);
  assert.equal(info.size, "20");
  assert.equal(info.current, "1 / 1");
  assert.match(info.info, /第 1–20 条 \/ 共 20 条/);
  await page.selectOption("select[data-pager-size]", "50");
  await page.waitForFunction(() => document.querySelector("select[data-pager-size]").value === "50");
  info = await pagerInfo(page);
  assert.equal(info.size, "50");
  assert.equal(info.rows, 20);
  await page.selectOption("select[data-pager-size]", "10");
  await page.waitForFunction(() => document.querySelectorAll("#page table tbody tr").length === 10);
  info = await pagerInfo(page);
  assert.equal(info.size, "10");
  assert.equal(info.current, "1 / 2");
  assert.equal(await overflowX(page), 0, "构建页不应横向溢出");

  // 全局部署：环境列与环境筛选。
  await gotoHash(page, "#/deployments");
  await page.waitForSelector("select[data-filter='deployments.env']");
  assert.match(await page.locator("#page").textContent(), /环境 \/ Namespace/);
  assert.equal(await overflowX(page), 0, "部署列表页不应横向溢出");

  // 部署详情：实时状态异步加载、加载态、超时失败提示与按钮恢复。
  const depTarget = await page.evaluate(async () => {
    const sid = state.space && state.space.id;
    if (!sid) return null;
    const projectsRes = await fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects`);
    const projects = await projectsRes.json();
    const project = (projects.items || [])[0];
    if (!project) return null;
    const depsRes = await fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects/${encodeURIComponent(project.id)}/deployments?limit=1`);
    const deps = await depsRes.json();
    return (deps.items || [])[0] || null;
  });
  assert.ok(depTarget, "需要至少一个部署记录来验证部署详情实时状态");
  let depStatusMode = "success";
  let releaseStatus = null;
  const statusGate = () => new Promise((resolve) => { releaseStatus = resolve; });
  let currentStatusGate = statusGate();
  const liveStatus = {
    status: {
      found: true,
      namespace: depTarget.namespace || "default",
      desired_replicas: 1,
      updated_replicas: 1,
      ready_replicas: 1,
      available_replicas: 1,
      unavailable_replicas: 0,
      conditions: ["Available=True"],
      fetched_at: new Date().toISOString(),
      pods: [{ name: "ui-regression-pod", phase: "Running", ready: true, restarts: 0, node: "ui-regression-node", containers: [{ name: "app", ready: true, restart_count: 0 }] }],
      events: [{ last_seen: new Date().toISOString(), type: "Normal", reason: "Started", object: "Pod/ui-regression-pod", message: "Started container app" }],
      config_maps: [{ name: "ui-regression-config", keys: ["APP_MODE"], created_at: new Date().toISOString() }],
      secrets: [{ name: "ui-regression-secret", type: "Opaque", keys: ["API_KEY"], created_at: new Date().toISOString() }],
    },
  };
  const statusPattern = `**/api/v1/deployments/${depTarget.id}/status`;
  await page.route(statusPattern, async (route) => {
    await currentStatusGate;
    if (depStatusMode === "success") {
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(liveStatus) });
      return;
    }
    await route.fulfill({
      status: 422,
      contentType: "application/json",
      body: JSON.stringify({ error: { code: "PREFLIGHT_FAILED", message: "读取 Deployment 状态超时，请检查目标集群网络连通性" } }),
    });
  });
  await gotoHash(page, `#/deployments/${depTarget.id}`);
  await page.waitForFunction(() => document.querySelector("#page").textContent.includes("正在从集群读取当前副本、就绪与事件"));
  let statusBtn = page.locator("[data-action='dep-status']");
  assert.equal(await statusBtn.isDisabled(), true, "读取实时状态期间按钮应禁用");
  assert.match(await statusBtn.textContent(), /读取中/);
  assert.match(await page.locator("#page").textContent(), /正在读取集群实时状态/);
  releaseStatus();
  await page.waitForFunction(() => document.querySelector("#page").textContent.includes("ui-regression-pod"));
  assert.equal(await statusBtn.isDisabled(), false, "状态返回后按钮应恢复可用");
  assert.match(await statusBtn.textContent(), /读取实时状态/);
  assert.match(await page.locator("#page").textContent(), /集群实时快照/);
  assert.match(await page.locator("#page").textContent(), /期望副本/);
  const managedText = await page.locator("#page").textContent();
  assert.match(managedText, /ConfigMap \/ Secret（集群实时）/);
  assert.match(managedText, /ui-regression-config/);
  assert.match(managedText, /ui-regression-secret/);
  assert.match(managedText, /API_KEY/);

  depStatusMode = "failure";
  currentStatusGate = statusGate();
  await statusBtn.click();
  await page.waitForFunction(() => document.querySelector("[data-action='dep-status']")?.disabled);
  assert.match(await page.locator("#page").textContent(), /正在从集群读取当前副本、就绪与事件/);
  releaseStatus();
  await page.waitForFunction(() => document.querySelector("#page").textContent.includes("读取集群实时状态失败"));
  statusBtn = page.locator("[data-action='dep-status']");
  assert.equal(await statusBtn.isDisabled(), false, "状态读取失败后按钮应恢复可用");
  const depPageText = await page.locator("#page").textContent();
  assert.match(depPageText, /读取 Deployment 状态超时，请检查目标集群网络连通性/);
  assert.match(depPageText, /下方仍展示部署记录里的历史快照/);
  await page.unroute(statusPattern);
  // 部署故障诊断：按钮触发诊断接口，展示结论、证据、建议与问题 Pod 日志。
  const diagnosticsPattern = `**/api/v1/deployments/${depTarget.id}/diagnostics`;
  await page.route(diagnosticsPattern, async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        overall: "CRITICAL",
        summary: "发现 1 个严重问题",
        generated_at: new Date().toISOString(),
        deployment_status: "SUCCEEDED",
        findings: [{
          code: "CRASH_LOOP_BACKOFF",
          severity: "CRITICAL",
          title: "容器反复崩溃（CrashLoopBackOff）",
          detail: "容器启动后反复退出。",
          evidence: "ui-regression-pod/app：CrashLoopBackOff",
          suggestion: "优先查看下方 Pod 日志，检查启动命令与环境变量。",
        }],
        logs: [{ pod: "ui-regression-pod", container: "app", previous: true, text: "panic: ui-regression-diagnostic-log\n" }],
      }),
    });
  });
  await page.locator("[data-action='dep-diagnostics']").click();
  await page.waitForFunction(() => document.querySelector("#page").textContent.includes("ui-regression-diagnostic-log"));
  const diagText = await page.locator("#page").textContent();
  assert.match(diagText, /故障诊断/);
  assert.match(diagText, /发现 1 个严重问题/);
  assert.match(diagText, /容器反复崩溃（CrashLoopBackOff）/);
  assert.match(diagText, /优先查看下方 Pod 日志/);
  assert.match(diagText, /重新诊断/);
  await page.unroute(diagnosticsPattern);
  // 本用例模拟 422 响应，浏览器会把该资源请求记入控制台错误。
  errors.length = 0;

  // K8s 目标：若当前进程启用了 API Server 覆盖，应展示存储地址与当前实际连接地址。
  const overriddenTarget = await page.evaluate(async () => {
    const sid = state.space && state.space.id;
    if (!sid) return null;
    const res = await fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/targets`);
    const data = await res.json();
    return (data.items || []).find((item) => item.effective_api_server && item.effective_api_server !== item.api_server) || null;
  });
  if (overriddenTarget) {
    await gotoHash(page, "#/resources/targets");
    await page.waitForFunction(() => document.querySelector("#page").textContent.includes("当前实际连接"));
    const targetText = await page.locator("#page").textContent();
    assert.match(targetText, new RegExp(overriddenTarget.api_server.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
    assert.match(targetText, new RegExp(overriddenTarget.effective_api_server.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
    assert.equal(await overflowX(page), 0, "目标页不应横向溢出");
  }

  // 项目设置：自动发布规则新增、测试匹配与删除。
  const ruleProjectId = await page.evaluate(async () => {
    const sid = state.space && state.space.id;
    if (!sid) return null;
    const res = await fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects`);
    const data = await res.json();
    return (data.items || [])[0]?.id || null;
  });
  assert.ok(ruleProjectId, "需要至少一个项目来验证自动发布规则");
  await gotoHash(page, `#/projects/${ruleProjectId}/settings`);
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("自动发布规则"));
  await page.locator("[data-action='auto-deploy-rule-add']").click();
  await page.fill("#auto-deploy-rule-form [name='name']", "UI回归规则");
  await page.selectOption("#auto-deploy-rule-form [name='ref_kind']", "branch");
  await page.fill("#auto-deploy-rule-form [name='pattern']", "ui-regression/*");
  await page.locator("button[type='submit'][form='auto-deploy-rule-form']").click();
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("UI回归规则"));
  await page.locator("[data-action='auto-deploy-rule-preview']").click();
  await page.fill("#auto-deploy-rule-preview-form [name='ref']", "ui-regression/test");
  await page.locator("button[type='submit'][form='auto-deploy-rule-preview-form']").click();
  await page.waitForFunction(() => (document.querySelector("#auto-deploy-rule-preview-result")?.textContent || "").includes("会触发自动发布"));
  await page.locator("#modal-root .modal-head [data-action='close-modal']").click();
  await page.locator("[data-action='auto-deploy-rule-delete']").first().click();
  await page.locator("[data-action='auto-deploy-rule-delete-confirm']").click();
  await page.waitForFunction(() => !document.querySelector("#page")?.textContent.includes("UI回归规则"));
  assert.equal(await overflowX(page), 0, "项目设置自动发布规则不应横向溢出");

  // 阶段 2：PR 预览配置、门禁刷新与手动续期（全部通过路由 mock，不修改真实项目配置）。
  const stage2Sid = await page.evaluate(() => state.space && state.space.id);
  const stage2Original = await page.evaluate(async ({ sid, pid }) => {
    const [detailRes, webhookRes, projectsRes] = await Promise.all([
      fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects/${encodeURIComponent(pid)}`),
      fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects/${encodeURIComponent(pid)}/webhook`),
      fetch(`/api/v1/spaces/${encodeURIComponent(sid)}/projects`),
    ]);
    return {
      detail: await detailRes.json(),
      webhook: (await webhookRes.json()).webhook || {},
      projects: await projectsRes.json(),
    };
  }, { sid: stage2Sid, pid: ruleProjectId });
  assert.ok(stage2Original.detail && stage2Original.detail.project, "需要项目详情来验证预览增强 UI");
  const stage2Detail = stage2Original.detail;
  stage2Detail.project.preview_enabled = true;
  stage2Detail.project.preview_ttl_minutes = 60;
  stage2Detail.project.preview_env = "OLD=1";
  stage2Detail.project.preview_replicas = 0;
  stage2Detail.project.pr_gate_enabled = true;
  stage2Detail.project.pr_gate_required_approvals = 2;
  const stage2Projects = stage2Original.projects;
  for (const item of stage2Projects.items || []) {
    if (item.id === ruleProjectId) Object.assign(item, stage2Detail.project);
  }
  const stage2Webhook = {
    ...stage2Original.webhook, enabled: true, supported: true, preview_supported: true,
    refs: [], preview_enabled: true, preview_ttl_minutes: 60, preview_env: "OLD=1",
    preview_replicas: 0, preview_cpu_request: "", preview_cpu_limit: "",
    preview_memory_request: "", preview_memory_limit: "",
    pr_gate_enabled: false, pr_gate_required_approvals: 0,
  };
  const previewId = "11111111-1111-4111-8111-111111111111";
  let previewItem = {
    id: previewId, space_id: stage2Sid, project_id: ruleProjectId, provider: "gitlab", pr_number: 88,
    title: "UI 预览增强", source_branch: "feature/ui", target_branch: "main", status: "ACTIVE",
    build_id: null, deployment_id: null, host: "pr-88.preview.example.com", url: "https://pr-88.preview.example.com/",
    expires_at: new Date(Date.now() + 30 * 60 * 1000).toISOString(),
    gate_status: "PENDING", gate_approvals: 1, gate_required: 2, gate_detail: "等待审批 1/2",
  };
  const projectsPattern = `**/api/v1/spaces/${stage2Sid}/projects`;
  const detailPattern = `**/api/v1/spaces/${stage2Sid}/projects/${ruleProjectId}`;
  const webhookPattern = `**/api/v1/spaces/${stage2Sid}/projects/${ruleProjectId}/webhook`;
  const previewsPattern = `**/api/v1/spaces/${stage2Sid}/projects/${ruleProjectId}/previews*`;
  const renewPattern = `**/api/v1/spaces/${stage2Sid}/projects/${ruleProjectId}/previews/${previewId}/renew`;
  const gatePattern = `**/api/v1/spaces/${stage2Sid}/projects/${ruleProjectId}/previews/${previewId}/gate/refresh`;
  let stage2SavedWebhook = null;
  await page.route(projectsPattern, async (route) => {
    if (route.request().method() !== "GET") return route.continue();
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(stage2Projects) });
  });
  await page.route(detailPattern, async (route) => {
    if (route.request().method() !== "GET") return route.continue();
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(stage2Detail) });
  });
  await page.route(webhookPattern, async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ webhook: stage2Webhook }) });
      return;
    }
    if (route.request().method() === "PUT") {
      stage2SavedWebhook = route.request().postDataJSON();
      Object.assign(stage2Webhook, stage2SavedWebhook);
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ webhook: stage2Webhook, project: stage2Detail.project }) });
      return;
    }
    return route.continue();
  });
  await page.route(previewsPattern, async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ items: [previewItem] }) });
      return;
    }
    return route.continue();
  });
  await page.route(renewPattern, async (route) => {
    const body = route.request().postDataJSON();
    previewItem = { ...previewItem, expires_at: new Date(Date.now() + (Number(body.extend_minutes) + 24 * 60) * 60 * 1000).toISOString() };
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ preview: previewItem }) });
  });
  await page.route(gatePattern, async (route) => {
    previewItem = { ...previewItem, gate_status: "SUCCESS", gate_approvals: 2, gate_required: 2, gate_detail: "预览已就绪，审批 2/2" };
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ preview: previewItem }) });
  });

  await page.goto(`${BASE_URL}/#/projects/${ruleProjectId}/settings`, { waitUntil: "domcontentloaded" });
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForSelector("#app-panel:not([hidden])");
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("预览环境变量"));
  const webhookForm2 = page.locator("[data-form='project-webhook']");
  assert.equal(await webhookForm2.locator("[name='preview_env']").inputValue(), "OLD=1");
  await webhookForm2.locator("[name='preview_env']").fill("UI_RULE=1\nFEATURE_X=yes");
  await webhookForm2.locator("[name='preview_replicas']").fill("2");
  await webhookForm2.locator("[name='preview_cpu_request']").fill("100m");
  await webhookForm2.locator("[name='preview_memory_limit']").fill("256Mi");
  await webhookForm2.locator("[name='pr_gate_enabled']").check();
  await webhookForm2.locator("[name='pr_gate_required_approvals']").fill("2");
  const [saveWebhookResp] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith(`/projects/${ruleProjectId}/webhook`) && r.request().method() === "PUT"),
    webhookForm2.locator("button[type='submit']").click(),
  ]);
  assert.equal(saveWebhookResp.status(), 200);
  assert.equal(stage2SavedWebhook.preview_env, "UI_RULE=1\nFEATURE_X=yes");
  assert.equal(stage2SavedWebhook.preview_replicas, 2);
  assert.equal(stage2SavedWebhook.preview_cpu_request, "100m");
  assert.equal(stage2SavedWebhook.preview_memory_limit, "256Mi");
  assert.equal(stage2SavedWebhook.pr_gate_enabled, true);
  assert.equal(stage2SavedWebhook.pr_gate_required_approvals, 2);
  await page.waitForFunction(() => document.querySelector("[data-form='project-webhook'] [name='preview_env']")?.value.includes("FEATURE_X=yes"));

  await page.goto(`${BASE_URL}/#/projects/${ruleProjectId}/deployments`, { waitUntil: "domcontentloaded" });
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForSelector("#app-panel:not([hidden])");
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("UI 预览增强"));
  assert.match(await page.locator("#page").textContent(), /门禁/);
  assert.match(await page.locator("#page").textContent(), /等待中/);
  assert.match(await page.locator("#page").textContent(), /审批 1\/2/);
  await Promise.all([
    page.waitForResponse((r) => r.url().endsWith(`/gate/refresh`) && r.request().method() === "POST"),
    page.locator("[data-action='preview-gate-refresh']").click(),
  ]);
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("已通过"));
  await page.locator("[data-action='preview-renew']").click();
  await page.waitForSelector("#preview-renew-form");
  assert.equal(await page.locator("#preview-renew-form [name='extend_minutes']").inputValue(), "60");
  await Promise.all([
    page.waitForResponse((r) => r.url().endsWith(`/renew`) && r.request().method() === "POST"),
    page.locator("button[type='submit'][form='preview-renew-form']").click(),
  ]);
  await page.waitForFunction(() => document.body.textContent.includes("预览环境已续期"));
  assert.equal(await overflowX(page), 0, "项目设置预览增强与预览列表不应横向溢出");
  for (const pattern of [projectsPattern, detailPattern, webhookPattern, previewsPattern, renewPattern, gatePattern]) {
    await page.unroute(pattern);
  }

  // 构建供应链安全：产物展示签名/SBOM 徽标，证明弹窗展示验签结果、载荷与 SBOM。
  const scBuildId = "66666666-6666-4666-8666-666666666666";
  const scArtifactId = "77777777-7777-4777-8777-777777777777";
  const scArtifact = {
    id: scArtifactId,
    build_id: scBuildId,
    registry: "harbor.example.com",
    repository: "team/demo",
    tag: "v1",
    tags: ["v1"],
    dockerfile_path: "Dockerfile",
    digest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    size: 12345678,
    sbom_format: "cyclonedx-json",
    sbom_digest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    sbom_component_count: 3,
    attestation_algorithm: "Ed25519",
    attestation_key_id: "demo-key-placeholder",
    signed_at: "2026-12-24T10:00:00Z",
    attestation_status: "VERIFIED",
    created_at: "2026-12-24T10:00:00Z",
  };
  const scBuildDetailPattern = `**/api/v1/builds/${scBuildId}`;
  const scBuildLogsPattern = `**/api/v1/builds/${scBuildId}/logs*`;
  const scAttestationPattern = `**/api/v1/builds/${scBuildId}/artifacts/${scArtifactId}/attestation`;
  await page.route(scBuildDetailPattern, async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        build: {
          id: scBuildId, status: "SUCCEEDED", ref: "main", commit_sha: "abcdef123456", runner_id: "runner-1",
          snapshot_bytes: 2048, build_args: {}, created_at: "2026-12-24T09:58:00Z",
          started_at: "2026-12-24T09:59:00Z", finished_at: "2026-12-24T10:00:00Z",
        },
        project: { id: "88888888-8888-4888-8888-888888888888", name: "UI 供应链项目", status: "READY" },
        artifacts: [scArtifact],
        timeline: [],
        auto_deploy: null,
      }),
    });
  });
  await page.route(scBuildLogsPattern, async (route) => {
    await route.fulfill({ status: 200, contentType: "text/event-stream", body: "event: ready\ndata: {}\n\nevent: done\ndata: {}\n\n" });
  });
  await page.route(scAttestationPattern, async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        artifact: scArtifact,
        attestation: {
          algorithm: "Ed25519",
          key_id: "demo-key-placeholder",
          public_key: "dWktcmVncmVzc2lvbi1wdWJsaWMta2V5",
          fingerprint: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
          signed_at: "2026-12-24T10:00:00Z",
          payload: { version: 1, artifact_id: scArtifactId, digest: scArtifact.digest },
          payload_digest: "sha256:2222222222222222222222222222222222222222222222222222222222222222",
          signature: "dWktcmVncmVzc2lvbi1zaWduYXR1cmU=",
          valid: true,
          status: "VERIFIED",
        },
        sbom: {
          format: "cyclonedx-json",
          digest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
          component_count: 3,
          content: { bomFormat: "CycloneDX", components: [{ type: "library", name: "lodash", version: "4.17.21", purl: "pkg:npm/lodash@4.17.21" }] },
        },
      }),
    });
  });
  await page.evaluate((id) => { location.hash = `#/builds/${id}`; }, scBuildId);
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("UI 供应链项目"));
  const chainText = await page.locator("#page").textContent();
  assert.match(chainText, /已签名/);
  assert.match(chainText, /SBOM 3 组件/);
  await page.locator("[data-action='artifact-attestation']").click();
  await page.waitForSelector(".modal-panel");
  await page.waitForFunction(() => document.querySelector(".modal-panel")?.textContent.includes("验签通过"));
  const modalText = await page.locator(".modal-panel").textContent();
  assert.match(modalText, /验签通过/);
  assert.match(modalText, /Ed25519/);
  assert.match(modalText, /签名载荷/);
  assert.match(modalText, /pkg:npm\/lodash@4\.17\.21/);
  assert.match(modalText, /dWktcmVncmVzc2lvbi1zaWduYXR1cmU=/);
  await page.locator(".modal-foot [data-action='close-modal']").click();
  await page.waitForFunction(() => !document.querySelector(".modal-panel"));
  for (const pattern of [scAttestationPattern, scBuildLogsPattern, scBuildDetailPattern]) {
    await page.unroute(pattern);
  }

  // 阶段 5：数据任务编排与回滚（全部通过路由 mock，不访问真实集群）。
  const dtSid = await page.evaluate(() => state.space && state.space.id);
  const dtId = "99999999-9999-4999-8999-999999999999";
  const dtRunId = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
  const dtRollbackId = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
  const dtPattern = `**/api/v1/spaces/${dtSid}/projects/${ruleProjectId}/data-tasks**`;
  let dtTask = null;
  let dtRuns = [];
  const dtJson = (route, status, body) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(dtPattern, async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const method = req.method();
    if (url.pathname.endsWith("/data-tasks")) {
      if (method === "GET") {
        return dtJson(route, 200, {
          items: dtTask ? [dtTask] : [], recent_runs: dtRuns, environments: ["default"],
          default_timeout_seconds: 600, max_timeout_seconds: 3600,
        });
      }
      if (method === "POST") {
        const body = req.postDataJSON();
        dtTask = {
          id: dtId, space_id: dtSid, project_id: ruleProjectId, name: body.name,
          description: body.description || "", environment: body.environment || "",
          image: body.image || "", secret_name: body.secret_name || "",
          command: body.command, rollback_command: body.rollback_command || "",
          timeout_seconds: body.timeout_seconds || 600, created_at: new Date().toISOString(),
        };
        return dtJson(route, 201, { task: dtTask });
      }
    }
    if (dtTask && url.pathname.endsWith(`/data-tasks/${dtId}`)) {
      if (method === "PATCH") {
        Object.assign(dtTask, req.postDataJSON());
        return dtJson(route, 200, { task: dtTask });
      }
      if (method === "DELETE") {
        dtTask = null;
        dtRuns = [];
        return route.fulfill({ status: 204, body: "" });
      }
    }
    if (dtTask && url.pathname.endsWith(`/data-tasks/${dtId}/run`) && method === "POST") {
      const run = {
        id: dtRunId, task_id: dtTask.id, task_name: dtTask.name, kind: "FORWARD",
        environment: dtTask.environment, target_id: "target-1", namespace: "app-a",
        image: dtTask.image || "harbor.example.com/team/web@sha256:aaa",
        command: dtTask.command, timeout_seconds: dtTask.timeout_seconds, status: "SUCCEEDED",
        job_name: "fc-data-abcdef123456", log_text: "",
        created_at: new Date().toISOString(), started_at: new Date().toISOString(), finished_at: new Date().toISOString(),
      };
      dtRuns = [run];
      dtTask.last_run = { ...run, log_text: "" };
      return dtJson(route, 200, { run });
    }
    if (dtTask && url.pathname.endsWith(`/runs/${dtRunId}`) && method === "GET") {
      return dtJson(route, 200, { run: { ...dtRuns[0], log_text: "[web-0] migrated 3 tables\n" } });
    }
    if (dtTask && url.pathname.endsWith(`/runs/${dtRunId}/rollback`) && method === "POST") {
      const run = {
        ...dtRuns[0], id: dtRollbackId, kind: "ROLLBACK", rollback_of: dtRunId,
        command: dtTask.rollback_command, status: "SUCCEEDED", job_name: "fc-data-bbbbbbbbbbbb",
        created_at: new Date().toISOString(), started_at: new Date().toISOString(), finished_at: new Date().toISOString(),
      };
      dtRuns = [run, ...dtRuns];
      return dtJson(route, 200, { run });
    }
    return dtJson(route, 404, { error: { code: "NOT_FOUND", message: "data task route not mocked" } });
  });

  await page.goto(`${BASE_URL}/#/projects/${ruleProjectId}/data_tasks`, { waitUntil: "domcontentloaded" });
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForSelector("#app-panel:not([hidden])");
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("还没有配置数据任务"));
  await page.locator("[data-action='data-task-add']").click();
  await page.fill("#data-task-form [name='name']", "UI回归迁移");
  await page.fill("#data-task-form [name='command']", "npm run migrate");
  await page.fill("#data-task-form [name='rollback_command']", "npm run migrate:down");
  await page.fill("#data-task-form [name='timeout_seconds']", "120");
  await page.locator("button[type='submit'][form='data-task-form']").click();
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("UI回归迁移"));
  assert.match(await page.locator("#page").textContent(), /最近成功构建镜像/);
  await page.locator("[data-action='data-task-run']").click();
  await page.waitForFunction(() => (document.querySelector("#page")?.textContent || "").includes("SUCCEEDED"));
  await page.locator("[data-action='data-task-log']").first().click();
  await page.waitForFunction(() => (document.querySelector("#data-task-log-body")?.textContent || "").includes("migrated 3 tables"));
  await page.locator(".modal-foot [data-action='close-modal']").click();
  await page.waitForFunction(() => !document.querySelector(".modal-panel"));
  await page.locator("[data-action='data-task-rollback']").first().click();
  await page.locator("[data-action='data-task-rollback-confirm']").click();
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("回滚"));
  await page.locator("[data-action='data-task-edit']").click();
  await page.fill("#data-task-form [name='name']", "UI回归迁移v2");
  await page.locator("button[type='submit'][form='data-task-form']").click();
  await page.waitForFunction(() => document.querySelector("#page")?.textContent.includes("UI回归迁移v2"));
  await page.locator("[data-action='data-task-delete']").click();
  await page.locator("[data-action='data-task-delete-confirm']").click();
  await page.waitForFunction(() => !document.querySelector("#page")?.textContent.includes("UI回归迁移v2"));
  assert.equal(await overflowX(page), 0, "项目数据任务页不应横向溢出");
  await page.unroute(dtPattern);

  // 移动端：390px 下核心页面无横向溢出，菜单可开合。
  const mobile = await browser.newContext({
    viewport: { width: 390, height: 844 },
    storageState: await desktop.storageState(),
  });
  const mpage = await mobile.newPage();
  watchErrors(mpage, "mobile");
  await mpage.goto(BASE_URL, { waitUntil: "domcontentloaded" });
  await mpage.waitForSelector("#app-panel:not([hidden])");
  await mpage.waitForFunction(() => document.querySelector("#page") && document.querySelector("#page").textContent.trim().length > 50);

  for (const hash of ["#/overview", "#/projects", "#/builds"]) {
    await gotoHash(mpage, hash);
    assert.equal(await overflowX(mpage), 0, `移动端 ${hash} 不应横向溢出`);
  }

  await gotoHash(mpage, "#/overview");
  await mpage.click("#menu-btn");
  await mpage.waitForSelector("#app-panel.nav-open");
  assert.equal(await mpage.locator("#scrim").isVisible(), true, "移动端菜单遮罩应可见");
  await mpage.click("#scrim");
  await mpage.waitForFunction(() => !document.querySelector("#app-panel").classList.contains("nav-open"));

  // 部署向导步骤 2：只用本地 state 渲染，不调用生成/部署接口。
  // 覆盖空白行切换 Secret 引用后，切换折叠区触发重渲染仍保持 Secret 引用。
  await mpage.evaluate(() => {
    const project = state.projects[0];
    if (!project) throw new Error("当前空间没有项目");
    state.wizard = {
      projectId: project.id,
      buildId: "",
      artifactId: "",
      step: 2,
      raw: {
        app: { name: "ui-regression" },
        ports: [{ name: "http", container_port: 3000, service_port: 3000, protocol: "TCP" }],
        env: Array.from({ length: 8 }, (_, i) => ({ name: `ENV_${i + 1}`, value: `value-${i + 1}` })),
        ingress: { enabled: true, host: "ui-regression.example.com", path: "/", path_type: "Prefix", tls: false, tls_secret: "" },
        volumes: [],
        volume_mounts: [],
        config_maps: [],
        secrets: [],
        env_from: [],
      },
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
      envFromRowsExtra: 0,
      sections: {},
      cmRowsExtra: 0,
      secRowsExtra: 0,
      cmPairExtras: {},
      secPairExtras: {},
      environment: "",
    };
    state.route = { name: "deploy", query: new URLSearchParams() };
    renderCurrent();
  });
  await mpage.waitForSelector("[data-action='wizard-env-add']");

  // 长环境变量列表：默认只显示前 6 条，支持展开与筛选，且不丢输入值。
  const visibleEnvRows = () => mpage.evaluate(() => [...document.querySelectorAll("[data-env-row]")].filter((row) => !row.hidden).length);
  assert.equal(await mpage.locator("[data-env-row]").count(), 8);
  assert.equal(await visibleEnvRows(), 6, "超过 6 条时默认折叠");
  await mpage.waitForSelector("[data-env-filter]");
  await mpage.click("[data-action='wizard-env-toggle-all']");
  await mpage.waitForFunction(() => [...document.querySelectorAll("[data-env-row]")].filter((row) => !row.hidden).length === 8);
  assert.match(await mpage.locator("[data-action='wizard-env-toggle-all']").textContent(), /收起/);
  await mpage.fill("[data-env-filter]", "ENV_7");
  await mpage.waitForFunction(() => [...document.querySelectorAll("[data-env-row]")].filter((row) => !row.hidden).length === 1);
  assert.match(await mpage.locator("[data-env-filter-info]").textContent(), /匹配 1 \/ 8 项/);
  await mpage.fill("[data-env-filter]", "");
  await mpage.waitForFunction(() => [...document.querySelectorAll("[data-env-row]")].filter((row) => !row.hidden).length === 8);
  await mpage.click("[data-action='wizard-env-toggle-all']");
  await mpage.waitForFunction(() => [...document.querySelectorAll("[data-env-row]")].filter((row) => !row.hidden).length === 6);

  const rowsBefore = await mpage.locator("[data-env-row]").count();
  await mpage.click("[data-action='wizard-env-add']");
  await mpage.waitForFunction((n) => document.querySelectorAll("[data-env-row]").length === n + 1, rowsBefore);
  const lastRow = mpage.locator("[data-env-row]").last();
  assert.equal(await lastRow.isVisible(), true, "收起态下新增的待填行应可见");
  await lastRow.locator("[data-env-kind]").selectOption("secret");
  await mpage.waitForFunction(() => {
    const row = document.querySelector("[data-env-row]:last-child");
    return row && row.querySelector("[data-env-kind]").value === "secret"
      && row.querySelector("[data-env-value-field]").hidden
      && !row.querySelector("[data-env-ref-field]").hidden;
  });
  await mpage.click("[data-action='wizard-toggle-section'][data-section='storage']");
  await mpage.waitForFunction((n) => {
    const row = document.querySelector("[data-env-row]:last-child");
    return document.querySelectorAll("[data-env-row]").length === n + 1
      && row && row.querySelector("[data-env-kind]").value === "secret"
      && row.querySelector("[data-env-value-field]").hidden
      && !row.querySelector("[data-env-ref-field]").hidden;
  }, rowsBefore);
  assert.equal(await overflowX(mpage), 0, "移动端部署向导步骤 2 不应横向溢出");

  const pop = mpage.locator(".wz-card details.pop").first();
  await pop.locator("summary").click();
  await mpage.waitForFunction(() => {
    const body = document.querySelector(".wz-card details.pop");
    return body && body.open;
  });
  const popBox = await pop.locator(".pop-body").boundingBox();
  assert.ok(popBox && popBox.x >= 0 && popBox.x + popBox.width <= 390, "帮助气泡不应超出 390px 视口");
  await pop.locator("summary").click();

  await lastRow.locator("[data-action='wizard-env-remove']").click();
  await mpage.waitForFunction((n) => document.querySelectorAll("[data-env-row]").length === n, rowsBefore);

  assert.deepEqual(errors, [], `存在控制台或页面错误：\n${errors.join("\n")}`);
  console.log("UI regression passed: audit/credentials/builds pagination, supply chain attestation modal, deployment status/diagnostics states, auto deploy rules, data tasks run/rollback, PR preview gate/renew/config, overflow, mobile menu, wizard env state, help popover");
} finally {
  await browser.close();
}
