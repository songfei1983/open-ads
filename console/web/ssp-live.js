import { readAPIResponse, associateLabels, hasLoadedVersion } from "./operation-feedback.js";

// SSP live console. Every value comes from the SSP management API through the
// console proxy (/api/ssp/*); the browser never sees the admin bearer token.
const API = "/api/ssp";
const app = document.querySelector("#app");

const pages = {
  overview: { description: "从媒体、网站到广告位，检查供给是否已发布。无填充时，先核对广告位和 DSP 连接。", label: "运营总览", icon: "⌂", title: "SSP 运营总览", eyebrow: "Overview" },
  publishers: { description: "先建立媒体方，再为它添加网站或应用。曝光结算后，可在应付账本查看媒体收入。", label: "Publisher", icon: "◉", title: "Publisher", eyebrow: "Publishers" },
  properties: { description: "把网站域名或应用标识关联到媒体方。网站域名应与 DSP 投放定向一致。", label: "Property", icon: "◈", title: "媒体资源", eyebrow: "Properties" },
  policies: { description: "决定谁能赢得竞价。第一价格拍卖按赢家的出价成交，低于底价的出价会被过滤。", label: "Auction Policy", icon: "⚖", title: "拍卖策略", eyebrow: "Auction policies" },
  placements: { description: "定义广告尺寸、底价和允许的来源。发布后可在测试页发送请求，比较不同条件下的结果。", label: "Placement", icon: "▦", title: "广告位", eyebrow: "Placements" },
  supply: { description: "管理服务端流量入口。接入方需要凭据，浏览器测试请使用广告位 ID。", label: "Supply 接入", icon: "⇥", title: "Supply 接入", eyebrow: "Supply endpoints" },
  "dsp-endpoints": { description: "设置竞价地址和响应时限。新增素材后同步白名单，确保 SSP 可以渲染获胜广告。", label: "DSP 连接", icon: "⇄", title: "DSP 连接", eyebrow: "DSP endpoints" },
  outbox: { description: "跟踪配置从提交到分发的进度。若发布成功但请求仍使用旧配置，请查看实例加载的版本。", label: "配置发布", icon: "↻", title: "配置发布", eyebrow: "Config outbox" },
  runtime: { description: "对比各实例的配置版本。实例加载最新快照后，新广告位和竞价规则才会生效。", label: "实例状态", icon: "◷", title: "实例与快照", eyebrow: "Runtime" },
};
const navOrder = Object.keys(pages);

const state = {
  publishers: [],
  properties: [],
  policies: [],
  placements: [],
  supply: [],
  dsp: [],
  pending: [],
  failed: [],
  instances: [],
  connected: false,
  loadedAt: "",
  error: "",
};

let currentPage = Object.hasOwn(pages, location.hash.slice(1)) ? location.hash.slice(1) : "overview";
let toastTimer = 0;
const toastState = { message: "" };

// -- primitives --------------------------------------------------------------

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function makeButton(label, className, action, ariaLabel) {
  const button = el("button", className, label);
  button.type = "button";
  if (ariaLabel) button.setAttribute("aria-label", ariaLabel);
  button.addEventListener("click", action);
  return button;
}

function paintToast() {
  const toast = document.querySelector("#console-toast");
  if (!toast) return;
  toast.textContent = toastState.message;
  toast.hidden = !toastState.message;
}

function showToast(message) {
  toastState.message = message;
  paintToast();
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    toastState.message = "";
    paintToast();
  }, 3600);
}

function short(value, size = 10) {
  if (!value) return "—";
  return value.length > size ? `${value.slice(0, size)}…` : value;
}

function fmtTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString("zh-CN", { hour12: false });
}

function statusPill(status) {
  const map = {
    active: ["active", "active"],
    published: ["published", "已发布"],
    paused: ["paused", "paused"],
    draft: ["draft", "draft"],
    pending: ["pending", "待发布"],
    failed: ["failed", "失败"],
    ready: ["complete", "ready"],
    stale: ["paused", "stale"],
  };
  const [className, label] = map[status] ?? ["draft", status || "—"];
  return el("span", `status-pill ${className}`, label);
}

async function apiFetch(path, options = {}) {
  let response;
  try {
    // Security: API is a fixed same-origin prefix; page names use an own-key allowlist.
    response = await fetch(`${API}${path}`, {
      cache: "no-store",
      credentials: "omit",
      ...options,
      headers: { "Content-Type": "application/json", ...(options.headers || {}) },
    });
  } catch {
    throw Object.assign(new Error("SSP 服务不可达（console 代理失败）"), { code: "ssp_unreachable" });
  }
  return readAPIResponse(response, "SSP");
}

function handleError(error) {
  showToast(error?.message || "调用失败");
  if (error?.status === 401 || error?.status === 503) {
    state.connected = false;
    state.error = error.message;
  }
  render();
}

