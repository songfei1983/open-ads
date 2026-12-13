// One ES module per publisher document. Each placeholder owns its SDK instance.
import OpenAdsSDK from "./openads-sdk.js";

const baseUrl = new URL(import.meta.url).origin;
const selector = "[data-openads-placement]";
const slots = new Map();
const observer = typeof IntersectionObserver === "function"
  ? new IntersectionObserver(entries => {
    for (const entry of entries) if (entry.isIntersecting) void load(entry.target);
  }, { rootMargin: "200px 0px" }) : null;

async function load(node) {
  const state = slots.get(node);
  if (!state || state.started || !node.isConnected) return;
  state.started = true;
  observer?.unobserve(node);
  node.dataset.openadsStatus = "loading";
  try {
    const result = await state.sdk.requestAd({ slot: state.slot, signal: state.controller.signal });
    if (slots.get(node) !== state || !node.isConnected) return;
    if (result.status === "filled") {
      const url = new URL(result.ad.render_url);
      if (url.origin !== baseUrl || !url.pathname.startsWith("/render/v1/")) throw new Error("invalid render URL");
      state.sdk.render(node, result.ad);
    }
    node.dataset.openadsStatus = result.status === "filled" || result.status === "no_fill" ? result.status : "error";
  } catch {
    if (slots.get(node) === state) node.dataset.openadsStatus = "error";
  }
}

function mount(node) {
  if (slots.has(node)) return;
  const placementId = node.dataset.openadsPlacement;
  const width = Number(node.dataset.width), height = Number(node.dataset.height);
  if (!/^[a-f0-9]{32}$/.test(placementId) ||
      ![width, height].every(n => Number.isInteger(n) && n > 0 && n <= 10000)) {
    node.dataset.openadsStatus = "invalid";
    return;
  }
  slots.set(node, {
    sdk: new OpenAdsSDK({ baseUrl, placementId }),
    controller: new AbortController(),
    slot: { id: node.id || placementId, width, height },
  });
  node.dataset.openadsStatus = "waiting";
  if (observer) observer.observe(node);
  else void load(node);
}

function destroy(node) {
  const state = slots.get(node);
  if (!state) return;
  slots.delete(node);
  observer?.unobserve(node);
  state.controller.abort();
  state.sdk.destroy();
}

function visit(root, callback) {
  if (root.nodeType !== Node.ELEMENT_NODE) return;
  if (root.matches(selector)) callback(root);
  root.querySelectorAll(selector).forEach(callback);
}

const changes = new MutationObserver(records => {
  for (const record of records) {
    for (const node of record.removedNodes) if (!node.isConnected) visit(node, destroy);
    for (const node of record.addedNodes) if (node.isConnected) visit(node, mount);
  }
});
document.querySelectorAll(selector).forEach(mount);
changes.observe(document.documentElement, { childList: true, subtree: true });
