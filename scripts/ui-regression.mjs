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
  console.log("UI regression passed: audit/credentials/builds pagination, deployment status states, auto deploy rules, overflow, mobile menu, wizard env state, help popover");
} finally {
  await browser.close();
}
