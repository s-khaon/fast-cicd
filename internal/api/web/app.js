// SPDX-License-Identifier: Apache-2.0
/* global fetch, document, window */

const state = {
  user: null,
  spaces: [],
  space: null,
  credentials: [],
  projects: [],
  build: null,
  events: null,
  spec: null,
  specAppSpec: null,
  specEvidence: null,
  specValidation: null,
  plan: null,
  deployment: null,
  deploymentTimer: null,
};

const $ = (sel) => document.querySelector(sel);

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined || value === null || value === false) continue;
    if (key === "class") node.className = value;
    else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else node.setAttribute(key, value);
  }
  for (const child of children) {
    if (child === null || child === undefined) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return node;
}

async function api(path, { method = "GET", body } = {}) {
  const headers = {};
  if (method !== "GET") headers["Content-Type"] = "application/json";
  const res = await fetch("/api/v1" + path, {
    method,
    credentials: "same-origin",
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data = {};
  try {
    data = await res.json();
  } catch {
    data = {};
  }
  if (!res.ok) {
    const err = data.error || {};
    const details = Array.isArray(err.details) && err.details.length ? "\n- " + err.details.join("\n- ") : "";
    const e = new Error(`${err.code || "HTTP_" + res.status}: ${err.message || "请求失败"}${details}`);
    e.status = res.status;
    throw e;
  }
  return data;
}

function output(value) {
  const text = typeof value === "string" ? value : JSON.stringify(value, null, 2);
  $("#output").textContent = text;
}

function fmtTime(value) {
  if (!value) return "-";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? value : d.toLocaleString();
}

function setHealth(ok, text) {
  const badge = $("#health");
  badge.textContent = text;
  badge.className = "badge " + (ok ? "ok" : "bad");
}

async function boot() {
  try {
    const res = await fetch("/healthz");
    setHealth(res.ok, res.ok ? "healthy" : "unhealthy");
  } catch {
    setHealth(false, "unreachable");
  }
  try {
    const version = await fetch("/api/v1/version").then((r) => r.json());
    $("#version").textContent = version.version || "dev";
  } catch {
    /* ignore */
  }
  try {
    await loadMe();
  } catch (err) {
    $("#app-panel").hidden = true;
    $("#login-panel").hidden = false;
    if (err.status !== 401) {
      $("#login-error").textContent = err.message;
    }
  }
}

async function loadMe() {
  const me = await api("/me");
  state.user = me.user;
  state.spaces = me.spaces || [];
  $("#login-panel").hidden = true;
  $("#app-panel").hidden = false;
  $("#who").textContent = `${state.user.display_name} <${state.user.email}>`;
  $("#logout").hidden = false;
  renderSpaces();
}

function renderSpaces() {
  const list = $("#space-list");
  list.replaceChildren();
  if (!state.spaces.length) {
    list.append(el("li", { class: "muted" }, "还没有空间"));
    return;
  }
  for (const space of state.spaces) {
    const active = state.space && state.space.id === space.id;
    list.append(
      el(
        "li",
        {},
        el(
          "button",
          {
            class: "space-btn" + (active ? " active" : ""),
            onclick: () => selectSpace(space),
          },
          `${space.name} (${space.role})`
        )
      )
    );
  }
}

async function selectSpace(space) {
  state.space = space;
  state.projects = [];
  state.credentials = [];
  state.spec = null;
  state.specAppSpec = null;
  state.specEvidence = null;
  state.specValidation = null;
  state.plan = null;
  state.deployment = null;
  stopDeploymentPoll();
  closeBuildStream();
  renderSpaces();
  $("#space-title").textContent = `${space.name} · ${space.slug}`;
  $("#spec-editor").hidden = true;
  $("#spec-status").textContent = "尚未生成";
  $("#plan-meta").textContent = "尚未生成";
  $("#plan-diff").textContent = "";
  $("#plan-manifest").textContent = "";
  $("#deploy-plan").disabled = true;
  $("#deployment-detail").hidden = true;
  $("#deployment-history").replaceChildren();
  $("#deployment-status").className = "badge muted";
  $("#deployment-status").textContent = "尚未部署";
  output("已选择空间，加载凭证与 target…");
  await Promise.all([loadCredentials(), loadTargets(), loadAudit(), loadProjects()]);
}

async function loadCredentials() {
  const tbody = $("#credential-table tbody");
  tbody.replaceChildren();
  try {
    const data = await api(`/spaces/${state.space.id}/credentials`);
    state.credentials = data.items || [];
    renderCredentialOptions();
    if (!state.credentials.length) {
      tbody.append(el("tr", {}, el("td", { colspan: "4", class: "muted" }, "暂无凭证")));
      return;
    }
    for (const cred of data.items) {
      const status = cred.revoked_at ? "已撤销" : "有效";
      const action = cred.revoked_at
        ? el("span", { class: "muted" }, "-")
        : el(
            "button",
            {
              class: "danger small",
              onclick: async () => {
                if (!window.confirm("确认撤销该凭证？撤销后相关 target 无法再执行自检。")) return;
                try {
                  await api(`/spaces/${state.space.id}/credentials/${cred.id}`, { method: "DELETE" });
                  await loadCredentials();
                  output("凭证已撤销");
                } catch (err) {
                  output(err.message);
                }
              },
            },
            "撤销"
          );
      tbody.append(el("tr", {}, el("td", {}, cred.type), el("td", {}, cred.fingerprint), el("td", {}, status), el("td", {}, action)));
    }
  } catch (err) {
    tbody.append(el("tr", {}, el("td", { colspan: "4", class: "error" }, err.message)));
  }
}

async function loadTargets() {
  const tbody = $("#target-table tbody");
  tbody.replaceChildren();
  try {
    const data = await api(`/spaces/${state.space.id}/targets`);
    if (!data.items.length) {
      tbody.append(el("tr", {}, el("td", { colspan: "4", class: "muted" }, "暂无 target")));
      return;
    }
    for (const target of data.items) {
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, target.name),
          el("td", {}, target.namespace),
          el("td", {}, target.status),
          el(
            "td",
            {},
            el(
              "button",
              { class: "small", onclick: () => probeTarget(target) },
              "权限自检"
            ),
            " ",
            el(
              "button",
              { class: "secondary small", onclick: () => listNamespaces(target) },
              "namespace"
            )
          )
        )
      );
    }
  } catch (err) {
    tbody.append(el("tr", {}, el("td", { colspan: "4", class: "error" }, err.message)));
  }
}

