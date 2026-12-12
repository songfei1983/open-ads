import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { readAPIResponse, associateLabels, hasLoadedVersion } from "../web/operation-feedback.js";

// Execute the actual browser module, with only DOM startup disabled. Hash and
// request data remain values in the VM, never interpolated executable source.
const original = fs.readFileSync(new URL("../web/ssp-live.js", import.meta.url), "utf8");
assert.match(original, /\nrender\(\);\nloadAll\(\);\s*$/);
const source = original.replace(/^import .*\n/, "").replace(/\nrender\(\);\nloadAll\(\);\s*$/, "") + `
render = () => {};
globalThis.probe = { page: () => currentPage, apiFetch };
`;

test("SSP hash navigation cannot select unlisted or inherited resources", async () => {
  const cases = ["publishers", "properties", "placements", "dsp-endpoints",
    "https://attacker.invalid", "//attacker.invalid", "../dsp", "__proto__", "constructor", "toString", "%2f%2fattacker.invalid"];
  for (const hash of cases) {
    const requests = [];
    const events = {};
    const location = { hash: "#" + hash };
    const context = vm.createContext({
      location,
      document: { querySelector: () => null },
      window: { addEventListener: (name, fn) => { events[name] = fn; } },
      readAPIResponse, associateLabels, hasLoadedVersion,
      fetch: async (url, options) => {
        requests.push({ url, options });
        return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
      },
    });
    vm.runInContext(source, context);
    const allowed = ["publishers", "properties", "placements", "dsp-endpoints"].includes(hash);
    const expected = allowed ? hash : "overview";
    assert.equal(context.probe.page(), expected, hash);
    await context.probe.apiFetch("/admin/v1/" + context.probe.page());
    location.hash = "#" + hash;
    events.hashchange();
    assert.equal(context.probe.page(), expected, hash);
    assert.equal(requests.length, 1);
    const request = new URL(requests[0].url, "http://127.0.0.1:8083");
    assert.equal(request.origin, "http://127.0.0.1:8083");
    assert.equal(request.pathname, "/api/ssp/admin/v1/" + expected);
    assert.equal(requests[0].options.credentials, "omit");
    assert.equal(Object.keys(requests[0].options.headers).some(k => k.toLowerCase() === "authorization"), false);
  }
});
