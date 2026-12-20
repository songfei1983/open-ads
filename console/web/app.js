const form = document.querySelector("#request-form");
const modeButtons = [...document.querySelectorAll("[data-mode]")];
const endpointField = document.querySelector("#endpoint-field");
const endpointInput = document.querySelector("#endpoint");
const placementSelect = document.querySelector("#placement");
const widthInput = document.querySelector("#width");
const heightInput = document.querySelector("#height");
const sendButton = document.querySelector("#send-button");
const resultBadge = document.querySelector("#result-badge");
const emptyState = document.querySelector("#empty-state");
const loadingState = document.querySelector("#loading-state");
const adPreview = document.querySelector("#ad-preview");
const noFillState = document.querySelector("#no-fill-state");
const errorState = document.querySelector("#error-state");
const diagnosticsEmpty = document.querySelector("#diagnostics-empty");
const diagnosticsContent = document.querySelector("#diagnostics-content");
const copyButton = document.querySelector("#copy-button");
const toast = document.querySelector("#toast");
const knownViews = [emptyState, loadingState, adPreview, noFillState, errorState];
let mode = "simulate";
let lastRequestSummary;
let activeController;
let toastTimer;
let requestGeneration = 0;

function clearResult() {
  lastRequestSummary = undefined;
  diagnosticsEmpty.classList.remove("hidden");
  diagnosticsContent.classList.add("hidden");
  copyButton.disabled = true;
  document.querySelector("#render-frame").removeAttribute("src");
  document.querySelector("#render-frame").classList.add("hidden");
  document.querySelector("#ad-frame").classList.remove("hidden");
  setView(emptyState, "等待请求", "idle");
}

const liveCase = document.querySelector("#live-case");
const caseField = document.querySelector("#live-case-field");
const livePlacement = document.querySelector("#live-placement");
function describeCase() {
  const option = liveCase.selectedOptions[0];
  const hint = document.querySelector("#live-case-hint");
  if (!option?.value) {
    hint.textContent = "选择示例自动填入广告位和尺寸，也可手动输入。";
    return;
  }
  const floor = Number(option.dataset.floor) / 1000000;
  const price = Number.isFinite(floor) ? `底价 ${floor.toFixed(2)} ${option.dataset.currency} CPM。` : "";
  hint.textContent = `${option.dataset.width} × ${option.dataset.height} px · ${price}发送后查看实际竞价结果。`;
}

liveCase.addEventListener("change", () => {
  requestGeneration++;
  activeController?.abort();
  sendButton.disabled = false;
  const option = liveCase.selectedOptions[0];
  describeCase();
  livePlacement.value = option.value;
  if (option.value) {
    widthInput.value = option.dataset.width;
    heightInput.value = option.dataset.height;
    document.querySelector("#size-label").textContent = `${widthInput.value} × ${heightInput.value} px`;
  }
  clearResult();
});
for (const field of [widthInput, heightInput, livePlacement, endpointInput, document.querySelector("#origin")]) {
  field.addEventListener("input", () => {
    liveCase.value = "";
    describeCase();
    if (field === endpointInput || field.id === "origin") caseField.classList.add("hidden");
  });
}

async function prefillPlacement() {
  const input = livePlacement;
  caseField.classList.add("hidden");
  if (endpointInput.value !== endpointInput.defaultValue) return;
  const generation = requestGeneration;
  try {
    const response = await fetch("/api/ssp/admin/v1/placements", { cache: "no-store" });
    if (!response.ok) return;
    const placements = await response.json();
    if (!Array.isArray(placements) || generation !== requestGeneration ||
        endpointInput.value !== endpointInput.defaultValue) return;
    const origin = document.querySelector("#origin").value.trim();
    // The SSP checks the browser Origin header before the payload's page.origin.
    const eligible = placements.filter(p => p?.status === "active" && p.published_version > 0 &&
      p.published_version === p.version &&
      /^[0-9a-f]{32}$/.test(p.id) && Array.isArray(p.allowed_origins) &&
      p.allowed_origins.includes(location.origin) && p.allowed_origins.includes(origin));
    const demos = eligible.filter(p => /^demo /i.test(p.name)).sort((a, b) => a.name.localeCompare(b.name));
    liveCase.length = 1;
    for (const item of demos) {
      const option = new Option(item.name, item.id);
      option.dataset.width = item.width;
      option.dataset.height = item.height;
      option.dataset.floor = item.floor_cpm_micros;
      option.dataset.currency = item.currency;
      liveCase.add(option);
    }
    caseField.classList.toggle("hidden", !demos.length);
    const matchesSize = p => p.width === Number(widthInput.value) && p.height === Number(heightInput.value);
    const match = demos.find(matchesSize) || eligible.find(matchesSize);
    if (match && !input.value) input.value = match.id;
    liveCase.value = demos.find(p => p.id === input.value && matchesSize(p))?.id || "";
    describeCase();
  } catch {
    // The portal also runs standalone without the console proxy.
  }
}