// -- shell -------------------------------------------------------------------

function serviceLink(key, label) {
  const anchor = el("a", "", label);
  anchor.href = `./${key}.html`;
  if (key === "ssp") anchor.setAttribute("aria-current", "page");
  return anchor;
}

function renderShell() {
  app.replaceChildren();
  const shell = el("div", "shell");
  const sidebar = el("aside", "sidebar");
  sidebar.setAttribute("aria-label", "服务导航");

  const brand = el("a", "console-brand");
  brand.href = "./index.html";
  brand.innerHTML = '<span class="brand-mark" aria-hidden="true"><span></span><span></span><span></span></span><span>openads</span>';
  sidebar.append(brand);

  const serviceSelect = el("div", "service-select");
  serviceSelect.append(el("span", "service-glyph", "S"), el("span"), el("span", "chevron", "⌄"));
  serviceSelect.lastElementChild.previousElementSibling.append(el("strong", "", "SSP 供给平台"), el("small", "", "Live workspace"));
  sidebar.append(serviceSelect, el("div", "sidebar-label", "WORKSPACE"));

  const nav = el("nav", "nav-list");
  nav.setAttribute("aria-label", "SSP 工作区");
  for (const key of navOrder) {
    const anchor = el("a", "nav-link");
    anchor.href = `#${key}`;
    if (currentPage === key) anchor.setAttribute("aria-current", "page");
    anchor.append(el("span", "nav-icon", pages[key].icon), el("span", "", pages[key].label));
    nav.append(anchor);
  }
  const ledgerLink = el("a", "nav-link", "只读账务查询");
  ledgerLink.href = "./ledger.html?view=payable";
  nav.append(ledgerLink);
  sidebar.append(nav, el("div", "sidebar-spacer"), el("div", "sidebar-separator"));

  const switcher = el("div", "service-switch");
  switcher.append(serviceLink("ssp", "SSP"), serviceLink("dsp", "DSP"), serviceLink("dmp", "DMP"));
  sidebar.append(el("div", "sidebar-label", "SERVICE CONSOLES"), switcher, el("div", "sidebar-separator"));
  const meta = el("div", "side-meta");
  const mode = el("div");
  mode.append(document.createTextNode("运行模式 · "), el("b", "", "Live API"));
  meta.append(mode, el("div", "", "真实数据 · 仅经 SSP 管理 API"));
  sidebar.append(meta);

  const mainShell = el("div", "main-shell");
  const topbar = el("header", "topbar");
  const crumbs = el("div", "breadcrumbs");
  crumbs.append(el("span", "", "Open Ads"), el("span", "", "/"), el("strong", "", "SSP"));
  const topActions = el("div", "topbar-actions");
  const chip = el("span", "env-chip manifest-chip");
  chip.append(el("i"), document.createTextNode(state.connected
    ? `已发布 ${state.placements.filter((p) => p.published_version > 0).length} 个广告位 · 待发布 ${state.pending.length}`
    : state.error ? "SSP API · 未连接" : "SSP API · 加载中"));
  const env = el("span", "env-chip");
  env.append(el("i"), document.createTextNode("测试环境"));
  const user = el("div", "user-chip");
  user.append(el("span", "user-avatar", "S"), el("span", "", "Sandbox Operator"));
  topActions.append(chip, env, user);
  topbar.append(crumbs, topActions);

  const main = el("main");
  main.id = "main-content";
  main.tabIndex = -1;
  const toast = el("div", "toast");
  toast.id = "console-toast";
  toast.setAttribute("role", "status");
  toast.setAttribute("aria-live", "polite");
  toast.hidden = true;
  mainShell.append(topbar, main);
  shell.append(sidebar, mainShell, toast);
  app.append(shell);
  paintToast();
  return main;
}

function pageHeader(key, actionLabel, action) {
  const section = el("section", "page-header");
  const group = el("div");
  group.append(el("div", "eyebrow", `SSP / ${pages[key].eyebrow}`), el("h1", "", pages[key].title),
    el("p", "page-description", pages[key].description));
  section.append(group);
  const actions = el("div", "header-actions");
  if (action) {
    const create = makeButton(actionLabel, "button button-primary", action);
    create.disabled = !state.connected;
    actions.append(create);
  }
  actions.append(makeButton("↻ 刷新", "button", () => loadAll()));
  section.append(actions);
  return section;
}

function statCard(label, value, hint, symbol) {
  const card = el("article", "stat-card");
  const head = el("div");
  head.append(el("span", "", label), el("span", "stat-symbol", symbol));
  card.append(head, el("strong", "", String(value)), el("small", "", hint));
  return card;
}

