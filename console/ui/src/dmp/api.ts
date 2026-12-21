import { z } from "zod";
export const pages = {
  overview: [
    "受众总览",
    "从数据来源到成员快照，检查受众发布和撤回进度。无身份请求不会使用受众数据。",
  ],
  providers: [
    "数据提供方",
    "登记数据来源、许可版本与命名空间。创建后不能更换命名空间。",
  ],
  segments: [
    "受众定义",
    "定义标签并关联提供方。创建标签不会添加成员，成员关系来自已发布快照。",
  ],
  snapshots: [
    "快照管理",
    "导入后先校验行数、校验和及重复率。只有发布才会切换在线快照。",
  ],
  revocations: [
    "身份撤回",
    "撤回先阻止在线匹配，物理删除由保留策略推进。两项状态请分别核对。",
  ],
  retention: ["保留策略", "核对成员与事件的保留时间、物理删除期限和重复版本。"],
} as const;
export type Page = keyof typeof pages;
export const admin = "admin/v1/",
  internal = "internal/v1/",
  snapshots = internal + "snapshots",
  maintenance = admin + "maintenance/duplicate-versions";
const id = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/),
  key = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]*$/),
  text = z.string(),
  n = z.int().nonnegative();
const definition = z.object({ id, status: text, version: n.positive() });
const provider = definition.extend({
  display_name: text,
  namespace: text,
  license_version: text,
});
const segment = definition.extend({
  name: text,
  provider_id: id,
  description: text.optional(),
});
export type Provider = z.infer<typeof provider>;
export type Segment = z.infer<typeof segment>;
const snapshot = z.object({
  snapshot_id: key,
  provider_id: id,
  namespace: text,
  status: text,
  source_version: text,
  expected_rows: n,
  stored_rows: n,
  submitted_rows: n.optional(),
  duplicate_rows: n,
  purged_rows: n.optional(),
  failure_reason: text.optional(),
  expected_checksum: text.optional(),
  created_at: text,
  updated_at: text.optional(),
  schema_version: n.optional(),
});
export type Snapshot = z.infer<typeof snapshot>;
const revocation = z.object({
  revocation_id: key,
  online_status: text,
  physical_delete_status: text,
  gate_epoch: n,
  drained_lookup_count: n,
  updated_at: text,
  covered_key_versions: n.array().nullish(),
  status_version: n.optional(),
});
const policy = z.object({
  membership_retention_hours: z.number(),
  event_retention_hours: z.number(),
  physical_delete_sla_hours: z.number(),
  physical_delete_grace_hours: z.number(),
  membership_retention_ceiling: text,
  event_retention_ceiling: text,
  physical_delete_sla_ceiling: text,
});
export const duplicates = z.object({
  groups: z
    .array(
      z.object({
        resource_type: text,
        resource_id: text,
        version: n,
        rows: n,
        keeper_revision_id: text,
      }),
    )
    .nullish(),
  rows_to_delete: n,
  deleted_rows: n.optional(),
  dry_run: z.boolean(),
});
export async function request(
  path: string,
  method = "GET",
  body?: unknown,
  signal?: AbortSignal,
): Promise<unknown> {
  const r = await fetch("/api/dmp/" + path, {
    method,
    body: JSON.stringify(body),
    signal,
    cache: "no-store",
    credentials: "omit",
    redirect: "error",
    headers: { "Content-Type": "application/json" },
  }).catch(() => {
    throw Error("DMP 连接中断，请核对状态后再操作。");
  });
  if (!r.ok) {
    const reasons: Record<number, string> = {
      400: "参数无效",
      401: "认证失败",
      403: "权限不足",
      409: "版本或状态冲突，请刷新核对",
      422: "校验未通过",
      503: "服务不可用",
    };
    throw Error(
      "DMP " + (reasons[r.status] ?? "请求失败") + "（HTTP " + r.status + "）",
    );
  }
  const value = await r.json().catch(() => null);
  if (!value || typeof value !== "object")
    throw Error("DMP 响应无效，请核对状态，勿重复提交。");
  return value;
}
export function parse<T>(schema: z.ZodType<T>, v: unknown) {
  const result = schema.safeParse(v);
  if (!result.success)
    throw Error("DMP 数据格式异常，请核对服务版本与操作结果。");
  return result.data;
}
export async function load(page: Page, signal: AbortSignal) {
  async function list<T>(tabs: Page[], path: string, schema: z.ZodType<T>) {
    if (!tabs.includes(page)) return [];
    return parse(
      z.array(schema),
      await request(path, "GET", undefined, signal),
    );
  }
  const [
    providers,
    namespaces,
    segments,
    jobs,
    publications,
    revocations,
    retention,
    report,
  ] = await Promise.all([
    list(
      ["providers", "segments", "overview", "snapshots"],
      admin + "providers",
      provider,
    ),
    list(
      ["providers", "revocations"],
      admin + "namespaces",
      z.object({ id: text }),
    ),
    list(["segments", "overview", "snapshots"], admin + "segments", segment),
    list(["snapshots"], snapshots, snapshot),
    list(
      ["snapshots", "overview"],
      internal + "publications",
      z.object({ snapshot_id: key, provider_id: id, namespace: text }),
    ),
    list(
      ["overview", "revocations"],
      internal + "identity-revocations",
      revocation,
    ),
    page === "retention"
      ? request(internal + "retention:policy", "GET", undefined, signal).then(
          (v) => parse(policy, v),
        )
      : null,
    page === "retention"
      ? request(maintenance, "GET", undefined, signal)
          .then((v) => parse(duplicates, v))
          .catch(() => null)
      : null,
  ]);
  return {
    providers,
    namespaces,
    segments,
    jobs,
    publications,
    revocations,
    retention,
    report,
  };
}
export type Data = Awaited<ReturnType<typeof load>>;
export const field = (f: FormData, k: string) => String(f.get(k) ?? "").trim();
export function definitionBody(
  f: FormData,
  providerMode: boolean,
  row?: Provider | Segment,
) {
  const name = field(f, "name"),
    owner = field(f, "owner");
  const value = row ? { version: row.version } : { id: field(f, "id") };
  if (!row && !id.safeParse(field(f, "id")).success)
    throw Error(
      "ID 须以小写字母或数字开头，最多 64 位，仅允许小写字母、数字、点、短横线和下划线。",
    );
  if (!name || (!row && !owner)) throw Error("请填写名称并选择关联对象。");
  return {
    ...value,
    status: field(f, "status"),
    ...(providerMode
      ? {
          display_name: name,
          namespace: row && "namespace" in row ? row.namespace : owner,
          license_version: field(f, "license_version"),
        }
      : {
          name,
          provider_id: row && "provider_id" in row ? row.provider_id : owner,
          description: field(f, "description"),
        }),
  };
}
const token = z.string().regex(/^[0-9a-f]{64}$/),
  version = z.int().min(1).max(65535);
