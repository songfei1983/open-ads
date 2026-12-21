import { expect, it } from "vitest";
import { decimal, parseRows, totals } from "./api";
import { ledgerView } from "./views";
const record = (amount: string) =>
  '[{"entry_id":"1","source_event_id":"event","entry_type":"credit","amount_micros":' +
  amount +
  ',"currency":"USD","recorded_at":"2026-11-30T00:00:00Z"}]';
it("reads signed int64 literals without rounding", () => {
  for (const n of [
    "9007199254740993",
    "9223372036854775807",
    "-9223372036854775808",
  ])
    expect(parseRows(record(n), "spend")[0].amount).toBe(BigInt(n));
  expect(decimal(-9223372036854775808n)).toBe("-9,223,372,036,854.775808");
  expect(decimal(1n)).toBe("0.000001");
  expect(decimal(4200n)).toBe("0.0042");
});
it("rejects invalid amounts or duplicate entry IDs without partial totals", () => {
  for (const bad of [
    "null",
    "1.2",
    "9223372036854775808",
    "-9223372036854775809",
    '"100"',
  ])
    expect(() => parseRows(record(bad), "payable")).toThrow();
  const r = JSON.parse(record("1"))[0];
  expect(() => parseRows(JSON.stringify([r, r]), "spend")).toThrow();
});
it("nets signed entries separately per currency", () => {
  const row = parseRows(record("4200"), "payable")[0];
  expect(
    totals([row, { ...row, amount: -4199n }, { ...row, currency: "JPY" }]),
  ).toEqual([
    ["JPY", 4200n],
    ["USD", 1n],
  ]);
});
it("uses only the allowlisted view names", () => {
  expect(ledgerView("?view=__proto__")).toBe("payable");
  expect(ledgerView("?view=outbox&endpoint=external")).toBe("outbox");
});