function tableCard(title, description, columns, rows) {
  const card = el("section", "card table-card");
  const header = el("div", "card-header");
  const left = el("div");
  left.append(el("h2", "", title), el("p", "", description));
  header.append(left);
  card.append(header);
  const wrap = el("div", "table-wrap");
  const table = el("table");
  const thead = el("thead");
  const headRow = el("tr");
  for (const column of columns) headRow.append(el("th", "", column));
  thead.append(headRow);
  const tbody = el("tbody");
  if (!rows.length) {
    const row = el("tr");
    const cell = el("td", "", "暂无记录");
    cell.colSpan = columns.length;
    row.append(cell);
    tbody.append(row);
  }
  for (const row of rows) {
    const tr = el("tr");
    for (const cell of row) tr.append(cell);
    tbody.append(tr);
  }
  table.append(thead, tbody);
  wrap.append(table);
  card.append(wrap);
  return card;
}

function cell(text) { return el("td", "", text); }
function nodeCell(...nodes) {
  const td = el("td");
  for (const node of nodes) if (node) td.append(node);
  return td;
}

function note(title, text, symbol = "ⓘ") {
  const box = el("div", "callout");
  box.append(el("strong", "", `${symbol} ${title}`), el("span", "", text));
  return box;
}

function nameOf(list, id) {
  const item = list.find((candidate) => candidate.id === id);
  return item ? item.name : short(id);
}

// -- dialogs -----------------------------------------------------------------

function openDialog(title, description, content) {
  document.querySelectorAll("dialog:not([open])").forEach((closed) => closed.remove());
  const dialog = document.createElement("dialog");
  dialog.setAttribute("aria-labelledby", "modal-title");
  const heading = el("h2", "", title);
  heading.id = "modal-title";
  const left = el("div");
  left.append(heading, el("p", "", description));
  const close = makeButton("×", "dialog-close", () => dialog.close(), "关闭对话框");
  const head = el("div", "dialog-head");
  head.append(left, close);
  dialog.append(head, content);
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  dialog.addEventListener("click", (event) => { if (event.target === dialog) dialog.close(); });
  associateLabels(dialog);
  document.body.append(dialog);
  dialog.showModal();
  close.focus();
  return dialog;
}

function field(labelText, input) {
  const wrapper = el("div", "form-field");
  wrapper.append(el("label", "", labelText), input);
  return wrapper;
}

function textInput(name, value = "", placeholder = "") {
  const input = el("input");
  input.name = name;
  input.value = value ?? "";
  if (placeholder) input.placeholder = placeholder;
  return input;
}

function passwordInput(name, placeholder = "") {
  const input = textInput(name, "", placeholder);
  input.type = "password";
  input.autocomplete = "new-password";
  return input;
}

function numberInput(name, value = "") {
  const input = el("input");
  input.name = name;
  input.type = "number";
  input.value = value ?? "";
  return input;
}

function selectInput(name, options, value) {
  const select = el("select");
  select.name = name;
  for (const [optionValue, label] of options) {
    const option = el("option", "", label);
    option.value = optionValue;
    select.append(option);
  }
  select.value = value ?? options[0]?.[0] ?? "";
  return select;
}

function formError() {
  const error = el("p", "form-error");
  error.setAttribute("role", "alert");
  error.hidden = true;
  return error;
}

function showFormError(node, message) {
  node.textContent = message;
  node.hidden = false;
}

function statusOptions() {
  return [["active", "active"], ["paused", "paused"], ["draft", "draft"]];
}

// -- API ---------------------------------------------------------------------

async function loadAll() {
  try {
    const [publishers, properties, policies, placements, supply, dsp, pending, failed, instances] = await Promise.all([
      apiFetch("/admin/v1/publishers"),
      apiFetch("/admin/v1/properties"),
      apiFetch("/admin/v1/auction-policies"),
      apiFetch("/admin/v1/placements"),
      apiFetch("/admin/v1/supply-endpoints"),
      apiFetch("/admin/v1/dsp-endpoints"),
      apiFetch("/admin/v1/config-outbox?status=pending"),
      apiFetch("/admin/v1/config-outbox?status=failed"),
      apiFetch("/admin/v1/runtime/instances"),
    ]);
    Object.assign(state, {
      publishers: publishers || [], properties: properties || [], policies: policies || [],
      placements: placements || [], supply: supply || [], dsp: dsp || [],
      pending: pending || [], failed: failed || [], instances: instances || [],
      connected: true, error: "", loadedAt: new Date().toISOString(),
    });
  } catch (error) {
    state.connected = false;
    state.error = error.message;
    showToast(error.message);
  }
  render();
}

