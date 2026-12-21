import { PublishDialog, Dialog, Drawer } from "@/components/overlays";
import { useState, useCallback } from "react";
import { createRoot } from "react-dom/client";
import { Sun, Moon, Layers } from "lucide-react";
import {
  Button,
  Select,
  Field,
  Input,
  Tooltip,
  Skeleton,
  Toast,
  Alert,
  EmptyState,
} from "@/components/ui";
import {
  DataTable,
  StatusBadge,
  ResourceID,
  MoneyDisplay,
  MetricCard,
} from "@/components/data";
import "@/style.css";
import "./style.css";

const states = ["已发布", "草稿", "已暂停", "发布失败", "处理中"] as const;
const rows = Array.from({ length: 12 }, (_, i) => ({
  id: "plc-" + String(12 - i).padStart(2, "0"),
  name:
    ["首页横幅", "文章插屏", "移动端底栏"][i % 3] +
    " " +
    String(i + 1).padStart(2, "0"),
  status: states[i % 5],
  cost: BigInt(i + 1) * 4200n,
}));
function Gallery() {
  const [light, setLight] = useState(false),
    [message, setMessage] = useState(""),
    [fail, setFail] = useState(false),
    [name, setName] = useState("");
  const clear = useCallback(() => setMessage(""), []);
  return (
    <div className={"app gallery" + (light ? " light" : "")}>
      <header>
        <Layers />
        Open Ads <span className="dot ml-auto">开发预览</span>
        <Button onClick={() => setLight(!light)}>
          {light ? <Moon /> : <Sun />}
          {light ? "切换深色" : "切换浅色"}
        </Button>
      </header>
      <main>
        <h1>组件预览</h1>
        <p>本地示例 · 所有操作均不写入服务</p>
        <section className="panel">
          <div className="stats">
            <MetricCard label="广告位" value="12" note="本地示例" />
            <MetricCard
              label="消耗"
              value={<MoneyDisplay micros={327600n} />}
              note="USD"
            />
            <MetricCard label="当前版本" value="v12" note="待发布" />
            <MetricCard label="成功率" value="—" note="暂无样本" />
          </div>
          <div className="pad demo-line">
            {states.map((s) => (
              <StatusBadge key={s} status={s} />
            ))}
            <ResourceID value="demo-0128" />
          </div>
        </section>
        <div className="demo-grid">
          <section className="panel pad">
            <h2>表单与验证</h2>
            <Field
              label="广告位名称"
              error={name.trim() ? "" : "请输入广告位名称"}
            >
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="例如首页横幅"
              />
            </Field>
            <Field label="尺寸" hint="宽度 × 高度，单位为像素">
              <Select>
                <option>728 × 90</option>
                <option>300 × 250</option>
              </Select>
            </Field>
            <div className="demo-line mt-4">
              <Button
                variant="primary"
                disabled={!name.trim()}
                onClick={() => setMessage("已保存示例")}
              >
                保存示例
              </Button>
              <Button disabled>不可用</Button>
              <Button loading>保存中…</Button>
            </div>
          </section>
          <section className="panel pad">
            <h2>操作与反馈</h2>
            <p>试用键盘 Tab、Enter 与 Esc，检查焦点位置。</p>
            <div className="demo-line my-4">
              <Drawer
                title="广告位详情"
                description="首页横幅 · 728 × 90"
                trigger={<Button>查看详情</Button>}
              >
                <div className="my-4">
                  <ResourceID value="demo-0128" />
                </div>
                <StatusBadge status="草稿" />
              </Drawer>
              <Dialog
                title="暂停投放"
                description="示例操作，不会改变真实投放状态。"
                trigger={<Button variant="destructive">暂停</Button>}
              >
                <p>按 Esc 退出。</p>
              </Dialog>
              <PublishDialog
                name="首页横幅"
                version={12}
                onPublish={async () => {
                  if (fail) throw Error();
                  setMessage("示例已发布");
                }}
              />
              <Tooltip label="仅可发布已校验的版本">
                <Button variant="ghost">发布说明</Button>
              </Tooltip>
            </div>
            <label className="flex gap-2 mb-4">
              <input
                type="checkbox"
                checked={fail}
                onChange={(e) => setFail(e.target.checked)}
              />
              模拟发布失败
            </label>
            <Skeleton label="正在加载资源…" />
          </section>
        </div>
        <section className="panel">
          <h2 className="pad">资源表格</h2>
          <DataTable
            pin
            data={rows}
            rowId={(r) => r.id}
            pageSize={5}
            label="广告位"
            columns={[
              { accessorKey: "name", header: "广告位名称" },
              { accessorKey: "id", header: "资源 ID" },
              {
                accessorKey: "status",
                header: "状态",
                cell: (c) => <StatusBadge status={c.row.original.status} />,
              },
              {
                accessorKey: "cost",
                header: "消耗 (USD)",
                sortingFn: "basic",
                cell: (c) => <MoneyDisplay micros={c.row.original.cost} />,
              },
            ]}
          />
        </section>
        <div className="demo-grid">
          <EmptyState title="暂无记录">更改筛选条件后再试。</EmptyState>
          <Alert title="版本冲突">请刷新并确认当前版本。</Alert>
        </div>
        <Toast message={message} onDismiss={clear} />
      </main>
    </div>
  );
}
createRoot(document.getElementById("root")!).render(<Gallery />);
