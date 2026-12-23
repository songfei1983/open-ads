// The console's live delivery client uses the same trace envelope as the Web SDK.
export function beginBrowserTrace(url: URL) {
  if (typeof window === "undefined" || !globalThis.crypto?.getRandomValues) return null;
  const hex = (size: number) => Array.from(crypto.getRandomValues(new Uint8Array(size)),
    byte => byte.toString(16).padStart(2, "0")).join("");
  const parent = `00-${hex(16)}-${hex(8)}-01`;
  const target = new URL(url);
  target.searchParams.set("traceparent", parent);
  const start = Date.now();
  return {
    url: target,
    finish(status: number) {
      const body = JSON.stringify({ traceparent: parent, start_ms: start, end_ms: Date.now(), status });
      try {
        navigator.sendBeacon(new URL("/sdk/v1/traces", target), new Blob([body], { type: "text/plain" }));
      } catch { /* tracing must never interrupt delivery */ }
    },
  };
}