function publish(resource, item) {
  const content = el("div");
  content.append(note("发布版本", `确认将 ${item.name || resource} 的草稿 v${item.version} 提交发布。创建或保存草稿不会自动生效。`));
  const error = formError();
  const actions = el("div", "dialog-actions");
  const submit = makeButton(`确认发布 v${item.version}`, "button button-primary", async () => {
    if (submit.disabled) return;
    submit.disabled = true;
    submit.textContent = "提交中…";
    try {
      const result = await apiFetch(`/admin/v1/${resource}/${item.id}:publish`, {
        method: "POST", body: JSON.stringify({ version: item.version, reason: "console" }),
      });
      dialog.close();
      showToast("发布已提交，正在核对实例加载版本…");
      await waitForPublish(resource, item.id, item.version, result.config_version);
    } catch (failure) {
      submit.disabled = false;
      submit.textContent = `确认发布 v${item.version}`;
      showFormError(error, failure.message);
    }
  });
  actions.append(makeButton("取消", "button", () => dialog.close()), submit);
  content.append(error, actions);
  const dialog = openDialog("发布配置", "发布入队后仍需核对实例加载结果；发生版本冲突时关闭窗口并刷新后重试。", content);
}

async function waitForPublish(resource, id, version, configVersion) {
  let loadedCount = 0;
  for (let attempt = 0; attempt < 15; attempt += 1) {
    await new Promise((resolve) => window.setTimeout(resolve, 400));
    try {
      const items = await apiFetch(`/admin/v1/${resource}`);
      const latest = (items || []).find((candidate) => candidate.id === id);
      const instances = await apiFetch("/admin/v1/runtime/instances");
      const loaded = (instances || []).filter((instance) => hasLoadedVersion(instance, configVersion));
      if (latest && latest.published_version >= version && loaded.length > 0) {
        loadedCount = loaded.length;
        break;
      }
    } catch { break; }
  }
  await loadAll();
  showToast(!state.connected ? "发布已提交，但刷新失败；请恢复连接后核对状态" : loadedCount
    ? `草稿 v${version} 发布已确认 · 已观测 ${loadedCount} 个实例加载至本次版本`
    : "发布已提交，实例同步尚未确认；请查看配置发布与实例状态，勿重复发布");
}

function renderOverview(main) {
  main.append(pageHeader("overview"));
  main.append(note("配置边界", "热路径只读取已发布快照；草稿修改不会进入竞价。所有页面数据来自 SSP 管理 API。"));
  const ready = state.instances.filter((instance) => instance.ready && !instance.stale).length;
  const stats = el("section", "stats-grid");
  stats.append(
    statCard("Publisher", state.publishers.length, "已登记供给方", "◉"),
    statCard("Placement", state.placements.length, `${state.placements.filter((p) => p.published_version > 0).length} 已发布`, "▦"),
    statCard("DSP 连接", state.dsp.length, `${state.dsp.filter((d) => d.status === "active").length} active`, "⇄"),
    statCard("实例", state.instances.length, `${ready} ready · ${state.pending.length} 待发布`, "◷"),
  );
  main.append(stats);
  main.append(tableCard("待发布配置", "outbox 事件在 Valkey manifest 写入成功后才标记完成",
    ["事件", "资源", "版本", "创建时间", "状态"],
    [...state.pending, ...state.failed].slice(0, 8).map((event) => [
      nodeCell(el("code", "", short(event.event_id, 12))),
      cell(`${event.aggregate_type} · ${short(event.aggregate_id, 10)}`),
      cell(`v${event.aggregate_version}`),
      cell(fmtTime(event.created_at)),
      nodeCell(statusPill(event.failed_attempts >= 5 ? "failed" : "pending")),
    ])));
  main.append(tableCard("实例同步", "超过 10 秒未同步的实例会从 readyz 摘除",
    ["实例", "已加载", "观测到", "状态", "心跳"],
    state.instances.map((instance) => [
      nodeCell(el("code", "", short(instance.instance_id, 14))),
      cell(instance.manifest_version ? `v${instance.manifest_version}` : "—"),
      cell(instance.observed_version ? `v${instance.observed_version}` : "—"),
      nodeCell(statusPill(instance.ready && !instance.stale ? "ready" : "stale")),
      cell(instance.heartbeat_unix ? fmtTime(new Date(instance.heartbeat_unix * 1000)) : "—"),
    ])));
}

// -- resource pages ----------------------------------------------------------

function versionCell(item) {
  const published = item.published_version > 0 ? `v${item.published_version}` : "未发布";
  return nodeCell(
    el("code", "", published),
    el("span", "cell-sub", ` · draft v${item.version}`),
    item.published_version === item.version ? el("span", "status-pill published", "已同步") : null,
  );
}

