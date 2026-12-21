import { useState, type ReactElement, type ReactNode } from "react";
import * as Modal from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import { cn } from "./utils";
import { Button } from "./ui";
type OverlayProps = {
  title: string;
  description: string;
  trigger: ReactElement;
  children: ReactNode;
  drawer?: boolean;
  open?: boolean;
  onOpenChange?: (value: boolean) => void;
};
export function Dialog({
  title,
  description,
  trigger,
  children,
  drawer,
  open,
  onOpenChange,
}: OverlayProps) {
  return (
    <Modal.Root open={open} onOpenChange={onOpenChange}>
      <Modal.Trigger asChild>{trigger}</Modal.Trigger>
      <Modal.Overlay className="oa-backdrop" />
      <Modal.Content className={cn("oa-dialog", drawer && "oa-drawer")}>
        <div className="flex justify-between items-center gap-3">
          <Modal.Title>{title}</Modal.Title>
          <Modal.Close asChild>
            <Button aria-label="关闭" variant="ghost">
              <X />
            </Button>
          </Modal.Close>
        </div>
        <Modal.Description>{description}</Modal.Description>
        {children}
      </Modal.Content>
    </Modal.Root>
  );
}
export function Drawer(props: Omit<OverlayProps, "drawer">) {
  return <Dialog {...props} drawer />;
}
export function PublishDialog({
  name,
  version,
  onPublish,
}: {
  name: string;
  version: number;
  onPublish: () => Promise<void>;
}) {
  const [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false),
    [failed, setFailed] = useState(false);
  async function confirm() {
    if (busy) return;
    setBusy(true);
    setFailed(false);
    try {
      await onPublish();
      setOpen(false);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog
      title="确认发布"
      description={`即将发布 ${name} · v${version}。发布后会更新在线配置。`}
      trigger={<Button variant="primary">发布</Button>}
      open={open}
      onOpenChange={(next) => {
        if (!busy) {
          setOpen(next);
          setFailed(false);
        }
      }}
    >
      {failed && <p role="alert">发布未完成，请核对当前版本后重试。</p>}
      <div className="flex justify-end gap-3 mt-5">
        <Button disabled={busy} onClick={() => setOpen(false)}>
          取消
        </Button>
        <Button variant="primary" loading={busy} onClick={confirm}>
          {busy ? "发布中…" : "确认发布"}
        </Button>
      </div>
    </Dialog>
  );
}
