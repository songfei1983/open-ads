import { useState, type ReactNode } from "react";
import {
  flexRender,
  useTable,
  tableFeatures,
  columnFilteringFeature,
  globalFilteringFeature,
  rowSortingFeature,
  rowPaginationFeature,
  createFilteredRowModel,
  createSortedRowModel,
  createPaginatedRowModel,
  filterFns,
  sortFns,
  type ColumnDef,
} from "@tanstack/react-table";
import { ArrowDown, ArrowUp, ChevronsUpDown, Copy } from "lucide-react";
import { money } from "../snapshot";
import { Button, Input, Select } from "./ui";
export function MetricCard({
  label,
  value,
  note,
}: {
  label: string;
  value: ReactNode;
  note: string;
}) {
  return (
    <div>
      <small>{label}</small>
      <strong>{value}</strong>
      <small>{note}</small>
    </div>
  );
}
export function MoneyDisplay({
  micros,
  currency,
}: {
  micros: bigint;
  currency?: string;
}) {
  return (
    <span>
      {micros < 0n ? "-" : ""}
      {money(micros < 0n ? -micros : micros)}
      {currency ? " " + currency : ""}
    </span>
  );
}
export function ResourceID({ value }: { value: string }) {
  const [notice, setNotice] = useState("");
  return (
    <span className="oa-id">
      {value}
      <Button
        variant="ghost"
        aria-label={"复制 ID " + value}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value);
            setNotice("已复制");
          } catch {
            setNotice("请手动复制");
          }
        }}
      >
        <Copy />
      </Button>
      <small role="status">{notice}</small>
    </span>
  );
}
const tones = {
  草稿: "muted",
  已发布: "mint",
  已暂停: "warning",
  发布失败: "danger",
  处理中: "warning",
};
export function StatusBadge({ status }: { status: keyof typeof tones }) {
  return (
    <span className="dot" style={{ color: "var(--" + tones[status] + ")" }}>
      {status}
    </span>
  );
}
const features = tableFeatures({
  columnFilteringFeature,
  globalFilteringFeature,
  rowSortingFeature,
  rowPaginationFeature,
  filteredRowModel: createFilteredRowModel(),
  sortedRowModel: createSortedRowModel(),
  paginatedRowModel: createPaginatedRowModel(),
  filterFns,
  sortFns,
});
export type DataColumn<T extends object> = ColumnDef<typeof features, T>;

export function DataTable<T extends object>({
  data,
  columns,
  label,
  rowId,
  pageSize = 10,
  pin = false,
  toolbar,
}: {
  data: T[];
  columns: DataColumn<T>[];
  label: string;
  rowId: (row: T) => string;
  pageSize?: number;
  pin?: boolean;
  toolbar?: ReactNode;
}) {
  const [filter, setFilter] = useState("");
  const table = useTable({
    features,
    data,
    columns,
    getRowId: rowId,
    state: { globalFilter: filter },
    onGlobalFilterChange: setFilter,
    initialState: { pagination: { pageIndex: 0, pageSize } },
  });
  const count = table.getFilteredRowModel().rows.length;
  const { pageIndex, pageSize: size } = table.state.pagination;
  return (
    <div className={pin ? "oa-table pinned" : "oa-table"}>
      {toolbar ?? (
        <div className="oa-tools">
          <Input
            type="search"
            aria-label={"筛选" + label}
            value={filter}
            placeholder="筛选当前数据"
            onChange={(e) => table.setGlobalFilter(e.target.value)}
          />
          <small role="status">
            匹配 {count} / {data.length} 条
          </small>
        </div>
      )}
      <div
        className="overflow-auto"
        role="region"
        aria-label={label}
        tabIndex={0}
      >
        <table aria-label={label}>
          <thead>
            {table.getHeaderGroups().map((group) => (
              <tr key={group.id}>
                {group.headers.map((h) => {
                  const sort = h.column.getIsSorted(),
                    Icon =
                      sort === "asc"
                        ? ArrowUp
                        : sort === "desc"
                          ? ArrowDown
                          : ChevronsUpDown;
                  const text = flexRender(
                    h.column.columnDef.header,
                    h.getContext(),
                  );
                  return (
                    <th
                      key={h.id}
                      scope="col"
                      aria-sort={
                        sort === "asc"
                          ? "ascending"
                          : sort === "desc"
                            ? "descending"
                            : undefined
                      }
                    >
                      {h.column.getCanSort() ? (
                        <Button
                          variant="ghost"
                          onClick={h.column.getToggleSortingHandler()}
                        >
                          {text}
                          <Icon />
                        </Button>
                      ) : (
                        text
                      )}
                    </th>
                  );
                })}
              </tr>
            ))}
          </thead>
          <tbody>
            {table.getRowModel().rows.map((r) => (
              <tr key={r.id}>
                {r.getAllCells().map((c) => (
                  <td key={c.id}>
                    {flexRender(c.column.columnDef.cell, c.getContext())}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
        {!count && (
          <p className="pad">
            {data.length ? "没有匹配记录，请调整筛选条件。" : "暂无记录"}
          </p>
        )}
      </div>
      {data.length > Math.min(pageSize, 10) && (
        <div className="oa-tools">
          <Select
            aria-label="每页行数"
            value={size}
            onChange={(e) => table.setPageSize(Number(e.target.value))}
          >
            {[...new Set([pageSize, 10, 25, 50])].map((n) => (
              <option key={n} value={n}>
                {n} 条 / 页
              </option>
            ))}
          </Select>
          <Button
            disabled={!table.getCanPreviousPage()}
            onClick={() => table.previousPage()}
          >
            上一页
          </Button>
          <span>
            {pageIndex + 1} / {Math.max(1, table.getPageCount())}
          </span>
          <Button
            disabled={!table.getCanNextPage()}
            onClick={() => table.nextPage()}
          >
            下一页
          </Button>
        </div>
      )}
    </div>
  );
}
