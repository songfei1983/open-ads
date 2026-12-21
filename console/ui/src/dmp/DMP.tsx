import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useLocation } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { z } from "zod";
import { Button, Alert, Skeleton } from "../components/ui";
import { DataTable, MetricCard } from "../components/data";
import { WriteDialog } from "../components/WriteDialog";
import {
  Definition,
  Import,
  Revoke,
  SnapshotActions,
  type Controls,
} from "./Actions";
import {
  pages,
  load,
  maintenance,
  internal,
  request,
  parse,
  duplicates,
  type Page,
} from "./api";
import "../ssp/ssp.css";
function Retention({ data: { retention: p, report }, busy, update }: Controls) {
  if (!p) return null;
  function inspect(apply: boolean) {
    const title = apply ? "清理重复版本" : "仅巡检";
    return (
      <WriteDialog
        title={title}
        description={
          apply
            ? "预计删除 " +
              report?.rows_to_delete +
              " 行重复版本。服务端按执行时的数据重新计算，此操作不可撤销。"
            : "检查提供方和人群定义的重复版本，不删除数据。"
        }
        trigger={
          <Button disabled={busy} variant={apply ? "destructive" : "default"}>
            {title}
          </Button>
        }
        confirm={"确认" + title}
        save={async () => {
          const r = parse(
            duplicates,
            await request(maintenance, "POST", { dry_run: !apply }),
          );
          return () =>
            update(
              r.dry_run
                ? "巡检发现 " + r.rows_to_delete + " 行待清理。"
                : "清理已提交，请核对剩余重复记录。",
            );
        }}
      />
    );
  }
  return (
    <>
      <section className="panel stats">
        <MetricCard
          label="成员保留"
          value={p.membership_retention_hours + " 小时"}
          note={"上限 " + p.membership_retention_ceiling}
        />
        <MetricCard
          label="事件保留"
          value={p.event_retention_hours + " 小时"}
          note={"上限 " + p.event_retention_ceiling}
        />
        <MetricCard
          label="物理删除期限"
          value={p.physical_delete_sla_hours + " 小时"}
          note={"上限 " + p.physical_delete_sla_ceiling}
        />
        <MetricCard
          label="删除宽限期"
          value={p.physical_delete_grace_hours + " 小时"}
          note="从撤回开始计算"
        />
      </section>
      <div className="ssp-heading my-4">
        <h2>数据维护</h2>
        <div className="ssp-actions">
          {report && inspect(false)}
          {!!report?.rows_to_delete && inspect(true)}
          <WriteDialog
            title="执行保留策略"
            description="立即清理过期快照，并物理删除已达宽限期的撤回成员。此操作不可撤销。"
            trigger={
              <Button disabled={busy} variant="destructive">
                执行保留策略
              </Button>
            }
            confirm="确认执行"
            save={async () => {
              const r = parse(
                z.object({
                  skipped: z.boolean().optional(),
                  deleted_rows: z.int(),
                  purged_subjects: z.int(),
                  pending_purges: z.int(),
                  failures: z.array(z.string()).nullish(),
                }),
                await request(internal + "retention:run", "POST"),
              );
              return () =>
                update(
                  r.skipped
                    ? "本次清理已跳过。"
                    : "删除 " +
                        r.deleted_rows +
                        " 行 · 已清除 " +
                        r.purged_subjects +
                        " 个主体 · 待处理 " +
                        r.pending_purges +
                        " · 失败 " +
                        (r.failures?.length ?? 0),
                );
            }}
          />
        </div>
      </div>
      {report ? (
        <DataTable
          label="重复版本"
          data={report.groups ?? []}
          rowId={(r) => [r.resource_type, r.resource_id, r.version].join(":")}
          columns={[
            { header: "资源", accessorKey: "resource_type" },
            { header: "ID", accessorKey: "resource_id" },
            { header: "版本", accessorKey: "version" },
            { header: "行数", accessorKey: "rows" },
            { header: "保留修订", accessorKey: "keeper_revision_id" },
          ]}
        />
      ) : (
        <p>重复版本巡检不可用，请核对维护权限或服务配置。</p>
      )}
    </>
  );
}
const status = (s: string) =>
  s === "active" ? "启用" : s === "retired" ? "停用" : s;