function actionCell(resource, item, extra) {
  const actions = el("div", "row-actions");
  actions.append(makeButton("编辑", "button button-small", () => openResourceDialog(resource, item)));
  if (extra) actions.append(extra);
  const publishButton = makeButton(
    item.published_version === item.version ? "已发布" : "发布",
    "button button-small button-primary",
    () => publish(resource, item),
  );
  publishButton.disabled = item.published_version === item.version;
  actions.append(publishButton);
  if (resource === "placements") {
    const link = el("a", "button button-small", "测试投放");
    const query = new URLSearchParams({ placement: item.id, width: item.width, height: item.height });
    const origins = Array.isArray(item.allowed_origins) ? item.allowed_origins : [];
    const property = state.properties.find(property => property.id === item.property_id);
    // The backend sorts the allowlist; its first entry is not necessarily the site's Origin.
    const origin = origins.find(origin => {
      try { return property?.type === "site" && new URL(origin).hostname === property.external_id; }
      catch { return false; }
    }) || origins[0];
    if (origin) query.set("origin", origin);
    const portal = new URLSearchParams(location.search).get("portal") === "react" ? "./ui/test" : "./index.html";
    link.href = `${portal}?${query}`;
    link.setAttribute("aria-label", `测试投放 ${item.name}`);
    actions.append(link);
    if (property?.type === "site" && item.status === "active" && item.published_version === item.version) {
      actions.append(makeButton("获取 Tag", "button button-small", () => openTag(item), `获取 Tag ${item.name}`));
    }
  }
  return nodeCell(actions);
}

function openTag(item) {
  const content = el("div", "tag-code");
  const base = textInput("origin", "http://127.0.0.1:8080");
  const code = el("textarea");
  code.readOnly = true;
  code.rows = 7;
  const status = el("p");
  status.setAttribute("role", "status");
  const copy = makeButton("复制代码", "button button-primary", async () => {
    try {
      await navigator.clipboard.writeText(code.value);
      status.textContent = "代码已复制";
    } catch {
      code.select();
      status.textContent = "请手动复制选中的代码";
    }
  });
  function update() {
    code.value = "";
    copy.disabled = true;
    status.textContent = "请输入 HTTPS 来源或本机开发地址。";
    let url;
    try { url = new URL(base.value); } catch { return; }
    if (url.origin !== base.value || !(url.protocol === "https:" ||
        (url.protocol === "http:" && ["127.0.0.1", "localhost"].includes(url.hostname)))) return;
    const { id, width, height } = item;
    if (!/^[0-9a-f]{32}$/.test(id) || ![width, height].every(n => Number.isInteger(n) && n > 0 && n <= 10000)) return;
    code.value = `<div data-openads-placement="${id}" data-width="${width}" data-height="${height}" style="width:${width}px;max-width:100%;aspect-ratio:${width}/${height}"></div>
<script type="module" src="${url.origin}/sdk/v1/openads-tag.js"></script>`;
    copy.disabled = false;
    status.textContent = "同一页面只需加载一次脚本。此代码使用匿名请求。";
  }
  base.addEventListener("input", update);
  update();
  content.append(field("SSP 来源", base), field("网页嵌入代码", code), status, copy);
  openDialog("获取广告 Tag", "将代码放到媒体页面的广告位置。请先确认页面来源已获允许，网站域名符合投放定向。", content);
}

