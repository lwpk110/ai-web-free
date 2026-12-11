import React, { useEffect, useRef, useState } from "react";
import { MoreHorizontal } from "lucide-react";

export interface StudioMenuItem {
  id: string;
  label: string;
  icon?: React.ReactNode;
  onClick?: () => void;
  href?: string;
  target?: string;
  rel?: string;
  danger?: boolean;
  disabled?: boolean;
  dividerBefore?: boolean;
  hint?: string;
}

export interface StudioMoreMenuProps {
  items: StudioMenuItem[];
  triggerLabel?: string;
  disabled?: boolean;
  className?: string;
}

export const StudioMoreMenu: React.FC<StudioMoreMenuProps> = ({
  items,
  triggerLabel = "更多",
  disabled = false,
  className = "",
}) => {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  if (items.length === 0) return null;

  return (
    <div ref={rootRef} className={`relative inline-flex ${className}`}>
      <button
        type="button"
        disabled={disabled}
        onClick={() => setOpen((prev) => !prev)}
        aria-haspopup="menu"
        aria-expanded={open}
        className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-surface z-ghost-btn text-xs font-medium cursor-pointer disabled:opacity-45"
      >
        <span>{triggerLabel}</span>
        <MoreHorizontal size={13} />
      </button>

      {open && (
        <div
          role="menu"
          className="absolute right-0 bottom-full mb-1.5 min-w-[184px] p-1 rounded-xl p-surface z-30 shadow-xl"
        >
          {items.map((item) => (
            <React.Fragment key={item.id}>
              {item.dividerBefore && <div className="my-1 border-t z-border" />}
              {item.href ? (
                <a
                  role="menuitem"
                  href={item.href}
                  target={item.target || "_blank"}
                  rel={item.rel || "noreferrer"}
                  onClick={() => setOpen(false)}
                  className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-xs transition-colors ${
                    item.danger
                      ? "hover:bg-red-500/10"
                      : "z-text z-ghost-btn"
                  }`}
                  style={item.danger ? { color: "var(--pill-danger-text)" } : undefined}
                >
                  {item.icon && <span className="shrink-0 opacity-85">{item.icon}</span>}
                  <span className="flex-1 truncate text-left">{item.label}</span>
                  {item.hint && (
                    <span className="text-[10px] z-text-muted shrink-0">{item.hint}</span>
                  )}
                </a>
              ) : (
                <button
                  type="button"
                  role="menuitem"
                  disabled={item.disabled}
                  onClick={() => {
                    setOpen(false);
                    item.onClick?.();
                  }}
                  className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-xs cursor-pointer transition-colors disabled:opacity-45 disabled:cursor-not-allowed ${
                    item.danger
                      ? "hover:bg-red-500/10"
                      : "z-text z-ghost-btn"
                  }`}
                  style={item.danger ? { color: "var(--pill-danger-text)" } : undefined}
                >
                  {item.icon && <span className="shrink-0 opacity-85">{item.icon}</span>}
                  <span className="flex-1 truncate text-left">{item.label}</span>
                  {item.hint && (
                    <span className="text-[10px] z-text-muted shrink-0">{item.hint}</span>
                  )}
                </button>
              )}
            </React.Fragment>
          ))}
        </div>
      )}
    </div>
  );
};
