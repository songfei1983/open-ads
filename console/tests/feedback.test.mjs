import { test } from "node:test";
import assert from "node:assert/strict";
import { readAPIResponse } from "../web/operation-feedback.js";

for (const status of [400, 401, 403, 409, 429, 502, 503]) {
  test(`HTTP ${status} preserves its status, business code and safe detail`, async () => {
    await assert.rejects(readAPIResponse(Response.json({ code: "version_conflict", message: "请刷新后重试" }, { status }), "SSP"), e => e.status === status && e.code === "version_conflict" && e.message.includes(`HTTP ${status}`) && e.message.includes("请刷新后重试"));
  });
}
test("successful malformed response cannot be reported as saved", async () => {
  for (const body of ["<html>error</html>", "null", '"ok"']) await assert.rejects(readAPIResponse(new Response(body), "DMP"), { code: "invalid_response" });
});
test("upstream HTML is not rendered as an error body", async () => {
  await assert.rejects(readAPIResponse(new Response("<script>secret</script>", { status: 502 }), "DSP"), e => e.status === 502 && !e.message.includes("secret"));
});
test("valid JSON and intentional no-content results retain their contracts", async () => {
  assert.deepEqual(await readAPIResponse(Response.json([{ id: "fixture" }]), "SSP"), [{ id: "fixture" }]);
  assert.equal(await readAPIResponse(new Response(null, { status: 204 }), "SSP"), null);
});

test("instance confirmation requires this publish version, readiness and exact integers", async () => {
  const { hasLoadedVersion } = await import("../web/operation-feedback.js");
  assert.equal(hasLoadedVersion({ ready: true, stale: false, observed_version: "00000000000000000002" }, "00000000000000000003"), false);
  assert.equal(hasLoadedVersion({ ready: true, stale: false, observed_version: "9007199254740993" }, "9007199254740992"), true);
  assert.equal(hasLoadedVersion({ ready: true, stale: false, observed_version: "9007199254740992" }, "9007199254740993"), false);
  for (const instance of [{ ready: false, observed_version: "3" }, { ready: true, stale: true, observed_version: "3" }, { ready: true, observed_version: "invalid" }]) assert.equal(hasLoadedVersion(instance, "3"), false);
});

test("ledger micro-units never round an unsafe integer into an apparently exact value", async () => {
  const { formatMicrosExact } = await import("../web/operation-feedback.js");
  assert.equal(formatMicrosExact(4200), "4200");
  assert.equal(formatMicrosExact(-4200), "-4200");
  assert.equal(formatMicrosExact(Number.MAX_SAFE_INTEGER), "9007199254740991");
  for (const value of [Number.MAX_SAFE_INTEGER + 1, 1.5, null, "4200"]) assert.match(formatMicrosExact(value), /超出浏览器精确显示范围/);
});
