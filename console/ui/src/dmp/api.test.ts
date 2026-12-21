import { it, expect } from "vitest";
import { prepare, revokeBody, definitionBody } from "./api";
const provider = {
  id: "media",
  namespace: "site",
  display_name: "媒体",
  status: "active",
  version: 3,
  license_version: "v1",
};
const seg = {
  id: "sports",
  provider_id: "media",
  status: "active",
  version: 1,
  name: "体育",
};
const data = {
  providers: [provider],
  segments: [
    seg,
    { ...seg, id: "news", provider_id: "other" },
    { ...seg, id: "music", status: "retired" },
  ],
};
const row = {
  subject_token: "b".repeat(64),
  subject_key_version: 1,
  segment_ids: ["sports"],
};
function form(rows: unknown) {
  const f = new FormData();
  f.set("provider", "media");
  f.set("source", "feed-v1");
  f.set("rows", JSON.stringify(rows));
  return f;
}
it("binds import to provider namespace and declared row count", () => {
  const f = form([row]);
  expect(prepare(f, data).job).toMatchObject({
    provider_id: "media",
    namespace: "site",
    schema_version: 1,
    expected_rows: 1,
  });
  f.set("expected", "2");
  expect(() => prepare(f, data)).toThrow("预期行数");
});
it("rejects raw, oversized, malformed or mixed-ownership inputs before registration", () => {
  for (const patch of [
    { subject_token: "person@example.test" },
    { subject_key_version: 65536 },
    { phone: "123" },
    { segment_ids: ["sports", "sports"] },
    { segment_ids: ["news"] },
    { segment_ids: ["music"] },
  ])
    expect(() => prepare(form([{ ...row, ...patch }]), data)).toThrow();
  expect(() => prepare(form(Array(1001).fill(row)), data)).toThrow();
});
it("keeps version and immutable owner on edits", () => {
  const f = form([]);
  f.set("name", "test");
  f.set("owner", "other");
  expect(definitionBody(f, true, provider)).toMatchObject({
    version: 3,
    namespace: "site",
  });
  expect(definitionBody(f, false, seg)).toMatchObject({
    version: 1,
    provider_id: "media",
  });
});
it("validates revocation key versions and sends only the pseudonymous subject", () => {
  const f = form([]);
  f.set("token", row.subject_token);
  f.set("version", "1");
  f.set("reason", "user_request");
  f.set("namespace", "site");
  expect(revokeBody(f)).toEqual({
    namespace: "site",
    reason_code: "user_request",
    subject_tokens: [{ token: row.subject_token, key_version: 1 }],
  });
  f.set("version", "0");
  expect(() => revokeBody(f)).toThrow();
});
