// Shared response and form semantics for the three live operator consoles.
export async function readAPIResponse(response, service) {
  let body;
  try { body = await response.json(); } catch { /* upstream may return an HTML error */ }
  if (!response.ok) {
    const reason = ({ 401: "认证失败", 403: "权限不足", 409: "版本或状态冲突", 429: "请求过于频繁", 502: "上游不可达", 503: "服务暂不可用" })[response.status] || "请求失败";
    const detail = typeof body?.message === "string" ? `：${body.message}` : "";
    throw Object.assign(new Error(`${service} ${reason}（HTTP ${response.status}）${detail}`), {
      status: response.status, code: body?.code || `http_${response.status}`,
    });
  }
  if (response.status === 204) return null;
  if (body === null || typeof body !== "object") {
    throw Object.assign(new Error(`${service} 返回了无效数据，请刷新后核对结果；不要重复提交`), { code: "invalid_response" });
  }
  return body;
}

export function associateLabels(container) {
  for (const label of container.querySelectorAll("label")) {
    if (label.htmlFor || label.querySelector("input, select, textarea")) continue;
    const control = label.parentElement.querySelector('input:not([type="checkbox"]), select, textarea');
    if (!control) continue;
    if (!control.id) control.id = `field-${crypto.randomUUID()}`;
    label.htmlFor = control.id;
  }
}

export function hasLoadedVersion(instance, target) {
  try {
    return instance.ready && !instance.stale && BigInt(target) > 0n && BigInt(instance.observed_version || "0") >= BigInt(target);
  } catch {
    return false;
  }
}

export function formatMicrosExact(value) {
  return Number.isSafeInteger(value) ? String(value) : "超出浏览器精确显示范围，请核查服务端账务记录";
}
