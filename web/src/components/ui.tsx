import { useEffect, useRef, type ReactNode } from "react";
import { ApiError } from "../api/client";
import type { Environment } from "../api/types";
import { FormError } from "../lib/targeting";

export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} className="switch" disabled={disabled} onClick={() => onChange(!checked)} />
  );
}

export function EnvDot({ env }: { env: Pick<Environment, "color"> | undefined }) {
  return <span className="dot" style={{ background: env?.color || "#9ca3af" }} />;
}

/** Shows an API or form error, with field-level problems when present. */
export function ErrorBox({ error }: { error: unknown }) {
  if (!error) return null;
  const problems = error instanceof ApiError || error instanceof FormError ? error.problems : [];
  let message = error instanceof Error ? error.message : String(error);
  if (error instanceof ApiError && error.isStale) message = "Someone else changed this since you opened it. Reload to see their changes, then re-apply yours.";
  if (problems.length > 0) message = "Please fix the following:";
  return (
    <div className="error" role="alert">
      {message}
      {problems.length > 0 && (
        <ul>
          {problems.map((p, i) => (
            <li key={i}>
              <code>{p.field}</code>: {p.message}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** A modal built on <dialog>, opened while mounted. */
export function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) {
      if (typeof d.showModal === "function") d.showModal();
      else d.setAttribute("open", "");
    }
  }, []);
  return (
    <dialog ref={ref} aria-label={title} onCancel={(e) => (e.preventDefault(), onClose())}>
      <div className="dialog-body">
        <h2>{title}</h2>
        {children}
      </div>
    </dialog>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}

export function timeAgo(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}