function renderResourcePage(main, resource) {
  const definitions = {
    publishers: {
      title: "Publisher", create: "新建 Publisher",
      description: "供给方是 tenant 内的资源所有者；暂停后其下广告位不再参与竞价。",
      columns: ["Publisher", "ID", "状态", "版本", "操作"],
      rows: () => state.publishers.map((item) => [
        nodeCell(el("strong", "", item.name)), nodeCell(el("code", "", short(item.id, 14))),
        nodeCell(statusPill(item.status)), versionCell(item), actionCell("publishers", item),
      ]),
    },
    properties: {
      title: "媒体资源", create: "新建 Property",
      description: "Property 绑定 Publisher 与外部 site/app 标识；Supply 入口据此校验供给身份。",
      columns: ["Property", "Publisher", "类型", "外部 ID", "状态", "版本", "操作"],
      rows: () => state.properties.map((item) => [
        nodeCell(el("strong", "", item.name)), cell(nameOf(state.publishers, item.publisher_id)),
        cell(item.type), nodeCell(el("code", "", item.external_id)), nodeCell(statusPill(item.status)),
        versionCell(item), actionCell("properties", item),
      ]),
    },
    policies: {
      title: "拍卖策略", create: "新建策略",
      description: "首期仅支持 at=1、dsp_priority_then_ssp_hash、strict floor 与 exact-match 币种。",
      columns: ["策略", "at", "Tie breaker", "状态", "版本", "操作"],
      rows: () => state.policies.map((item) => [
        nodeCell(el("strong", "", item.name)), cell(String(item.at)), nodeCell(el("code", "", item.tie_breaker)),
        nodeCell(statusPill(item.status)), versionCell(item), actionCell("auction-policies", item),
      ]),
    },
    placements: {
      title: "广告位", create: "新建 Placement",
      description: "尺寸、floor、币种与策略在发布时编译进热路径快照。",
      columns: ["Placement", "Property", "尺寸", "Floor", "策略", "状态", "版本", "操作"],
      rows: () => state.placements.map((item) => [
        nodeCell(el("strong", "", item.name)), cell(nameOf(state.properties, item.property_id)),
        cell(`${item.width} × ${item.height}`),
        nodeCell(el("code", "", `${(item.floor_cpm_micros / 1_000_000).toFixed(2)} ${item.currency}`)),
        cell(nameOf(state.policies, item.auction_policy_id)), nodeCell(statusPill(item.status)),
        versionCell(item), actionCell("placements", item),
      ]),
    },
    supply: {
      title: "Supply 接入", create: "新建 Supply endpoint",
      description: "Supply 凭据只在创建/轮换时写入；界面永不回显已保存的 secret。",
      columns: ["Endpoint", "Property", "协议", "凭据", "限流", "状态", "版本", "操作"],
      rows: () => state.supply.map((item) => [
        nodeCell(el("strong", "", item.name)), cell(nameOf(state.properties, item.property_id)),
        cell(item.protocol_version), nodeCell(statusPill(item.credential_configured ? "active" : "draft")),
        cell(item.rate_limit_per_second ? `${item.rate_limit_per_second}/s` : "不限"),
        nodeCell(statusPill(item.status)), versionCell(item), actionCell("supply-endpoints", item),
      ]),
    },
    "dsp-endpoints": {
      title: "DSP 连接", create: "新建 DSP endpoint",
      description: "回调 host 白名单用于 SSRF 防护；priority 只在同价时参与 tie-break。",
      columns: ["DSP", "Bid host", "Priority", "超时", "回调白名单", "状态", "版本", "操作"],
      rows: () => state.dsp.map((item) => [
        nodeCell(el("strong", "", item.name)), nodeCell(el("code", "", hostOf(item.bid_url))),
        cell(String(item.priority)), cell(`${item.timeout_ms} ms`),
        nodeCell(el("code", "", (item.callback_hosts || []).join(", "))), nodeCell(statusPill(item.status)),
        versionCell(item), actionCell("dsp-endpoints", item, makeButton("白名单", "button button-small", () => openWhitelist(item))),
      ]),
    },
  };
  const definition = definitions[resource];
  main.append(pageHeader(resource, definition.create, () => openResourceDialog(resource === "policies" ? "auction-policies" : resource, null)));
  main.append(note(definition.title, definition.description));
  main.append(tableCard(definition.title, `${definition.rows().length} 条记录`, definition.columns, definition.rows()));
}

function hostOf(value) {
  try { return new URL(value).host; } catch { return value || "—"; }
}

function originsText(origins) { return (origins || []).join(", "); }

function parseOrigins(value) {
  return String(value || "").split(",").map((item) => item.trim()).filter(Boolean);
}

