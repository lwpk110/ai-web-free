import { useLayoutEffect, useRef, type ReactNode } from "react";
import { X } from "lucide-react";

export function ChatDialog({
  title,
  close,
  children,
  variant = "",
}: {
  title: string;
  close: () => void;
  children: ReactNode;
  variant?: "drawer" | "details" | "compact" | "agents" | "workbench" | "";
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    dialog.querySelector<HTMLElement>("[data-initial]")?.focus();
    const viewport = window.visualViewport;
    const place = () => {
      if (!viewport || viewport.scale !== 1) return;
      // 软键盘可能只缩小可视视口，居中对话框需要跟随它移动。
      dialog.style.top = viewport.offsetTop + "px";
      dialog.style.bottom = Math.max(0, window.innerHeight - viewport.offsetTop - viewport.height) + "px";
      dialog.style.maxHeight = viewport.height * (variant === "drawer" || variant === "details" ? 1 : 0.9) + "px";
    };
    place();
    viewport?.addEventListener("resize", place);
    viewport?.addEventListener("scroll", place);
    return () => {
      viewport?.removeEventListener("resize", place);
      viewport?.removeEventListener("scroll", place);
      dialog.close();
    };
  }, [variant]);
  return (
    <dialog
      aria-label={title}
      ref={ref}
      onCancel={(event) => { event.preventDefault(); close(); }}
      className={"chat-dialog " + variant}
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      <div className="chat-dialog-body">
        <div className="flex items-center gap-2 mb-3">
          <h2 className="flex-1 truncate text-[15px] font-semibold" title={title}>
            {title}
          </h2>
          <button type="button" aria-label="关闭" onClick={close} className="chat-icon">
            <X size={17} />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}
