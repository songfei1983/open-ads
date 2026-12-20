import { readAPIResponse, formatMicrosExact } from "./operation-feedback.js";

const views = {
  payable: { description: "从媒体一侧查看有效曝光的应付金额。确认入账后，可在计费 Outbox 查看通知进度。", title: "SSP 应付账本", service: "ssp", path: "publisher-payable" },
  outbox: { description: "查看 SSP 向 DSP 发送计费通知的进度。若消耗尚未入账，先检查送达状态和重试次数。", title: "SSP 计费 Outbox", service: "ssp", path: "billable-outbox" },
  spend: { description: "从广告主一侧核对曝光扣费。可结合 SSP 应付账本和计费通知排查金额差异。", title: "DSP 消耗账本", service: "dsp", path: "spend-ledger" },
};
const requested = new URLSearchParams(location.search).get("view");
const key = Object.hasOwn(views, requested) ? requested : "payable";
const view = views[key];
const app = document.querySelector("#app");
let rows = [];
let loading = false;
let failure = "";
function el(tag, text) { const n = document.createElement(tag); if (text !== undefined) n.textContent = text; return n; }
function link(text, href) { const a = el("a", text); a.href = href; return a; }
const main = el("main"); main.id = "main-content"; main.className = "ledger-view";
const nav = el("nav"); nav.className = "ledger-nav"; nav.setAttribute("aria-label", "账务与服务导航");
for (const [name, item] of Object.entries(views)) {
  const a = link(item.title, `./ledger.html?view=${name}`);
  if (name === key) a.setAttribute("aria-current", "page");
  nav.append(a);
}
nav.append(link("投放效果", "./performance.html"), link("SSP 配置", "./ssp.html"), link("DSP 配置", "./dsp.html"), link("测试投放", "./index.html"));
const title = el("h1", view.title); document.title = `${view.title} · Open Ads`;
const notice = el("p", "只读查询。数据来自所选服务的真实账务 API，默认显示最近50条；当前结果筛选及记录数不代表全量对账。管理与财务令牌均保留在Console服务端。");
const controls = el("div"); controls.className = "ledger-controls";
const limitLabel = el("label", "记录条数"); const limit = el("select"); limit.id = "ledger-limit"; limitLabel.htmlFor = limit.id;
for (const value of [25, 50, 100, 200]) { const option = el("option", String(value)); option.value = String(value); limit.append(option); }
limit.value = "50"; limitLabel.append(limit);
const searchLabel = el("label", "当前结果中的事件引用"); const search = el("input"); search.id = "ledger-search"; searchLabel.htmlFor = search.id; search.placeholder = "输入事件引用筛选"; search.autocomplete = "off"; searchLabel.append(search);
const refresh = el("button", "刷新记录"); refresh.type = "button"; refresh.className = "button button-primary";
controls.append(limitLabel, searchLabel, refresh);
const status = el("p"); status.setAttribute("role", "status");
const error = el("p"); error.className = "ledger-error"; error.setAttribute("role", "alert"); error.hidden = true;
const container = el("div"); container.className = "ledger-table";
main.append(nav, title, el("p", view.description), notice, controls, status, error, container); app.append(main);

function render() {
  refresh.disabled = limit.disabled = loading;
  error.hidden = !failure; error.textContent = failure;
  container.replaceChildren();
  if (loading) { status.textContent = "正在读取真实账务记录…"; return; }
  if (failure) { status.textContent = "查询未完成；未使用演示记录或旧数据替代"; return; }
  const needle = search.value.trim().toLowerCase();
  const visible = rows.filter(row => String(row.source_event_id || row.source_event_key || "").toLowerCase().includes(needle));
  status.textContent = `已读取 ${rows.length} 条记录，当前筛选 ${visible.length} 条。`;
  if (!visible.length) { container.append(el("p", "当前结果没有匹配记录。模拟投放不会产生账务；新曝光还需等待Outbox投递完成。")); return; }
  const table = el("table"); table.setAttribute("aria-label", view.title);
  const head = el("thead"); const header = el("tr");
  const names = key === "outbox" ? ["事件引用", "金额（微单位）", "币种", "状态", "尝试次数"] : ["事件引用", "金额（微单位）", "币种", "分录类型", "记录时间"];
  for (const name of names) header.append(el("th", name));
  head.append(header); table.append(head);
  const body = el("tbody");
  for (const row of visible) {
    const tr = el("tr"); const reference = el("td"); reference.append(el("code", String(row.source_event_id || row.source_event_key || "—"))); tr.append(reference);
    const values = key === "outbox" ? [formatMicrosExact(row.amount_micros), row.currency, row.status, row.attempt_count] : [formatMicrosExact(row.amount_micros), row.currency, row.entry_type, row.recorded_at];
    for (const value of values) tr.append(el("td", String(value ?? "—")));
    body.append(tr);
  }
  table.append(body); container.append(table);
}
async function load() {
  if (loading) return;
  rows = []; failure = ""; loading = true; render();
  try {
    const response = await fetch(`/api/${view.service}/admin/v1/${view.path}?limit=${limit.value}`, { credentials: "omit", cache: "no-store" });
    const data = await readAPIResponse(response, view.service.toUpperCase());
    if (!Array.isArray(data) || data.some(row => !row || typeof row !== "object" || Array.isArray(row))) throw new Error("账务记录格式无效，请联系维护者核查");
    rows = data;
  } catch (e) { failure = e instanceof TypeError ? "服务不可达，请检查Console与后端连接后重试" : e.message; }
  finally { loading = false; render(); }
}
refresh.addEventListener("click", load); limit.addEventListener("change", load); search.addEventListener("input", render);
load();