function openResourceDialog(resource, existing) {
  const form = el("form", "dialog-form");
  const grid = el("div", "form-grid");
  const error = formError();
  let payloadBuilder;
  let title = existing ? "编辑" : "新建";
  let description = "保存后仍是 draft；点击发布并通过校验后才进入热路径。";

  if (resource === "publishers") {
    const name = textInput("name", existing?.name ?? "");
    const status = selectInput("status", statusOptions(), existing?.status ?? "active");
    grid.append(field("名称", name), field("状态", status));
    payloadBuilder = () => ({ name: name.value.trim(), status: status.value });
  } else if (resource === "properties") {
    const publisher = selectInput("publisher_id", state.publishers.map((item) => [item.id, item.name]), existing?.publisher_id ?? state.publishers[0]?.id);
    const name = textInput("name", existing?.name ?? "");
    const type = selectInput("type", [["site", "site"], ["app", "app"]], existing?.type ?? "site");
    const external = textInput("external_id", existing?.external_id ?? "", "publisher.test");
    const status = selectInput("status", statusOptions(), existing?.status ?? "active");
    grid.append(field("Publisher", publisher), field("名称", name), field("类型", type),
      field("外部 ID / 域名", external), field("状态", status));
    payloadBuilder = () => ({ publisher_id: publisher.value, name: name.value.trim(), type: type.value,
      external_id: external.value.trim(), status: status.value });
  } else if (resource === "auction-policies") {
    const name = textInput("name", existing?.name ?? "");
    grid.append(field("名称", name));
    grid.append(field("at", (() => { const input = numberInput("at", "1"); input.disabled = true; return input; })()));
    grid.append(field("Tie breaker", el("span", "mono", "dsp_priority_then_ssp_hash")));
    grid.append(field("Floor enforcement", el("span", "mono", "strict")));
    grid.append(field("Currency policy", el("span", "mono", "exact_match")));
    payloadBuilder = () => ({ name: name.value.trim(), at: 1, tie_breaker: "dsp_priority_then_ssp_hash",
      floor_enforcement: "strict", currency_policy: "exact_match" });
  } else if (resource === "placements") {
    const property = selectInput("property_id", state.properties.map((item) => [item.id, item.name]), existing?.property_id ?? state.properties[0]?.id);
    const policy = selectInput("auction_policy_id", state.policies.map((item) => [item.id, item.name]), existing?.auction_policy_id ?? state.policies[0]?.id);
    const name = textInput("name", existing?.name ?? "");
    const width = numberInput("width", existing?.width ?? 728);
    const height = numberInput("height", existing?.height ?? 90);
    const floor = numberInput("floor", existing ? (existing.floor_cpm_micros / 1_000_000).toFixed(2) : "1.20");
    floor.step = "0.01";
    const currency = textInput("currency", existing?.currency ?? "USD");
    const privacy = selectInput("privacy_policy", [["consent_required", "consent_required"], ["no_identity", "no_identity"]], existing?.privacy_policy ?? "consent_required");
    const origins = textInput("allowed_origins", originsText(existing?.allowed_origins), "https://publisher.test");
    const status = selectInput("status", statusOptions(), existing?.status ?? "active");
    grid.append(field("Property", property), field("Auction policy", policy), field("名称", name),
      field("宽", width), field("高", height), field("Floor CPM (USD)", floor), field("币种", currency),
      field("隐私策略", privacy), field("允许的页面 Origin（逗号分隔）", origins), field("状态", status));
    payloadBuilder = () => ({ property_id: property.value, auction_policy_id: policy.value,
      name: name.value.trim(), media_type: "banner", width: Number(width.value), height: Number(height.value),
      floor_cpm_micros: Math.round(Number(floor.value) * 1_000_000), currency: currency.value.trim().toUpperCase(),
      privacy_policy: privacy.value, allowed_origins: parseOrigins(origins.value), status: status.value });
  } else if (resource === "supply-endpoints") {
    const property = selectInput("property_id", state.properties.map((item) => [item.id, item.name]), existing?.property_id ?? state.properties[0]?.id);
    const name = textInput("name", existing?.name ?? "");
    const credential = passwordInput("credential", existing ? "留空保持不变" : "至少 24 个字符");
    const origins = textInput("allowed_origins", originsText(existing?.allowed_origins), "https://publisher.test");
    const rate = numberInput("rate_limit_per_second", existing?.rate_limit_per_second ?? 100);
    const status = selectInput("status", statusOptions(), existing?.status ?? "active");
    grid.append(field("Property", property), field("名称", name),
      field(existing ? "轮换 Supply 凭据（可选）" : "Supply 凭据", credential),
      field("允许的页面 Origin（逗号分隔）", origins), field("每秒限流（0 为不限）", rate), field("状态", status));
    payloadBuilder = () => {
      const payload = { property_id: property.value, name: name.value.trim(), protocol_version: "openrtb2.6",
        allowed_origins: parseOrigins(origins.value), rate_limit_per_second: Number(rate.value), status: status.value };
      if (credential.value.trim()) payload.credential = credential.value.trim();
      return payload;
    };
  } else if (resource === "dsp-endpoints") {
    const name = textInput("name", existing?.name ?? "");
    const bidURL = textInput("bid_url", existing?.bid_url ?? "", "https://dsp.test/openrtb2/bid");
    const hosts = textInput("callback_hosts", (existing?.callback_hosts || []).join(", "), "dsp.test");
    const priority = numberInput("priority", existing?.priority ?? 10);
    const timeout = numberInput("timeout_ms", existing?.timeout_ms ?? 50);
    const status = selectInput("status", statusOptions(), existing?.status ?? "active");
    grid.append(field("名称", name), field("Bid URL", bidURL), field("回调 host 白名单（逗号分隔）", hosts),
      field("Priority", priority), field("Timeout (ms)", timeout), field("状态", status));
    payloadBuilder = () => ({ name: name.value.trim(), bid_url: bidURL.value.trim(), openrtb_profile: "openrtb2.6",
      callback_hosts: parseOrigins(hosts.value), priority: Number(priority.value), timeout_ms: Number(timeout.value), status: status.value });
  }

  const actions = el("div", "dialog-actions");
  actions.append(makeButton("取消", "button", () => dialog.close()));
  const submit = makeButton(existing ? "保存新版本" : "创建", "button button-primary", () => {});
  submit.type = "submit";
  actions.append(submit);
  form.append(grid, error, actions);
  const dialog = openDialog(`${title} ${pages[resource]?.label ?? ""}`, description, form);

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true;
    try {
      const payload = payloadBuilder();
      if (existing) {
        payload.version = existing.version;
        await apiFetch(`/admin/v1/${resource}/${existing.id}`, { method: "PUT", body: JSON.stringify(payload) });
        showToast(`${pages[resource]?.label ?? resource} 已保存为 draft v${existing.version + 1}`);
      } else {
        await apiFetch(`/admin/v1/${resource}`, { method: "POST", body: JSON.stringify(payload) });
        showToast(`${pages[resource]?.label ?? resource} 已创建为 draft`);
      }
      dialog.close();
      await loadAll();
    } catch (failure) {
      submit.disabled = false;
      showFormError(error, failure.message);
    }
  });
}

