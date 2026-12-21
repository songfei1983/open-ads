export const views = {
  payable: {
    title: "SSP 应付账本",
    path: "ssp/admin/v1/publisher-payable",
    note: "核对媒体侧的曝光应付与冲销。通知进度可在 Outbox 查看。",
  },
  spend: {
    title: "DSP 消耗账本",
    path: "dsp/admin/v1/spend-ledger",
    note: "核对广告主侧的扣费与冲销。若消耗尚未入账，请先检查计费通知。",
  },
  outbox: {
    title: "Outbox 投递",
    path: "ssp/admin/v1/billable-outbox",
    note: "查看 SSP 向 DSP 发送计费通知的进度。通知金额不代表已入账消耗。",
  },
} as const;
export type View = keyof typeof views;
export function ledgerView(search: string): View {
  const key = new URLSearchParams(search).get("view");
  return key && Object.hasOwn(views, key) ? (key as View) : "payable";
}
