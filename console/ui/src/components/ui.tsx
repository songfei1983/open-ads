import {
  useId,
  useState,
  useEffect,
  type ComponentProps,
  type ReactNode,
  type ReactElement,
} from "react";
import { Slot } from "@radix-ui/react-slot";
import * as Hint from "@radix-ui/react-tooltip";
import * as Modal from "@radix-ui/react-dialog";
import { cva, type VariantProps } from "class-variance-authority";
import { X } from "lucide-react";
import { cn } from "./utils";

// Adapted from shadcn/ui new-york-v4/button (MIT, see LICENSE-shadcn.txt).
const variants = cva("oa-button", {
  variants: {
    variant: {
      default: "",
      primary: "oa-primary",
      destructive: "oa-destructive",
      ghost: "oa-ghost",
    },
  },
});
type ButtonProps = ComponentProps<"button"> &
  VariantProps<typeof variants> & { loading?: boolean };
export function Button({
  variant,
  loading,
  disabled,
  type = "button",
  className,
  ...props
}: ButtonProps) {
  return (
    <button
      type={type}
      data-slot="button"
      className={cn(variants({ variant }), className)}
      aria-busy={loading || undefined}
      disabled={disabled || loading}
      {...props}
    />
  );
}
export function Input(props: ComponentProps<"input">) {
  return <input data-slot="input" {...props} />;
}
export function Select(props: ComponentProps<"select">) {
  return <select data-slot="select" {...props} />;
}
export function Field({
  label,
  error,
  hint,
  children,
}: {
  label: string;
  error?: string;
  hint?: string;
  children: ReactElement;
}) {
  const id = useId();
  return (
    <div className="oa-field">
      <label htmlFor={id}>{label}</label>
      <Slot
        id={id}
        aria-invalid={!!error}
        aria-describedby={error || hint ? id + "-note" : undefined}
      >
        {children}
      </Slot>
      {error || hint ? (
        <small id={id + "-note"} role={error ? "alert" : undefined}>
          {error || hint}
        </small>
      ) : null}
    </div>
  );
}
export function Tooltip({
  label,
  children,
}: {
  label: string;
  children: ReactElement;
}) {
  return (
    <Hint.Provider delayDuration={200}>
      <Hint.Root>
        <Hint.Trigger asChild>{children}</Hint.Trigger>
        <Hint.Content className="oa-tip" sideOffset={6}>
          {label}
        </Hint.Content>
      </Hint.Root>
    </Hint.Provider>
  );
}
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
export function Alert({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <div role="alert" className="panel pad">
      <h2>{title}</h2>
      <p>{children}</p>
    </div>
  );
}
export function EmptyState({
  title,
  children,
}: {
  title: string;
  children?: ReactNode;
}) {
  return (
    <section className="panel pad">
      <h2>{title}</h2>
      {children && <p>{children}</p>}
    </section>
  );
}
export function Skeleton({ label }: { label: string }) {
  return (
    <div role="status" className="oa-skeleton">
      {label}
    </div>
  );
}
export function Toast({
  message,
  onDismiss,
}: {
  message: string;
  onDismiss: () => void;
}) {
  useEffect(() => {
    if (message) {
      const id = setTimeout(onDismiss, 4500);
      return () => clearTimeout(id);
    }
  }, [message, onDismiss]);
  return (
    <div role="status">
      {message && (
        <div className="oa-toast">
          {message}
          <Button aria-label="关闭通知" onClick={onDismiss} variant="ghost">
            <X />
          </Button>
        </div>
      )}
    </div>
  );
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