async function openWhitelist(endpoint) {
  const content = el("div");
  const error = formError();
  content.append(error);
  const dialog = openDialog("DSP Creative 白名单", "只读视图：白名单唯一写入路径是 DSP → SSP 内部同步 API。", content);
  try {
    const result = await apiFetch(`/admin/v1/dsp-endpoints/${endpoint.id}/creative-whitelist`);
    const rows = (result.whitelist || []).map((entry) => [
      nodeCell(el("code", "", short(entry.creative_id, 12))),
      nodeCell(el("code", "", short(entry.asset_ref, 22))),
      cell(`${entry.width_px} × ${entry.height_px}`),
      cell(entry.mime_type),
      cell(entry.landing_url_host),
      nodeCell(statusPill(entry.status)),
      cell(`v${entry.version}`),
    ]);
    content.append(tableCard("Creative 白名单", `${rows.length} 条记录`,
      ["Creative", "Asset", "尺寸", "MIME", "Landing host", "状态", "版本"], rows));
  } catch (err) {
    showFormError(error, err.message);
  }
  return dialog;
}

// -- outbox / runtime --------------------------------------------------------

function renderOutbox(main) {
  main.append(pageHeader("outbox"));
  main.append(note("发布语义", "outbox 事件只有在 Valkey snapshot 与 manifest 都持久成功后才标记 published；失败达到 5 次后需人工重试。"));
  const rows = [...state.pending, ...state.failed].map((event) => [
    nodeCell(el("code", "", short(event.event_id, 14))),
    cell(`${event.aggregate_type} · ${short(event.aggregate_id, 10)}`),
    cell(`v${event.aggregate_version}`),
    cell(fmtTime(event.created_at)),
    cell(event.failed_attempts ? `${event.failed_attempts} 次` : "—"),
    nodeCell(statusPill(event.failed_attempts >= 5 ? "failed" : "pending")),
    nodeCell(makeButton("重试", "button button-small", () => retryOutbox(event)), el("span", "cell-sub", event.last_error_sanitized || "")),
  ]);
  main.append(tableCard("配置事件", "pending + failed", ["事件", "资源", "版本", "创建时间", "失败", "状态", "操作"], rows));
}

async function retryOutbox(event) {
  try {
    await apiFetch(`/admin/v1/config-outbox/${event.event_id}:retry`, { method: "POST", body: JSON.stringify({}) });
    showToast(`事件 ${short(event.event_id, 8)} 已重试`);
    await loadAll();
  } catch (error) {
    handleError(error);
  }
}

function renderRuntime(main) {
  main.append(pageHeader("runtime"));
  main.append(note("扇出观察", "实例每 1 秒读取 manifest；落后超过 10 秒会从 readyz 摘除并持续追赶。"));
  main.append(tableCard("实例", `${state.instances.length} 个实例`,
    ["实例", "manifest", "observed", "ready", "心跳", "陈旧"],
    state.instances.map((instance) => [
      nodeCell(el("code", "", short(instance.instance_id, 16))),
      cell(instance.manifest_version ? `v${instance.manifest_version}` : "—"),
      cell(instance.observed_version ? `v${instance.observed_version}` : "—"),
      nodeCell(statusPill(instance.ready ? "ready" : "stale")),
      cell(instance.heartbeat_unix ? fmtTime(new Date(instance.heartbeat_unix * 1000)) : "—"),
      cell(instance.stale ? "是" : "否"),
    ])));
}

// -- render ------------------------------------------------------------------

function render() {
  const main = renderShell();
  if (!state.connected && state.error) {
    main.append(pageHeader(currentPage));
    main.append(note("SSP API 不可用", state.error, "⚠"));
    return;
  }
  switch (currentPage) {
    case "overview":
      renderOverview(main);
      break;
    case "outbox":
      renderOutbox(main);
      break;
    case "runtime":
      renderRuntime(main);
      break;
    default:
      renderResourcePage(main, currentPage);
  }
}

window.addEventListener("hashchange", () => {
  currentPage = Object.hasOwn(pages, location.hash.slice(1)) ? location.hash.slice(1) : "overview";
  render();
});

render();
loadAll();
