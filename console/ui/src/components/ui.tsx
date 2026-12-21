import {
  useId,
  useEffect,
  type ComponentProps,
  type ReactNode,
  type ReactElement,
} from "react";
import { Slot } from "@radix-ui/react-slot";
import * as Hint from "@radix-ui/react-tooltip";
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