async function probeTarget(target) {
  output(`正在自检 ${target.name}/${target.namespace}…`);
  try {
    const data = await api(`/spaces/${state.space.id}/targets/${target.id}/probe`, { method: "POST", body: {} });
    output(data);
    await loadTargets();
    await loadAudit();
  } catch (err) {
    output(err.message);
    await loadTargets();
  }
}

async function listNamespaces(target) {
  try {
    const data = await api(`/spaces/${state.space.id}/targets/${target.id}/namespaces`);
    output(data);
  } catch (err) {
    output(err.message);
  }
}

async function loadAudit() {
  const list = $("#audit-list");
  list.replaceChildren();
  try {
    const data = await api(`/spaces/${state.space.id}/audit-events?limit=20`);
    if (!data.items.length) {
      list.append(el("li", { class: "muted" }, "暂无审计记录"));
      return;
    }
    for (const event of data.items) {
      list.append(
        el(
          "li",
          {},
          `${fmtTime(event.created_at)} · ${event.action} · ${event.result} · ${event.resource_type}`
        )
      );
    }
  } catch (err) {
    if (err.status === 403) {
      list.append(el("li", { class: "muted" }, "仅 owner 可查看审计"));
    } else {
      list.append(el("li", { class: "error" }, err.message));
    }
  }
}

const SOURCE_CREDENTIAL_TYPES = { github: "git", gitlab: "gitlab", ssh_path: "ssh" };

function renderCredentialOptions() {
  const sourceSelect = $("#project-source-credential");
  const registrySelect = $("#project-registry-credential");
  if (!sourceSelect || !registrySelect) return;
  const kind = $("#project-source").value;
  const wantType = SOURCE_CREDENTIAL_TYPES[kind];
  const fill = (select, types, placeholder) => {
    select.replaceChildren();
    select.append(el("option", { value: "" }, placeholder));
    for (const cred of state.credentials) {
      if (cred.revoked_at || !types.includes(cred.type)) continue;
      select.append(el("option", { value: cred.id }, `${cred.type} · ${cred.fingerprint.slice(0, 18)}`));
    }
  };
  fill(sourceSelect, [wantType], "选择源码凭证");
  fill(registrySelect, ["registry"], "选择 Harbor 凭证（可留空）");
}

