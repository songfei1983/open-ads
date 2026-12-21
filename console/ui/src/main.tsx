import { StrictMode, useState, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { App } from "./App";
function RevisionNotice() {
  const [changed, setChanged] = useState(false);
  useEffect(() => {
    let known = "",
      busy = false;
    const controller = new AbortController();
    async function check() {
      if (busy || document.hidden) return;
      busy = true;
      try {
        const r = await fetch("/revision", {
          credentials: "omit",
          cache: "no-store",
          redirect: "error",
          signal: controller.signal,
        });
        if (!r.ok) return;
        const { ui } = await r.json();
        if (typeof ui !== "string" || !ui) return;
        if (known && known !== ui) setChanged(true);
        known = ui;
      } catch {
        /* Availability of revision metadata must not block the UI. */
      } finally {
        busy = false;
      }
    }
    void check();
    document.addEventListener("visibilitychange", check);
    return () => {
      controller.abort();
      document.removeEventListener("visibilitychange", check);
    };
  }, []);
  return changed ? (
    <div className="oa-toast" role="status">
      控制台已更新，请先保存编辑内容。
      <button onClick={() => location.reload()}>刷新页面</button>
    </div>
  ) : null;
}
const client = new QueryClient();
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter basename="/ui">
      <QueryClientProvider client={client}>
        <App />
        <RevisionNotice />
      </QueryClientProvider>
    </BrowserRouter>
  </StrictMode>,
);
