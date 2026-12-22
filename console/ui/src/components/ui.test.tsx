import { PublishDialog } from "./overlays";
// @vitest-environment jsdom
import { afterEach, expect, test, vi } from "vitest";
import { cleanup, screen, render, fireEvent } from "@testing-library/react";
import { Field, Input, Button, Toast } from "./ui";
import { DataTable, MoneyDisplay } from "./data";
afterEach(cleanup);
test("field links its error and disabled actions cannot submit", () => {
  const save = vi.fn();
  render(
    <>
      <Field label="名称" error="必填">
        <Input />
      </Field>
      <Button loading onClick={save}>
        等待
      </Button>
    </>,
  );
  const input = screen.getByLabelText("名称");
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(input.getAttribute("aria-describedby")).toBe(
    screen.getByRole("alert").id,
  );
  fireEvent.click(screen.getByText("等待"));
  expect(save).not.toHaveBeenCalled();
});
test("sort and filter the entire set, reset page, represent negative micros", async () => {
  render(
    <>
      <DataTable
        label="活动"
        data={["beta", "alpha", "gamma"].map((name) => ({ name }))}
        columns={[{ id: "name", header: "名称", accessorKey: "name" }]}
        rowId={(v) => v.name}
        pageSize={1}
      />
      <MoneyDisplay micros={-1n} currency="USD" />
    </>,
  );
  expect(screen.getByText("-0.000001 USD")).toBeTruthy();
  fireEvent.click(screen.getByText("名称"));
  await screen.findByText("alpha");
  fireEvent.click(screen.getByText("下一页"));
  await screen.findByText("beta");
  fireEvent.change(screen.getByRole("searchbox"), {
    target: { value: "gamma" },
  });
  await screen.findByText("gamma");
  expect(screen.getByText("1 / 1")).toBeTruthy();
});
test("publication failure stays open and retry closes the dialog", async () => {
  const publish = vi
    .fn()
    .mockRejectedValueOnce(new Error("private"))
    .mockResolvedValueOnce(undefined);
  render(<PublishDialog name="示例" version={3} onPublish={publish} />);
  fireEvent.click(screen.getByText("发布"));
  fireEvent.click(screen.getByRole("button", { name: "确认发布" }));
  expect((await screen.findByRole("alert")).textContent).not.toContain(
    "private",
  );
  fireEvent.click(screen.getByRole("button", { name: "确认发布" }));
  await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(publish).toHaveBeenCalledTimes(2);
});
test("feedback can be dismissed", () => {
  const dismiss = vi.fn();
  render(<Toast message="已保存" onDismiss={dismiss} />);
  fireEvent.click(screen.getByRole("button", { name: "关闭通知" }));
  expect(dismiss).toHaveBeenCalledOnce();
});

test("ledger sorting preserves adjacent micros above Number.MAX_SAFE_INTEGER", () => {
  const amounts = [9007199254740993n, 9007199254740992n, -1n];
  render(
    <DataTable
      label="账本"
      data={amounts.map((amount) => ({ amount }))}
      rowId={(row) => String(row.amount)}
      columns={[{
        header: "金额",
        accessorKey: "amount",
        sortFn: "basic",
        sortDescFirst: false,
        cell: ({ row }) => String(row.original.amount),
      }]}
    />,
  );
  const values = () => screen.getAllByRole("cell").map((cell) => cell.textContent);
  fireEvent.click(screen.getByText("金额"));
  expect(values()).toEqual(["-1", "9007199254740992", "9007199254740993"]);
  fireEvent.click(screen.getByText("金额"));
  expect(values()).toEqual(["9007199254740993", "9007199254740992", "-1"]);
});