function toggleProjectSource() {
  const kind = $("#project-source").value;
  for (const node of document.querySelectorAll("[data-source]")) {
    node.hidden = node.dataset.source !== kind;
  }
  renderCredentialOptions();
}

function projectSourcePayload(kind) {
  if (kind === "github") {
    return { repo_ref: $("#project-repo").value.trim(), endpoint: "" };
  }
  if (kind === "gitlab") {
    return { repo_ref: $("#project-gitlab-repo").value.trim(), endpoint: $("#project-endpoint").value.trim() };
  }
  return {
    repo_ref: $("#project-ssh-ref").value.trim() || "main",
    endpoint: $("#project-ssh-host").value.trim(),
    path: $("#project-ssh-path").value.trim(),
  };
}

async function loadProjects() {
  const tbody = $("#project-table tbody");
  const select = $("#build-project");
  const specSelect = $("#spec-project");
  if (!tbody || !select) return;
  tbody.replaceChildren();
  select.replaceChildren();
  if (specSelect) specSelect.replaceChildren();
  try {
    const data = await api(`/spaces/${state.space.id}/projects`);
    state.projects = data.items || [];
    if (!state.projects.length) {
      tbody.append(el("tr", {}, el("td", { colspan: "6", class: "muted" }, "暂无项目")));
      select.append(el("option", { value: "" }, "暂无项目"));
      if (specSelect) specSelect.append(el("option", { value: "" }, "暂无项目"));
      return;
    }
    for (const project of state.projects) {
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, project.name),
          el("td", {}, project.source_kind),
          el("td", {}, project.image_repository),
          el("td", {}, project.status),
          el("td", {}, "-"),
          el(
            "td",
            {},
            el(
              "button",
              {
                class: "small",
                onclick: () => {
                  $("#build-project").value = project.id;
                  $("#build-ref").value = "";
                },
              },
              "选择构建"
            )
          )
        )
      );
      select.append(el("option", { value: project.id }, `${project.name} (${project.status})`));
      if (specSelect) specSelect.append(el("option", { value: project.id }, `${project.name} (${project.status})`));
    }
    if (!select.value && state.projects.length) {
      select.value = state.projects[0].id;
    }
    if (specSelect && !specSelect.value && state.projects.length) {
      specSelect.value = state.projects[0].id;
      await loadSpecBuilds();
    }
  } catch (err) {
    tbody.append(el("tr", {}, el("td", { colspan: "6", class: "error" }, err.message)));
  }
}

async function loadSpecBuilds() {
  const select = $("#spec-build");
  if (!select || !state.space) return;
  const projectId = $("#spec-project").value;
  select.replaceChildren();
  if (!projectId) {
    select.append(el("option", { value: "" }, "请选择项目"));
    return;
  }
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}`);
    const builds = (data.builds || []).filter((build) => build.status === "SUCCEEDED");
    if (!builds.length) {
      select.append(el("option", { value: "" }, "暂无成功构建，请先构建"));
      return;
    }
    for (const build of builds) {
      select.append(el("option", { value: build.id }, `${build.commit_sha.slice(0, 8)} · ${build.ref || "main"}`));
    }
  } catch (err) {
    select.append(el("option", { value: "" }, err.message));
  }
  await loadDeploymentHistory();
}

function parseBuildArgs(raw) {
  const out = {};
  for (const pair of raw.split(",")) {
    const item = pair.trim();
    if (!item) continue;
    const idx = item.indexOf("=");
    if (idx <= 0) continue;
    out[item.slice(0, idx).trim()] = item.slice(idx + 1).trim();
  }
  return out;
}

function closeBuildStream() {
  if (state.events) {
    state.events.close();
    state.events = null;
  }
}

function setBuildStatus(text, error = false) {
  const node = $("#build-status");
  node.textContent = text;
  node.className = error ? "badge err" : "badge muted";
}

function appendBuildLine(line) {
  const node = $("#build-logs");
  node.textContent += line + "\n";
  node.scrollTop = node.scrollHeight;
}

function watchBuild(buildId) {
  closeBuildStream();
  $("#build-logs").textContent = "";
  $("#build-cancel").disabled = false;
  state.build = { id: buildId };
  setBuildStatus(`构建 ${buildId} 进行中…`);
  const source = new window.EventSource(`/api/v1/builds/${buildId}/logs`);
  state.events = source;
  source.onmessage = (event) => appendBuildLine(event.data);
  source.addEventListener("status", (event) => {
    try {
      const info = JSON.parse(event.data);
      setBuildStatus(`状态：${info.status}${info.error_code ? " · " + info.error_code : ""}`, info.status === "FAILED" || info.status === "TIMEOUT");
    } catch {
      /* ignore */
    }
  });
  source.addEventListener("done", () => {
    closeBuildStream();
    $("#build-cancel").disabled = true;
    loadProjects();
  });
  source.onerror = () => {
    if (state.events) {
      appendBuildLine("[连接中断，自动重连中…]");
    }
  };
}

async function triggerBuild(event) {
  event.preventDefault();
  if (!state.space) return;
  const projectId = $("#build-project").value;
  if (!projectId) {
    output("请先创建项目");
    return;
  }
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/builds`, {
      method: "POST",
      body: { ref: $("#build-ref").value.trim(), build_args: parseBuildArgs($("#build-args").value) },
    });
    const build = data.build;
    const suffix = data.deduplicated ? "（命中幂等键，复用已有构建）" : "";
    output({ build, deduplicated: !!data.deduplicated });
    watchBuild(build.id);
    setBuildStatus(`构建 ${build.id} · ${build.status}${suffix}`);
    await loadProjects();
  } catch (err) {
    setBuildStatus(err.message, true);
    output(err.message);
  }
}