const member = z.strictObject({
  subject_token: token,
  subject_key_version: version,
  segment_ids: id.array().min(1).max(64),
});
export function prepare(
  f: FormData,
  data: Pick<Data, "providers" | "segments">,
) {
  const p = data.providers.find(
    (x) => x.id === field(f, "provider") && x.status === "active",
  );
  if (!p) throw Error("请选择启用的数据提供方。");
  const source_version = field(f, "source"),
    checksum = field(f, "checksum");
  if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$/.test(source_version))
    throw Error("来源版本格式无效。");
  if (checksum && !token.safeParse(checksum).success)
    throw Error("校验和须为 64 位小写十六进制。");
  let raw: unknown;
  try {
    raw = JSON.parse(field(f, "rows"));
  } catch {
    throw Error("成员行须为 JSON 数组。");
  }
  const result = member.array().min(1).max(1000).safeParse(raw);
  if (!result.success)
    throw Error(
      "请提供 1 至 1000 行有效成员，仅允许伪名标识、密钥版本和人群 ID。",
    );
  const rows = result.data;
  const allowed = new Set(
    data.segments
      .filter((s) => s.provider_id === p.id && s.status === "active")
      .map((s) => s.id),
  );
  for (const r of rows)
    if (
      new Set(r.segment_ids).size !== r.segment_ids.length ||
      r.segment_ids.some((s) => !allowed.has(s))
    )
      throw Error("每行人群须唯一、启用且属于当前提供方。");
  if (field(f, "expected") && Number(field(f, "expected")) !== rows.length)
    throw Error("预期行数与输入不一致。");
  return {
    rows,
    job: {
      provider_id: p.id,
      namespace: p.namespace,
      schema_version: 1,
      source_version,
      expected_rows: rows.length,
      expected_checksum: checksum || undefined,
    },
  };
}
export async function verify(job: string) {
  const r = parse(
    z.object({ snapshot_id: z.literal(job), status: text }),
    await request(snapshots + "/" + job + "/verify", "POST"),
  );
  return r.status === "verified"
    ? "校验通过，等待手动发布。"
    : "校验未通过，请检查快照详情。";
}
export async function importRows(f: FormData, data: Data) {
  const { job, rows } = prepare(f, data);
  const { snapshot_id } = parse(
    z.object({ snapshot_id: key }),
    await request(snapshots, "POST", job),
  );
  try {
    await request(snapshots + "/" + snapshot_id + "/rows", "POST", { rows });
  } catch {
    return (
      "快照 " +
      snapshot_id +
      " 已登记，成员写入未确认，请核对行数，勿重复导入。"
    );
  }
  try {
    return await verify(snapshot_id);
  } catch {
    return "成员已写入，校验未确认，请核对快照 " + snapshot_id + " 的状态。";
  }
}
export function revokeBody(f: FormData) {
  const t = field(f, "token"),
    v = Number(field(f, "version"));
  if (!token.safeParse(t).success || !version.safeParse(v).success)
    throw Error("请输入 64 位小写十六进制伪名标识和有效密钥版本。");
  return {
    namespace: field(f, "namespace"),
    subject_tokens: [{ token: t, key_version: v }],
    reason_code: field(f, "reason"),
  };
}