function setMode(nextMode) {
  requestGeneration++;
  activeController?.abort();
  activeController = undefined;
  sendButton.disabled = false;
  mode = nextMode;
  if (mode === "live") void prefillPlacement();
  document.querySelector("#mode-indicator").textContent = mode === "live" ? "真实API模式" : "模拟响应模式";
  clearResult();
  for (const button of modeButtons) {
    const selected = button.dataset.mode === mode;
    button.classList.toggle("selected", selected);
    button.setAttribute("aria-pressed", String(selected));
  }
  endpointField.classList.toggle("hidden", mode !== "live");
  document.querySelector(".scenario-fieldset").classList.toggle("hidden", mode === "live");
  document.querySelector("#scenario").disabled = mode !== "simulate";
  document.querySelector("#demo-placement-field").classList.toggle("hidden", mode === "live");
  document.querySelector("#live-placement-field").classList.toggle("hidden", mode !== "live");
  document.querySelector("#mode-note").textContent = mode === "live"
    ? "真实API模式：请求和曝光可能产生合成账务；切换或清空预览不撤销已发生的曝光。"
    : "模拟模式：不请求真实服务，不产生账务。";
}

function setView(view, statusText, badgeClass) {
  for (const element of knownViews) element.classList.add("hidden");
  view.classList.remove("hidden");
  resultBadge.className = `result-badge ${badgeClass}`;
  resultBadge.innerHTML = `<span></span>${statusText}`;
}