function setSpecStatus(text, error = false) {
  const node = $("#spec-status");
  node.textContent = text;
  node.className = error ? "badge err" : "badge muted";
}

function renderSpecEvidence(evidence) {
  const list = $("#spec-evidence");
  list.replaceChildren();
  const fields = (evidence && evidence.fields) || {};
  const paths = Object.keys(fields).sort();
  if (!paths.length) {
    list.append(el("li", { class: "muted" }, "暂无证据"));
    return;
  }
  for (const path of paths) {
    const meta = fields[path];
    const classes = ["evidence"];
    if (meta.origin === "ai") classes.push("ai-value");
    if (meta.confidence < 0.6) classes.push("low-confidence");
    const confidence = Math.round((meta.confidence || 0) * 100);
    const bits = [`${path}`, `${meta.source || "unknown"}`, `${confidence}%`, meta.origin || ""];
    if (meta.required) bits.push("必填");
    list.append(el("li", { class: classes.join(" "), title: meta.note || "" }, bits.filter(Boolean).join(" · ")));
  }
}

function renderSpecIssues(validation) {
  const list = $("#spec-issues");
  list.replaceChildren();
  const issues = (validation && validation.issues) || [];
  if (!issues.length) {
    list.append(el("li", { class: "muted" }, "无阻塞问题"));
    return;
  }
  for (const issue of issues) {
    const classes = ["issue", issue.severity === "warning" ? "muted" : "error"];
    list.append(el("li", { class: classes.join(" ") }, `${issue.field} · ${issue.code} · ${issue.message}`));
  }
}

function renderSpec() {
  const spec = state.specAppSpec;
  if (!spec) return;
  $("#spec-editor").hidden = false;
  const evidence = state.specEvidence || {};
  const validation = state.specValidation || {};
  $("#spec-app-name").value = (spec.app && spec.app.name) || "";
  $("#spec-image").value = (spec.image && spec.image.digest) || "";
  $("#spec-replicas").value = spec.replicas || 1;
  const port = (spec.ports && spec.ports[0]) || {};
  $("#spec-container-port").value = port.container_port || "";
  $("#spec-service-port").value = port.service_port || "";
  const requests = (spec.resources && spec.resources.requests) || {};
  const limits = (spec.resources && spec.resources.limits) || {};
  $("#spec-cpu-req").value = requests.cpu || "";
  $("#spec-mem-req").value = requests.memory || "";
  $("#spec-cpu-lim").value = limits.cpu || "";
  $("#spec-mem-lim").value = limits.memory || "";
  const readiness = (spec.probes && spec.probes.readiness) || {};
  $("#spec-probe-path").value = readiness.path || "";
  $("#spec-probe-port").value = readiness.port || "";
  $("#spec-strategy").value = (spec.strategy && spec.strategy.type) || "RollingUpdate";
  const ingress = spec.ingress || {};
  $("#spec-ingress-enabled").checked = !!ingress.enabled;
  $("#spec-ingress-host").value = ingress.host || "";
  $("#spec-ingress-path").value = ingress.path || "/";
  $("#spec-ingress-tls").checked = !!ingress.tls;
  $("#spec-env").value = JSON.stringify(spec.env || [], null, 2);
  const fill = Math.round((validation.fill_rate || evidence.fill_rate || 0) * 100);
  $("#spec-fill").textContent = `自动填充 ${fill}%`;
  setSpecStatus(`${state.spec.status} · 修订 ${state.spec.revision} · AI ${state.spec.ai_provider || "rules"}`,
    state.spec.status === "NEEDS_INPUT");
  renderSpecEvidence(evidence);
  renderSpecIssues(validation);
}