function Contents({ page, ...controls }: Controls & { page: Page }) {
  const { data, busy, update } = controls;
  const { providers, segments, jobs, publications, revocations } = data;
  switch (page) {
    case "overview":
      return (
        <>
          <section className="panel stats">
            <MetricCard
              label="提供方"
              value={providers.length}
              note={
                providers.filter((r) => r.status === "active").length +
                " 个启用"
              }
            />
            <MetricCard
              label="受众定义"
              value={segments.length}
              note={
                segments.filter((r) => r.status === "active").length + " 个启用"
              }
            />
            <MetricCard
              label="服务中快照"
              value={publications.length}
              note="按提供方与命名空间"
            />
            <MetricCard
              label="待物理删除"
              value={
                revocations.filter(
                  (r) => r.physical_delete_status === "pending",
                ).length
              }
              note="撤回记录"
            />
          </section>
          <h2 className="my-4">当前发布快照</h2>
          <DataTable
            label="当前发布快照"
            data={publications}
            rowId={(r) => r.snapshot_id}
            columns={[
              { header: "提供方", accessorKey: "provider_id" },
              { header: "命名空间", accessorKey: "namespace" },
              { header: "快照 ID", accessorKey: "snapshot_id" },
            ]}
          />
        </>
      );
    case "providers":
      return (
        <DataTable
          label="数据提供方"
          pin
          data={providers}
          rowId={(r) => r.id}
          columns={[
            { header: "显示名", accessorKey: "display_name" },
            { header: "Provider ID", accessorKey: "id" },
            { header: "命名空间", accessorKey: "namespace" },
            { header: "许可版本", accessorKey: "license_version" },
            { header: "版本", accessorKey: "version" },
            { header: "状态", accessorFn: (r) => status(r.status) },
            {
              header: "操作",
              cell: ({ row }) => (
                <Definition {...controls} provider row={row.original} />
              ),
            },
          ]}
        />
      );
    case "segments":
      return (
        <DataTable
          label="受众定义"
          pin
          data={segments}
          rowId={(r) => r.id}
          columns={[
            { header: "名称", accessorKey: "name" },
            { header: "Segment ID", accessorKey: "id" },
            { header: "提供方", accessorKey: "provider_id" },
            { header: "描述", accessorKey: "description" },
            { header: "版本", accessorKey: "version" },
            { header: "状态", accessorFn: (r) => status(r.status) },
            {
              header: "操作",
              cell: ({ row }) => (
                <Definition {...controls} provider={false} row={row.original} />
              ),
            },
          ]}
        />
      );
    case "snapshots": {
      const current = new Set(publications.map((r) => r.snapshot_id));
      const labels: Record<string, string> = {
        importing: "导入中",
        verified: "已校验",
        failed: "校验失败",
        published: "已发布",
        retired: "已退役",
      };
      return (
        <DataTable
          label="快照管理"
          pin
          data={[...jobs].sort((a, b) =>
            b.created_at.localeCompare(a.created_at),
          )}
          rowId={(r) => r.snapshot_id}
          columns={[
            { header: "来源版本", accessorKey: "source_version" },
            { header: "快照 ID", accessorKey: "snapshot_id" },
            {
              header: "提供方 / 命名空间",
              accessorFn: (r) => r.provider_id + " / " + r.namespace,
            },
            {
              header: "状态",
              accessorFn: (r) =>
                current.has(r.snapshot_id)
                  ? "当前服务"
                  : (labels[r.status] ?? r.status),
              cell: ({ row, getValue }) => (
                <span
                  className={
                    current.has(row.original.snapshot_id)
                      ? "accent"
                      : row.original.status === "failed"
                        ? "draft"
                        : ""
                  }
                >
                  {String(getValue())}
                </span>
              ),
            },
            {
              header: "已存 / 预期",
              accessorFn: (r) => r.stored_rows + " / " + r.expected_rows,
            },
            { header: "重复", accessorKey: "duplicate_rows" },
            {
              header: "操作",
              cell: ({ row }) => (
                <SnapshotActions
                  row={row.original}
                  current={current.has(row.original.snapshot_id)}
                  {...{ busy, update }}
                />
              ),
            },
          ]}
        />
      );
    }
    case "revocations":
      return (
        <DataTable
          label="身份撤回"
          pin
          data={revocations}
          rowId={(r) => r.revocation_id}
          columns={[
            { header: "撤回 ID", accessorKey: "revocation_id" },
            { header: "在线状态", accessorKey: "online_status" },
            { header: "物理删除", accessorKey: "physical_delete_status" },
            { header: "门禁版本", accessorKey: "gate_epoch" },
            { header: "已排空查询", accessorKey: "drained_lookup_count" },
            {
              header: "密钥版本",
              accessorFn: (r) => r.covered_key_versions?.join(", "),
            },
            { header: "状态版本", accessorKey: "status_version" },
            { header: "更新时间", accessorKey: "updated_at" },
          ]}
        />
      );
    case "retention":
      return <Retention {...controls} />;
  }
}
function View({ page }: { page: Page }) {
  const query = useQuery({
    queryKey: ["dmp", page],
    queryFn: ({ signal }) => load(page, signal),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const [notice, setNotice] = useState("");
  const data = query.isError ? undefined : query.data;
  const busy = query.isFetching;
  const update = async (message: string) => {
    setNotice(message);
    const result = await query.refetch();
    if (result.isError)
      setNotice(message + " 刷新失败，请核对状态，勿重复提交。");
  };
  return (
    <div className="ssp" id="main-content">
      <div className="ssp-heading">
        <div>
          <h1>DMP 受众</h1>
          <p>管理数据来源、成员快照与身份撤回</p>
        </div>
        <div className="ssp-actions">
          <a className="accent" href="/ui/dsp#line-items">
            投放定向
          </a>
          <Button
            loading={busy}
            onClick={() => {
              setNotice("");
              void query.refetch();
            }}
          >
            <RefreshCw />
            刷新
          </Button>
        </div>
      </div>
      <nav aria-label="受众管理" className="ssp-tabs">
        {Object.entries(pages).map(([k, [label]]) => (
          <a
            key={k}
            href={"#" + k}
            aria-current={page === k ? "page" : undefined}
          >
            {label}
          </a>
        ))}
      </nav>
      <div id="console-toast" role="status">
        {notice}
      </div>
      {query.isPending && <Skeleton label="读取受众数据…" />}
      {query.isError && (
        <Alert title="无法读取 DMP 数据">{query.error.message}</Alert>
      )}
      {data && (
        <>
          <div className="ssp-heading">
            <div>
              <h2>{pages[page][0]}</h2>
              <p>{pages[page][1]}</p>
            </div>
            {(page === "providers" || page === "segments") && (
              <Definition
                provider={page === "providers"}
                {...{ data, busy, update }}
              />
            )}
            {page === "snapshots" && <Import {...{ data, busy, update }} />}
            {page === "revocations" && <Revoke {...{ data, busy, update }} />}
          </div>
          <Contents {...{ data, busy, update, page }} />
        </>
      )}
    </div>
  );
}
export default function DMP() {
  const hash = useLocation().hash.slice(1);
  const page = Object.hasOwn(pages, hash) ? (hash as Page) : "overview";
  return <View key={page} page={page} />;
}