function newRequestId() {
  if (crypto.randomUUID) return crypto.randomUUID().replaceAll("-", "");
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

function selectedPlacement() {
  return placementSelect.selectedOptions[0];
}

function updateDimensionsFromPlacement() {
  const option = selectedPlacement();
  widthInput.value = option.dataset.width;
  heightInput.value = option.dataset.height;
  document.querySelector("#size-label").textContent = `${widthInput.value} × ${heightInput.value} px`;
}

function readForm() {
  const width = Number(widthInput.value);
  const height = Number(heightInput.value);
  const pageOrigin = document.querySelector("#origin").value.trim();
  const path = document.querySelector("#path").value.trim();
  let origin;

  if (!Number.isInteger(width) || width < 1 || width > 10000 ||
      !Number.isInteger(height) || height < 1 || height > 10000) {
    throw new Error("广告位宽高必须是 1 到 10,000 之间的整数。");
  }
  try {
    origin = new URL(pageOrigin);
  } catch {
    throw new Error("请输入有效的页面 Origin。");
  }
  if (!["https:", "http:"].includes(origin.protocol) || origin.origin !== pageOrigin) {
    throw new Error("页面 Origin 只能包含协议和主机，且须使用 HTTP 或 HTTPS。");
  }
  if (!path.startsWith("/") || path.includes("?") || path.includes("#")) {
    throw new Error("页面路径必须以 / 开头，且不能包含 query 或 fragment。");
  }

  const placementId = mode === "live" ? document.querySelector("#live-placement").value.trim() : placementSelect.value;
  if (mode === "live" && !/^[0-9a-f]{32}$/.test(placementId)) throw new Error("请输入已发布广告位的32位小写十六进制Placement ID。");
  return {
    request_id: newRequestId(),
    placement_id: placementId,
    slot: { id: mode === "live" ? "portal-live" : selectedPlacement().dataset.slot, width, height },
    page: { origin: origin.origin, path }
  };
}

function makeMockResult(request, scenario) {
  const duration = scenario === "error" ? 61 : scenario === "no_fill" ? 48 : 67;
  const stages = scenario === "error"
    ? [["验证请求", 3], ["查询配置快照", 7], ["DSP 竞价", 44], ["响应处理", 7]]
    : [["验证请求", 3], ["查询配置快照", 6], ["DSP 并发竞价", scenario === "no_fill" ? 30 : 43], ["响应处理", scenario === "no_fill" ? 9 : 15]];
  const status = scenario === "error" ? "error" : scenario;
  const response = scenario === "filled"
    ? {
        request_id: request.request_id,
        status: "filled",
        ad: { creative_id: "creative_demo_spring", format: "image", expires_at: new Date(Date.now() + 30000).toISOString() },
        diagnostics: { auction_id: newRequestId(), outcome: "bid", duration_ms: duration }
      }
    : scenario === "no_fill"
      ? { request_id: request.request_id, status: "no_fill", diagnostics: { outcome: "no_bid", duration_ms: duration } }
      : { request_id: request.request_id, status: "error", code: "dependency_unavailable", message: "Sandbox 服务暂时不可用。" };

  return { status, httpStatus: scenario === "error" ? 503 : 200, duration, stages, response };
}

function responseSummary(response) {
  const summary = structuredClone(response);
  if (summary.ad) {
    delete summary.ad.render_url;
    delete summary.ad.click_url;
    delete summary.ad.event_token;
    summary.ad.render = "可用（短时令牌已隐藏）";
  }
  return summary;
}

async function requestMock(payload) {
  const scenario = document.querySelector("#scenario").value;
  await new Promise((resolve) => window.setTimeout(resolve, 650));
  const result = makeMockResult(payload, scenario);
  if (scenario === "error") throw Object.assign(new Error(result.response.message), { result });
  return result;
}

function validateEndpoint(value) {
  let endpoint;
  try {
    endpoint = new URL(value);
  } catch {
    throw new Error("请输入有效的 SSP Sandbox 地址。");
  }
  const localHttp = endpoint.protocol === "http:" &&
    ["localhost", "127.0.0.1", "[::1]"].includes(endpoint.hostname);
  if (endpoint.protocol !== "https:" && !localHttp) {
    throw new Error("API 地址必须使用 HTTPS（本机 localhost 可使用 HTTP）。");
  }
  if (endpoint.username || endpoint.password) {
    throw new Error("API 地址不能包含用户名或密码。");
  }
  // Ensure the endpoint ends with a single '/sdk/v1/ad-requests' segment.
  const basePath = endpoint.pathname.replace(/\/+$/, "");
  if (!basePath.endsWith('/sdk/v1/ad-requests')) {
    endpoint.pathname = `${basePath}/sdk/v1/ad-requests`;
  } else {
    endpoint.pathname = basePath;
  }
  endpoint.search = "";
  endpoint.hash = "";
  return endpoint;
}

async function requestLive(payload) {
  const endpoint = validateEndpoint(endpointInput.value.trim());
  const controller = new AbortController();
  activeController = controller;
  const timeout = window.setTimeout(() => controller.abort(), 1000);
  const startedAt = performance.now();
  try {
    const response = await fetch(endpoint, {
      method: "POST",
      mode: "cors",
      credentials: "omit",
      cache: "no-store",
      signal: controller.signal,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        request_id: payload.request_id,
        placement_id: payload.placement_id,
        slot: payload.slot,
        page: payload.page,
        consent: { source: "test-fixture", value: document.querySelector("#consent").checked ? "sandbox-consent-demo-01" : "" }
      })
    });
    const body = await response.json();
    const duration = Math.round(performance.now() - startedAt);
    const result = {
      status: response.ok ? body.status : "error",
      httpStatus: response.status,
      duration,
      stages: Array.isArray(body.diagnostics?.stages) ? body.diagnostics.stages : [["SSP Client API", duration]],
      response: body
    };
    if (!response.ok || body.status === "error") {
      throw Object.assign(new Error(body.message || "Sandbox API 返回错误。"), { result });
    }
    if (!["filled", "no_fill"].includes(body.status)) {
      throw Object.assign(new Error("Sandbox API 返回了不支持的响应状态。"), { result });
    }
    if (body.status === "filled") {
      let renderURL;
      try {
        renderURL = new URL(body.ad?.render_url);
      } catch {
        throw Object.assign(new Error("Sandbox API 的广告响应缺少有效的 render_url。"), { result });
      }
      const isLoopback = (url) =>
        (url.hostname === "127.0.0.1" || url.hostname === "localhost") && url.protocol === "http:";
      if (!(renderURL.protocol === "https:" || isLoopback(renderURL)) || renderURL.origin !== endpoint.origin ||
          renderURL.username || renderURL.password) {
        throw Object.assign(new Error("广告 render_url 必须使用配置的 SSP 地址同源 HTTPS（localhost 可 HTTP），且不能包含用户名或密码。"), { result });
      }
    }
    return result;
  } catch (error) {
    if (error.name === "AbortError") throw new Error("请求超过 1 秒超时，请检查 Sandbox 服务。");
    if (error instanceof TypeError) throw new Error(`无法读取 SSP 响应。请检查服务地址，并确认已发布广告位允许当前浏览器来源 ${location.origin}。修改表单中的页面 Origin 不会改变浏览器来源。`);
    throw error;
  } finally {
    window.clearTimeout(timeout);
    if (activeController === controller) activeController = undefined;
  }
}