function collectSpecForm() {
  const spec = JSON.parse(JSON.stringify(state.specAppSpec));
  spec.schema_version = spec.schema_version || "v1";
  spec.app = spec.app || { name: "" };
  spec.app.name = $("#spec-app-name").value.trim();
  spec.replicas = Number($("#spec-replicas").value) || 1;
  if (!Array.isArray(spec.ports) || !spec.ports.length) spec.ports = [{ name: "http", protocol: "TCP" }];
  spec.ports[0].container_port = Number($("#spec-container-port").value) || 0;
  spec.ports[0].service_port = Number($("#spec-service-port").value) || spec.ports[0].container_port;
  spec.resources = spec.resources || { requests: {}, limits: {} };
  spec.resources.requests = {
    cpu: $("#spec-cpu-req").value.trim(),
    memory: $("#spec-mem-req").value.trim(),
  };
  spec.resources.limits = {
    cpu: $("#spec-cpu-lim").value.trim(),
    memory: $("#spec-mem-lim").value.trim(),
  };
  spec.probes = spec.probes || {};
  spec.probes.readiness = {
    ...(spec.probes.readiness || {}),
    path: $("#spec-probe-path").value.trim(),
    port: Number($("#spec-probe-port").value) || 0,
  };
  spec.strategy = spec.strategy || {};
  spec.strategy.type = $("#spec-strategy").value;
  spec.ingress = spec.ingress || {};
  spec.ingress.enabled = $("#spec-ingress-enabled").checked;
  spec.ingress.host = $("#spec-ingress-host").value.trim();
  spec.ingress.path = $("#spec-ingress-path").value.trim() || "/";
  spec.ingress.tls = $("#spec-ingress-tls").checked;
  if (spec.ingress.enabled && !spec.ingress.path_type) spec.ingress.path_type = "Prefix";
  const envText = $("#spec-env").value.trim();
  spec.env = envText ? JSON.parse(envText) : [];
  return spec;
}

