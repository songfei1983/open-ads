import { z } from "zod";
import { Button, Field, Input, Select } from "../components/ui";
import { WriteDialog } from "../components/WriteDialog";
import { Drawer } from "../components/overlays";
import {
  admin,
  internal,
  snapshots,
  request,
  definitionBody,
  importRows,
  parse,
  revokeBody,
  verify,
  type Data,
  type Provider,
  type Segment,
  type Snapshot,
} from "./api";
export type Controls = {
  data: Data;
  busy: boolean;
  update: (message: string) => Promise<void>;
};
export function Definition({
  data,
  busy,
  update,
  provider,
  row,
}: Controls & { provider: boolean; row?: Provider | Segment }) {
  const noun = provider ? "Provider" : "Segment",
    options = provider
      ? data.namespaces
      : data.providers.filter((p) => p.status === "active");
  const existing =
    row && ("namespace" in row ? row.namespace : row.provider_id);
  return (
    <WriteDialog
      drawer
      title={(row ? "编辑 " : "新建 ") + noun}
      description={
        provider
          ? "每次保存生成新的提供方版本。命名空间不可更改。"
          : "成员关系由已发布的快照提供，所属提供方不可更改。"
      }
      trigger={
        <Button variant={row ? "ghost" : "primary"} disabled={busy}>
          {row ? "编辑" : "新建 " + noun}
        </Button>
      }
      confirm={row ? "保存新版本" : "创建 " + noun}
      save={async (f) => {
        const body = definitionBody(f, provider, row);
        await request(
          admin +
            (provider ? "providers" : "segments") +
            (row ? "/" + row.id : ""),
          row ? "PUT" : "POST",
          body,
        );
        return () => update(noun + (row ? " 新版本已保存。" : " 已创建。"));
      }}
    >
      <Field label={noun + " ID"}>
        <Input
          name="id"
          required
          disabled={!!row}
          defaultValue={row?.id}
          maxLength={64}
        />
      </Field>
      <Field label={provider ? "显示名" : "名称"}>
        <Input
          name="name"
          required
          defaultValue={
            row && ("display_name" in row ? row.display_name : row.name)
          }
        />
      </Field>
      <Field
        label={provider ? "Namespace" : "Provider"}
        hint={
          !row && !options.length
            ? provider
              ? "暂无可用命名空间，请先配置。"
              : "请先创建并启用提供方。"
            : undefined
        }
      >
        <Select
          required
          disabled={!!row}
          name="owner"
          defaultValue={existing ?? ""}
        >
          {existing ? (
            <option>{existing}</option>
          ) : (
            <>
              <option value="">请选择</option>
              {options.map((o) => (
                <option key={o.id}>{o.id}</option>
              ))}
            </>
          )}
        </Select>
      </Field>
      {provider ? (
        <Field label="许可版本">
          <Input
            required
            name="license_version"
            defaultValue={
              row && "license_version" in row
                ? row.license_version
                : "lic-2026.10"
            }
          />
        </Field>
      ) : (
        <Field label="描述">
          <Input
            name="description"
            defaultValue={row && "provider_id" in row ? row.description : ""}
          />
        </Field>
      )}
      <Field label="状态">
        <Select name="status" defaultValue={row?.status ?? "active"}>
          <option value="active">启用</option>
          <option value="retired">停用</option>
        </Select>
      </Field>
    </WriteDialog>
  );
}
export function Import({ data, busy, update }: Controls) {
  return (
    <WriteDialog
      drawer
      trigger={
        <Button variant="primary" disabled={busy}>
          新建导入
        </Button>
      }
      title="导入受众快照"
      description="只填写伪名成员，不要粘贴邮箱、手机号或设备 ID。一次最多 1,000 行。校验后需手动发布。"
      confirm="导入并校验"
      save={async (f) => {
        const message = await importRows(f, data);
        return () => update(message);
      }}
    >
      <Field label="提供方与命名空间">
        <Select name="provider" required defaultValue="">
          <option value="">请选择</option>
          {data.providers
            .filter((p) => p.status === "active")
            .map((p) => (
              <option key={p.id} value={p.id}>
                {p.id} · {p.namespace}
              </option>
            ))}
        </Select>
      </Field>
      <Field label="来源版本">
        <Input required name="source" maxLength={64} placeholder="feed-01" />
      </Field>
      <Field label="预期行数（可选）">
        <Input
          type="number"
          name="expected"
          min={1}
          max={1000}
          placeholder="默认使用输入行数"
        />
      </Field>
      <Field label="SHA-256 校验和（可选）">
        <Input name="checksum" autoComplete="off" />
      </Field>
      <Field
        label="成员行（JSON 数组）"
        hint="subject_token 须为 64 位小写十六进制。"
      >
        <textarea
          required
          name="rows"
          autoComplete="off"
          spellCheck={false}
          rows={7}
          placeholder={
            '[{"subject_token":"<64 hex>","subject_key_version":1,"segment_ids":["seg-a"]}]'
          }
        />
      </Field>
    </WriteDialog>
  );
}
export function SnapshotActions({
  row: r,
  busy,
  update,
  current,
}: Omit<Controls, "data"> & { row: Snapshot; current: boolean }) {
  const id = r.snapshot_id;
  function action(
    op: "publish" | "delete" | "verify",
    label: string,
    hint: string,
  ) {
    return (
      <WriteDialog
        title={label + "快照"}
        description={
          id +
          " · " +
          r.provider_id +
          " / " +
          r.namespace +
          " · " +
          r.stored_rows +
          " / " +
          r.expected_rows +
          " 行。" +
          hint
        }
        trigger={
          <Button
            disabled={busy}
            variant={op === "delete" ? "destructive" : "primary"}
          >
            {label}
          </Button>
        }
        confirm={"确认" + label}
        save={async () => {
          if (op === "verify") {
            const msg = await verify(id);
            return () => update(msg);
          }
          const result = await request(snapshots + "/" + id + "/" + op, "POST");
          if (op === "publish") {
            parse(
              z.object({
                snapshot_id: z.literal(id),
                status: z.literal("published"),
              }),
              result,
            );
            return () => update("快照已发布，请核对当前服务标记。");
          }
          const removed = parse(
            z.object({ snapshot_id: z.literal(id), deleted_rows: z.int() }),
            result,
          );
          return () => update("已删除 " + removed.deleted_rows + " 行。");
        }}
      />
    );
  }
  return (
    <div className="ssp-actions">
      <Drawer
        trigger={<Button variant="ghost">详情</Button>}
        title="快照详情"
        description={id}
      >
        <dl>
          {[
            ["来源版本", r.source_version],
            ["数据格式版本", r.schema_version],
            ["已提交", r.submitted_rows],
            ["预期行数", r.expected_rows],
            ["已存行数", r.stored_rows],
            ["已撤回", r.purged_rows],
            ["重复行", r.duplicate_rows],
            ["预期校验和", r.expected_checksum],
            ["失败原因", r.failure_reason],
            ["创建时间", r.created_at],
            ["更新时间", r.updated_at],
          ].map(([label, value]) => (
            <div className="my-3" key={label}>
              <dt className="muted">{label}</dt>
              <dd>{value ?? "—"}</dd>
            </div>
          ))}
        </dl>
      </Drawer>
      {!current &&
        r.status === "importing" &&
        action("verify", "校验", "核对已写入成员。")}
      {!current &&
        r.status === "verified" &&
        action("publish", "发布", "发布将立即切换在线受众解析快照。")}
      {!current &&
        ["importing", "verified", "failed"].includes(r.status) &&
        action("delete", "删除", "此操作不可撤销。")}
    </div>
  );
}
export function Revoke({ data, busy, update }: Controls) {
  return (
    <WriteDialog
      drawer
      trigger={<Button disabled={busy}>登记撤回</Button>}
      title="登记身份撤回"
      description="撤回会阻止后续匹配。请核对命名空间和密钥版本，仅输入伪名标识。"
      confirm="确认撤回"
      save={async (f) => {
        const result = parse(
          z.object({
            online_status: z.string(),
            physical_delete_status: z.string(),
          }),
          await request(internal + "identity:revoke", "POST", revokeBody(f)),
        );
        return () =>
          update(
            "撤回已受理 · 在线状态 " +
              result.online_status +
              " · 物理删除 " +
              result.physical_delete_status,
          );
      }}
    >
      <Field label="Namespace">
        <Select required name="namespace" defaultValue="">
          <option value="">请选择</option>
          {data.namespaces.map((n) => (
            <option key={n.id}>{n.id}</option>
          ))}
        </Select>
      </Field>
      <Field label="伪名标识" hint="64 位小写十六进制">
        <Input required type="password" autoComplete="off" name="token" />
      </Field>
      <Field label="密钥版本">
        <Input
          required
          name="version"
          type="number"
          defaultValue={1}
          min={1}
          max={65535}
        />
      </Field>
      <Field label="原因">
        <Select name="reason">
          <option value="user_request">用户请求</option>
          <option value="consent_withdrawn">撤回同意</option>
        </Select>
      </Field>
    </WriteDialog>
  );
}
