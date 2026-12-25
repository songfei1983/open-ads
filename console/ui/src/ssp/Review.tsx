import { WriteDialog } from "../components/WriteDialog";
import { Button, Field, Input, Select } from "../components/ui";
import { reviewCreative, type Creative, type Item } from "./api";
import type { Update } from "./Actions";

export type ReviewPair = {
  endpoint: Pick<Item, "id" | "name">;
  creative: Creative;
};

export function reviewLabel(state?: string) {
  if (state === "approved") return "已通过";
  if (state === "rejected") return "已拒绝";
  if (state === "pending") return "待审核";
  return state || "—";
}

export function ReviewCreative({
  endpoint,
  creative,
  update,
  refresh,
}: ReviewPair & {
  update: Update;
  refresh: () => Promise<void>;
}) {
  return (
    <WriteDialog
      title="审核素材"
      description={`${endpoint.name} · ${creative.creative_id}`}
      trigger={
        <Button variant="ghost" aria-label={"审核 " + creative.creative_id}>
          审核
        </Button>
      }
      confirm="提交审核"
      save={async (form) => {
        const decision = String(form.get("decision") ?? "");
        if (decision !== "approve" && decision !== "reject")
          throw Error("请选择审核结果。");
        const reviewer = String(form.get("reviewer") ?? "").trim();
        if (!reviewer) throw Error("审核人不能为空。");
        await reviewCreative(endpoint.id, creative.creative_id, {
          decision,
          reviewer,
          note: String(form.get("note") ?? "").trim(),
        });
        return async () => {
          await update(
            `创意 ${creative.creative_id.slice(0, 12)} 已${decision === "approve" ? "通过" : "拒绝"}，审核记录已写入。`,
          );
          await refresh();
        };
      }}
    >
      <Field label="审核结果">
        <Select name="decision" defaultValue="approve">
          <option value="approve">通过（进入竞价）</option>
          <option value="reject">拒绝（排除出竞价）</option>
        </Select>
      </Field>
      <Field label="审核人">
        <Input
          name="reviewer"
          required
          maxLength={128}
          placeholder="运营人员姓名"
        />
      </Field>
      <Field label="备注（可选）">
        <Input name="note" maxLength={512} placeholder="拒绝原因或审核依据" />
      </Field>
    </WriteDialog>
  );
}