async function generateSpec() {
  if (!state.space) return;
  const projectId = $("#spec-project").value;
  if (!projectId) {
    setSpecStatus("请先创建项目", true);
    return;
  }
  const buildId = $("#spec-build").value;
  try {
    setSpecStatus("正在收集证据并生成 AppSpec…");
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/specs/generate`, {
      method: "POST",
      body: buildId ? { build_id: buildId } : {},
    });
    state.spec = data.spec;
    state.specAppSpec = JSON.parse(data.spec.app_spec);
    state.specEvidence = data.evidence;
    state.specValidation = data.validation;
    state.plan = null;
    $("#plan-meta").textContent = "尚未生成";
    $("#plan-diff").textContent = "";
    $("#plan-manifest").textContent = "";
    renderSpec();
    output({ spec: data.spec, ai: data.ai, validation: data.validation });
  } catch (err) {
    setSpecStatus(err.message, true);
    output(err.message);
  }
}

async function saveSpec(event) {
  event.preventDefault();
  if (!state.spec) return;
  let spec;
  try {
    spec = collectSpecForm();
  } catch (err) {
    setSpecStatus("环境变量 JSON 非法：" + err.message, true);
    return;
  }
  try {
    const data = await api(`/specs/${state.spec.id}`, { method: "PATCH", body: { app_spec: spec } });
    state.spec = data.spec;
    state.specAppSpec = JSON.parse(data.spec.app_spec);
    state.specEvidence = data.evidence;
    state.specValidation = data.validation;
    if (state.specValidation.status !== "PENDING_CONFIRM") {
      $("#plan-meta").textContent = "字段已修改，旧 DeployPlan 已失效";
    }
    $("#deploy-plan").disabled = true;
    stopDeploymentPoll();
    renderSpec();
    output({ spec: data.spec, validation: data.validation });
  } catch (err) {
    setSpecStatus(err.message, true);
    output(err.message);
  }
}

async function confirmSpec() {
  if (!state.spec) return;
  try {
    const data = await api(`/specs/${state.spec.id}/confirm`, { method: "POST", body: {} });
    state.plan = data.plan;
    state.spec = data.spec;
    const planState = data.state || {};
    const stateText = planState.usable ? "可用" : planState.expired ? "已过期" : planState.invalidated ? "已失效" : "不可用";
    $("#plan-meta").textContent = `plan ${data.plan.plan_hash} · ${stateText} · 过期 ${fmtTime(data.plan.expires_at)}`;
    $("#plan-diff").textContent = data.diff || "（无差异）";
    $("#plan-manifest").textContent = data.manifest || "";
    $("#deploy-plan").disabled = false;
    state.deployment = null;
    stopDeploymentPoll();
    $("#deployment-detail").hidden = true;
    setDeploymentStatus("plan 已确认，可以部署", "info");
    output({ plan: data.plan, state: data.state });
  } catch (err) {
    setSpecStatus(err.message, true);
    output(err.message);
  }
}

function stopDeploymentPoll() {
  if (state.deploymentTimer) {
    clearTimeout(state.deploymentTimer);
    state.deploymentTimer = null;
  }
}

function deploymentTerminal(status) {
  return status === "SUCCEEDED" || status === "FAILED" || status === "ROLLED_BACK";
}

function deploymentTone(status) {
  switch (status) {
    case "SUCCEEDED":
      return "ok";
    case "FAILED":
      return "err";
    case "ROLLED_BACK":
      return "warn";
    case "QUEUED":
    case "DEPLOYING":
      return "info";
    default:
      return "muted";
  }
}

function setDeploymentStatus(text, tone = "muted") {
  const node = $("#deployment-status");
  node.textContent = text;
  node.className = `badge ${tone}`;
}

function renderDeployment(data) {
  const dep = data.deployment || data;
  if (!dep || !dep.id) return;
  state.deployment = dep;
  $("#deployment-detail").hidden = false;
  const health = dep.health_result || {};
  const error = dep.error_code ? ` · ${dep.error_code}: ${dep.error_detail || ""}` : "";
  const access = health.access_url ? ` · 访问地址 ${health.access_url}` : "";
  const dry = health.dry_run ? " · dry-run" : "";
  setDeploymentStatus(`${dep.status} · revision ${dep.revision}${dry}`, deploymentTone(dep.status));
  $("#deployment-meta").textContent =
    `deployment ${dep.id} · digest ${dep.image_digest} · namespace ${dep.namespace}${error}${access}`;
  const tbody = $("#deployment-pods tbody");
  tbody.replaceChildren();
  const pods = health.pods || [];
  if (!pods.length) {
    tbody.append(el("tr", {}, el("td", { colspan: "5", class: "muted" }, "暂无 Pod 状态")));
  }
  for (const pod of pods) {
    const containers = (pod.containers || [])
      .map((c) => `${c.name}:${c.ready ? "ready" : "not-ready"}${c.reason ? "/" + c.reason : ""}`)
      .join(" ");
    tbody.append(
      el("tr", {},
        el("td", {}, pod.name),
        el("td", {}, pod.phase),
        el("td", {}, pod.ready ? "是" : "否"),
        el("td", {}, String(pod.restarts || 0)),
        el("td", {}, containers || "-")
      )
    );
  }
  const events = data.events || [];
  $("#deployment-events").textContent = events
    .map((event) => `[${event.phase}] ${event.message}`)
    .join("\n");
  $("#deployment-rollback").disabled = !dep.revision || dep.revision < 2;
}

async function openDeployment(id) {
  try {
    const data = await api(`/deployments/${id}`);
    renderDeployment(data);
    stopDeploymentPoll();
    if (!deploymentTerminal(data.deployment.status)) {
      state.deploymentTimer = setTimeout(() => pollDeployment(id), 2000);
    }
  } catch (err) {
    setDeploymentStatus(err.message, "err");
  }
}

async function pollDeployment(id) {
  try {
    const data = await api(`/deployments/${id}`);
    renderDeployment(data);
    if (deploymentTerminal(data.deployment.status)) {
      stopDeploymentPoll();
      await loadDeploymentHistory();
      return;
    }
    state.deploymentTimer = setTimeout(() => pollDeployment(id), 2000);
  } catch (err) {
    stopDeploymentPoll();
    setDeploymentStatus(err.message, "err");
  }
}

async function loadDeploymentHistory() {
  if (!state.space) return;
  const projectId = $("#spec-project").value;
  const list = $("#deployment-history");
  list.replaceChildren();
  if (!projectId) return;
  try {
    const data = await api(`/spaces/${state.space.id}/projects/${projectId}/deployments`);
    const items = data.items || [];
    if (!items.length) {
      list.append(el("li", { class: "muted" }, "暂无部署记录"));
      return;
    }
    for (const dep of items) {
      list.append(el("li", {
        class: "deployment-history-item",
        onclick: () => openDeployment(dep.id),
        title: "查看部署详情",
      }, `revision ${dep.revision} · ${dep.status} · ${dep.image_digest.slice(0, 19)}… · ${fmtTime(dep.created_at)}`));
    }
  } catch (err) {
    list.append(el("li", { class: "error" }, err.message));
  }
}

async function deployCurrentPlan() {
  if (!state.plan) return;
  try {
    $("#deploy-plan").disabled = true;
    setDeploymentStatus("正在部署…", "info");
    const data = await api(`/plans/${state.plan.plan_hash}/deploy`, { method: "POST", body: {} });
    renderDeployment(data.deployment);
    await loadDeploymentHistory();
    if (!deploymentTerminal(data.deployment.status)) {
      stopDeploymentPoll();
      state.deploymentTimer = setTimeout(() => pollDeployment(data.deployment.id), 1500);
    }
    output({ deployment: data.deployment });
  } catch (err) {
    setDeploymentStatus(err.message, "err");
    $("#deploy-plan").disabled = false;
    output(err.message);
  }
}

async function rollbackCurrentDeployment() {
  if (!state.deployment) return;
  if (!window.confirm(`确认回滚 deployment ${state.deployment.id} 到上一成功 revision？`)) return;
  try {
    const data = await api(`/deployments/${state.deployment.id}/rollback`, {
      method: "POST",
      body: { apply: true },
    });
    renderDeployment(data.deployment);
    await loadDeploymentHistory();
    if (!deploymentTerminal(data.deployment.status)) {
      stopDeploymentPoll();
      state.deploymentTimer = setTimeout(() => pollDeployment(data.deployment.id), 1500);
    }
    output({ rollback: data.deployment, previous_revision: data.previous_revision });
  } catch (err) {
    setDeploymentStatus(err.message, "err");
    output(err.message);
  }
}

function toggleAuthFields() {
  const type = $("#target-auth-type").value;
  for (const node of document.querySelectorAll("[data-auth]")) {
    node.hidden = node.dataset.auth !== type;
  }
}

function bind() {
  $("#login-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    $("#login-error").textContent = "";
    try {
      await api("/auth/login", {
        method: "POST",
        body: { email: $("#login-email").value.trim(), password: $("#login-password").value },
      });
      $("#login-password").value = "";
      await loadMe();
    } catch (err) {
      $("#login-error").textContent = err.message;
    }
  });

  $("#logout").addEventListener("click", async () => {
    try {
      await api("/auth/logout", { method: "POST", body: {} });
    } finally {
      state.user = null;
      state.spaces = [];
      state.space = null;
      $("#app-panel").hidden = true;
      $("#login-panel").hidden = false;
      $("#who").textContent = "";
      $("#logout").hidden = true;
      output("");
    }
  });

  $("#space-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    try {
      const space = await api("/spaces", {
        method: "POST",
        body: { name: $("#space-name").value.trim(), type: "team" },
      });
      $("#space-name").value = "";
      await loadMe();
      await selectSpace(space);
    } catch (err) {
      output(err.message);
    }
  });

  $("#target-auth-type").addEventListener("change", toggleAuthFields);

  $("#target-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!state.space) {
      output("请先选择空间");
      return;
    }
    const type = $("#target-auth-type").value;
    const auth =
      type === "kubeconfig"
        ? { auth_type: "kubeconfig", kubeconfig: $("#target-kubeconfig").value }
        : {
            auth_type: "sa_token",
            api_server: $("#target-api-server").value.trim(),
            token: $("#target-token").value.trim(),
            ca_cert_pem: $("#target-ca").value.trim(),
          };
    try {
      const target = await api(`/spaces/${state.space.id}/targets`, {
        method: "POST",
        body: {
          name: $("#target-name").value.trim(),
          namespace: $("#target-namespace").value.trim(),
          ingress_class: $("#target-ingress").value.trim(),
          base_domain: $("#target-domain").value.trim(),
          auth,
        },
      });
      $("#target-token").value = "";
      $("#target-kubeconfig").value = "";
      $("#target-ca").value = "";
      output({ created: target });
      await loadTargets();
      await loadCredentials();
      await loadAudit();
    } catch (err) {
      output(err.message);
    }
  });

  toggleAuthFields();
  toggleProjectSource();

  $("#project-source").addEventListener("change", toggleProjectSource);

  $("#project-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!state.space) {
      output("请先选择空间");
      return;
    }
    const kind = $("#project-source").value;
    const source = projectSourcePayload(kind);
    try {
      const data = await api(`/spaces/${state.space.id}/projects`, {
        method: "POST",
        body: {
          name: $("#project-name").value.trim(),
          source_kind: kind,
          repo_ref: source.repo_ref,
          endpoint: source.endpoint || "",
          path: source.path || "",
          default_branch: $("#project-branch").value.trim(),
          dockerfile_path: $("#project-dockerfile").value.trim() || "Dockerfile",
          credential_id: $("#project-source-credential").value,
          registry_credential_id: $("#project-registry-credential").value,
          image_repository: $("#project-image-repo").value.trim(),
        },
      });
      output({ project: data.project, refs: data.refs, capabilities: data.capabilities });
      await loadProjects();
      await loadAudit();
    } catch (err) {
      output(err.message);
    }
  });

  $("#project-refresh-refs").addEventListener("click", async () => {
    const projectId = $("#build-project").value;
    if (!projectId || !state.space) {
      $("#project-refs").textContent = "请先创建并选择项目";
      return;
    }
    try {
      const data = await api(`/spaces/${state.space.id}/projects/${projectId}/refs`);
      $("#project-refs").textContent = "分支：" + (data.items || []).join(", ");
    } catch (err) {
      $("#project-refs").textContent = err.message;
    }
  });

  $("#build-form").addEventListener("submit", triggerBuild);

  $("#spec-project").addEventListener("change", loadSpecBuilds);
  $("#spec-generate").addEventListener("click", generateSpec);
  $("#spec-form").addEventListener("submit", saveSpec);
  $("#spec-confirm").addEventListener("click", confirmSpec);
  $("#deploy-plan").addEventListener("click", deployCurrentPlan);
  $("#deployment-rollback").addEventListener("click", rollbackCurrentDeployment);
  $("#deployment-refresh").addEventListener("click", () => {
    if (state.deployment) openDeployment(state.deployment.id);
    else loadDeploymentHistory();
  });

  $("#build-cancel").addEventListener("click", async () => {
    if (!state.build) return;
    try {
      const build = await api(`/builds/${state.build.id}/cancel`, { method: "POST", body: {} });
      setBuildStatus(`构建 ${build.id} · ${build.status}${build.cancel_requested ? "（已请求取消）" : ""}`);
    } catch (err) {
      setBuildStatus(err.message, true);
    }
  });

  // 分区导航：点击后同步高亮（不做路由，仅滚动定位）。
  for (const link of document.querySelectorAll(".nav-item, .mobile-nav a")) {
    link.addEventListener("click", () => {
      const href = link.getAttribute("href");
      for (const item of document.querySelectorAll(".nav-item, .mobile-nav a")) {
        item.classList.toggle("active", item.getAttribute("href") === href);
      }
    });
  }

  // 滚动时同步高亮当前分区。
  if ("IntersectionObserver" in window) {
    const links = [...document.querySelectorAll(".nav-item, .mobile-nav a")];
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const href = "#" + entry.target.id;
          for (const item of links) item.classList.toggle("active", item.getAttribute("href") === href);
        }
      },
      { rootMargin: "-90px 0px -65% 0px", threshold: 0 }
    );
    for (const section of document.querySelectorAll("main section[id]")) observer.observe(section);
  }
}

bind();
boot();
