const scope = document.querySelector("#scope");
const report = document.querySelector("#report");
const stamp = document.querySelector("#stamp");
const reload = document.querySelector("#reload");
const groups = new Map();
const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 6 });
function element(tag, value) {
  const node = document.createElement(tag);
  if (value !== undefined) node.textContent = value;
  return node;
}

function render() {
  const rows = groups.get(scope.value);
  const delivery = rows.filter(row => row.kind === "delivery");
  const cohorts = rows.filter(row => row.kind !== "delivery");
  document.querySelector("#cohort h2").textContent = rows[0].kind === "example"
    ? "demo · 90 天贡献 LTV（合成订单，独立于投放账本）" : "90 天贡献 LTV";
  const sum = (key, source = delivery) => source.reduce((n, row) => n + row[key], 0);
  const ratio = (n, d, suffix = "") => d > 0 ? number.format(n / d) + suffix : "—";
  const money = n => number.format(n / 1e6);
  const cost = sum("spend_micros");
  const revenue = sum("net_revenue_micros");
  const clicks = sum("clicks");
  const impressions = sum("impressions");
  const metrics = document.querySelector("#metrics");
  const days = document.querySelector("#days");
  const quality = document.querySelector("#quality");
  metrics.replaceChildren();
  days.replaceChildren();
  quality.replaceChildren();
  metrics.hidden = !delivery.length;
  document.querySelector(".panels").hidden = !delivery.length;
  for (const [label, value] of [
    ["广告消耗", money(cost)], ["曝光", number.format(impressions)], ["点击", number.format(clicks)],
    ["CTR", ratio(100 * clicks, impressions, "%")], ["归因净收入", money(revenue)],
    ["ROAS", ratio(revenue, cost, " ×")],
  ]) {
    const card = element("article", label);
    card.append(element("strong", value));
    metrics.append(card);
  }
  const max = delivery.reduce((v, r) => Math.max(v, r.impressions), 1);
  for (const row of delivery.sort((a, b) => b.day.localeCompare(a.day))) {
    const line = element("div");
    line.className = "day";
    const bar = element("progress");
    bar.max = max;
    bar.value = row.impressions;
    bar.setAttribute("aria-label", row.day + " 曝光");
    line.append(element("time", row.day), bar, element("span", number.format(row.impressions)));
    days.append(line);
  }
  for (const [label, value] of [
    ["购买订单", sum("purchases")], ["观察满 7 天的点击", sum("mature")],
    ["成熟 CVR", ratio(100 * sum("converted"), sum("mature"), "%")],
    ["千次曝光成本 eCPM", ratio(cost, 1000 * impressions)],
    ["单次点击成本 CPC", ratio(cost, 1e6 * clicks)],
    ["单次购买成本 CPA", ratio(cost, 1e6 * sum("purchases"))],
  ]) {
    const line = element("div");
    line.append(element("dt", label), element("dd", value));
    quality.append(line);
  }
  const mature = sum("mature_customers", cohorts);
  const ltv = document.querySelector("#ltv");
  ltv.replaceChildren();
  if (!cohorts.length) {
    ltv.textContent = "未导入客户订单与成本，暂无 LTV。";
    return;
  }
  const value = ratio(sum("contribution_micros", cohorts), mature * 1e6);
  ltv.append(element("p", `成熟客户 ${mature} / ${sum("customers", cohorts)} · ${mature ? value + " " + rows[0].currency : "观察期未满"}`));
  for (const row of cohorts) {
    const line = element("div");
    line.className = "day";
    line.append(element("time", row.day), element("span", `${row.mature_customers} / ${row.customers} 人`),
      element("span", ratio(row.contribution_micros, 1e6 * row.mature_customers)));
    ltv.append(line);
  }
}

async function load() {
  reload.disabled = true;
  report.hidden = true;
  const previous = scope.value;
  scope.replaceChildren();
  groups.clear();
  try {
    const response = await fetch("./local-performance.json", { cache: "no-store" });
    if (!response.ok) throw new Error();
    const data = await response.json();
    for (const row of data.rows) {
      const key = [row.kind === "example" ? "demo" : "local", row.advertiser, row.campaign, row.currency].join("/");
      if (!groups.has(key)) {
        groups.set(key, []);
        const name = row.campaign === "01a26f9b7ba07945862c707bc98e65fc" ? "demo 品牌推广" : row.campaign;
        const label = row.kind === "example" ? "demo · LTV 合成订单 · USD" : `${name} · ${row.currency} · 广告主 ${row.advertiser.slice(-8)}`;
        scope.add(new Option(label, key));
      }
      groups.get(key).push(row);
    }
    if (!groups.size) {
      stamp.textContent = "当前快照没有可展示的活动。";
      return;
    }
    if (groups.has(previous)) scope.value = previous;
    stamp.textContent = "ClickHouse 快照 · " + new Date(data.as_of).toISOString().slice(0, 19).replace("T", " ") + " UTC";
    render();
    report.hidden = false;
  } catch {
    stamp.textContent = "快照不可用，请先在仓库根目录运行 make analytics。";
  } finally {
    reload.disabled = false;
  }
}
scope.addEventListener("change", render);
reload.addEventListener("click", load);
load();
