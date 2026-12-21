import { useRef, useState, type ReactElement, type ReactNode } from "react";
import { Button } from "./ui";
import { Dialog } from "./overlays";
export function WriteDialog({
  title,
  description,
  trigger,
  confirm,
  save,
  children,
  drawer = false,
}: {
  title: string;
  description: string;
  trigger: ReactElement;
  confirm: string;
  save: (f: FormData) => Promise<() => Promise<void>>;
  children?: ReactNode;
  drawer?: boolean;
}) {
  const [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [dirty, setDirty] = useState(false),
    [discard, setDiscard] = useState(false);
  const lock = useRef(false);
  function change(next: boolean) {
    if (lock.current) return;
    if (!next && dirty) {
      setDiscard(true);
      return;
    }
    setDiscard(false);
    setDirty(false);
    setError("");
    setOpen(next);
  }
  return (
    <Dialog
      title={title}
      description={description}
      trigger={trigger}
      drawer={drawer}
      open={open}
      onOpenChange={change}
    >
      <form
        className="ssp-form"
        onChange={() => {
          setDirty(true);
          setDiscard(false);
        }}
        onSubmit={async (e) => {
          e.preventDefault();
          if (lock.current || discard) return;
          lock.current = true;
          setBusy(true);
          setError("");
          let refresh;
          try {
            refresh = await save(new FormData(e.currentTarget));
            setOpen(false);
            setDirty(false);
          } catch (err) {
            setError(
              err instanceof Error ? err.message : "操作失败，请核对服务状态。",
            );
          } finally {
            lock.current = false;
            setBusy(false);
          }
          if (refresh) await refresh();
        }}
      >
        {children}
        {error && <p role="alert">{error}</p>}
        {discard ? (
          <>
            <p role="alert">有尚未保存的更改。要放弃吗？</p>
            <div className="ssp-actions">
              <Button onClick={() => setDiscard(false)}>继续编辑</Button>
              <Button
                variant="destructive"
                onClick={() => {
                  setDirty(false);
                  setOpen(false);
                }}
              >
                放弃更改
              </Button>
            </div>
          </>
        ) : (
          <div className="ssp-actions">
            <Button disabled={busy} onClick={() => change(false)}>
              取消
            </Button>
            <Button type="submit" loading={busy} variant="primary">
              {busy ? "提交中…" : confirm}
            </Button>
          </div>
        )}
      </form>
    </Dialog>
  );
}