function renderDiagnostics(payload, result) {
  const response = responseSummary(result.response);
  lastRequestSummary = {
    mode,
    request_id: payload.request_id,
    outcome: result.status,
    http_status: result.httpStatus,
    duration_ms: result.duration,
    stages: result.stages,
    response
  };
  document.querySelector("#request-id").textContent = payload.request_id;
  document.querySelector("#outcome-value").textContent = result.status === "filled" ? "filled" : result.status === "no_fill" ? "no_fill" : "error";
  document.querySelector("#outcome-value").className = result.status === "filled" ? "success" : result.status === "no_fill" ? "warning" : "failure";
  document.querySelector("#duration-value").textContent = `${result.duration} ms`;
  document.querySelector("#http-value").textContent = String(result.httpStatus);
  document.querySelector("#http-value").className = result.httpStatus < 400 ? "success" : "failure";
  document.querySelector("#timeline").replaceChildren(...result.stages.map(([label, duration]) => {
    const item = document.createElement("li");
    const stage = document.createElement("span");
    const elapsed = document.createElement("code");
    stage.textContent = label;
    elapsed.textContent = `${duration} ms`;
    item.append(stage, elapsed);
    return item;
  }));
  document.querySelector("#response-summary").textContent = JSON.stringify(response, null, 2);
  diagnosticsEmpty.classList.add("hidden");
  diagnosticsContent.classList.remove("hidden");
  copyButton.disabled = false;
}

function showResult(payload, result) {
  renderDiagnostics(payload, result);
  document.querySelector("#size-label").textContent = `${payload.slot.width} × ${payload.slot.height} px`;
  if (result.status === "filled") {
    const mockFrame = document.querySelector("#ad-frame");
    const renderFrame = document.querySelector("#render-frame");
    const liveRender = mode === "live" && result.response.ad?.render_url;
    mockFrame.classList.toggle("hidden", Boolean(liveRender));
    renderFrame.classList.toggle("hidden", !liveRender);
    if (liveRender) {
      renderFrame.style.height = `${payload.slot.height + 2}px`;
      renderFrame.style.maxWidth = `${payload.slot.width + 2}px`;
      renderFrame.src = new URL(result.response.ad.render_url).href;
      document.querySelector("#preview-caption-text").textContent = "Sandbox creative · 隔离 iframe";
    } else {
      renderFrame.removeAttribute("src");
      document.querySelector("#preview-caption-text").textContent = "creative_demo_spring · 模拟素材";
      mockFrame.style.aspectRatio = `${payload.slot.width} / ${payload.slot.height}`;
      mockFrame.style.maxWidth = `${payload.slot.width}px`;
      mockFrame.style.minHeight = `${Math.min(payload.slot.height, 250)}px`;
    }
    setView(adPreview, `${mode === "live" ? "真实API" : "模拟"} · 广告已填充`, "filled");
  } else if (result.status === "no_fill") {
    setView(noFillState, `${mode === "live" ? "真实API" : "模拟"} · 无广告`, "no-fill");
  } else {
    document.querySelector("#error-title").textContent = "请求未能完成";
    document.querySelector("#error-message").textContent = "请检查配置和 Sandbox 服务状态后重试。";
    setView(errorState, "请求错误", "error");
  }
}

function showError(message) {
  document.querySelector("#error-title").textContent = "配置无效";
  document.querySelector("#error-message").textContent = message;
  setView(errorState, "配置错误", "error");
}

async function submitRequest() {
  if (sendButton.disabled) return;
  const generation = ++requestGeneration;
  let payload;
  try {
    payload = readForm();
  } catch (error) {
    showError(error.message);
    return;
  }

  sendButton.disabled = true;
  setView(loadingState, "请求中", "loading");
  document.querySelector("#size-label").textContent = `${payload.slot.width} × ${payload.slot.height} px`;
  try {
    const result = mode === "simulate" ? await requestMock(payload) : await requestLive(payload);
    if (generation !== requestGeneration) return;
    showResult(payload, result);
  } catch (error) {
    if (generation !== requestGeneration) return;
    const result = error.result;
    if (result) {
      showResult(payload, { ...result, status: "error" });
    } else {
      showError(error.message);
      diagnosticsEmpty.classList.remove("hidden");
      diagnosticsContent.classList.add("hidden");
      copyButton.disabled = true;
      lastRequestSummary = undefined;
    }
  } finally {
    if (generation === requestGeneration) sendButton.disabled = false;
  }
}

function showToast(message) {
  toast.textContent = message;
  toast.classList.remove("hidden");
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => toast.classList.add("hidden"), 1800);
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    showToast("已复制到剪贴板");
  } catch {
    showToast("复制失败，请检查浏览器剪贴板权限");
  }
}

modeButtons.forEach((button) => button.addEventListener("click", () => { if (mode !== button.dataset.mode) setMode(button.dataset.mode); }));
placementSelect.addEventListener("change", updateDimensionsFromPlacement);
widthInput.addEventListener("input", () => {
  document.querySelector("#size-label").textContent = `${widthInput.value || "—"} × ${heightInput.value || "—"} px`;
});
heightInput.addEventListener("input", () => {
  document.querySelector("#size-label").textContent = `${widthInput.value || "—"} × ${heightInput.value || "—"} px`;
});
form.addEventListener("submit", (event) => {
  event.preventDefault();
  submitRequest();
});
document.querySelector("#retry-button").addEventListener("click", submitRequest);
document.querySelector("#error-retry-button").addEventListener("click", submitRequest);
document.querySelector("#copy-button").addEventListener("click", () => {
  if (lastRequestSummary) copyText(JSON.stringify(lastRequestSummary, null, 2));
});
document.querySelector("#copy-id-button").addEventListener("click", () => {
  if (lastRequestSummary) copyText(lastRequestSummary.request_id);
});
document.querySelector("#open-render-button").addEventListener("click", () => {
  const renderFrame = document.querySelector("#render-frame");
  if (mode === "live" && renderFrame.src) {
    renderFrame.classList.remove("hidden");
    document.querySelector("#ad-frame").classList.add("hidden");
    return;
  }
  showToast("模拟素材已显示在隔离预览中");
});
document.querySelector("#reset-button").addEventListener("click", () => {
  form.reset();
  setMode("simulate");
  updateDimensionsFromPlacement();
  lastRequestSummary = undefined;
  diagnosticsEmpty.classList.remove("hidden");
  diagnosticsContent.classList.add("hidden");
  copyButton.disabled = true;
  document.querySelector("#ad-frame").removeAttribute("style");
  document.querySelector("#ad-frame").classList.remove("hidden");
  document.querySelector("#render-frame").classList.add("hidden");
  document.querySelector("#render-frame").removeAttribute("src");
  setView(emptyState, "等待请求", "idle");
});
document.addEventListener("keydown", (event) => {
  if ((event.metaKey || event.ctrlKey) && event.key === "Enter" && !sendButton.disabled) {
    event.preventDefault();
    submitRequest();
  }
});

updateDimensionsFromPlacement();

// Links from a Placement prefill public configuration only; sending remains explicit.
const initial = new URLSearchParams(location.search);
if (initial.has("placement")) {
  document.querySelector("#live-placement").value = initial.get("placement");
  for (const key of ["width", "height"]) {
    const value = Number(initial.get(key));
    if (Number.isInteger(value) && value > 0 && value <= 10000) document.querySelector(`#${key}`).value = value;
  }
  if (initial.has("origin")) document.querySelector("#origin").value = initial.get("origin");
  setMode("live");
} else if (initial.get("mode") === "live") {
  setMode("live");
}
