import type { Variation } from "../api/types";
import { variationLabel, type ServeForm } from "../lib/targeting";

const COLORS = ["#4f46e5", "#f59e0b", "#10b981", "#ef4444", "#8b5cf6", "#06b6d4"];

export function ServeEditor({ serve, onChange, variations, label }: { serve: ServeForm; onChange: (s: ServeForm) => void; variations: Variation[]; label: string }) {
  const total = serve.percents.reduce((a, p) => a + (Number.parseFloat(p) || 0), 0);
  return (
    <div className="serve">
      <span className="small muted">Serve</span>
      <select
        aria-label={`${label}: serve`}
        value={serve.mode === "rollout" ? "rollout" : String(serve.variation)}
        onChange={(e) => onChange(e.target.value === "rollout" ? { ...serve, mode: "rollout" } : { ...serve, mode: "variation", variation: Number(e.target.value) })}
      >
        {variations.map((v, i) => (
          <option key={i} value={i}>
            {variationLabel(v, i)}
          </option>
        ))}
        <option value="rollout">a percentage rollout</option>
      </select>
      {serve.mode === "rollout" && (
        <>
          {variations.map((v, i) => (
            <label key={i} className="row small" style={{ gap: 4 }}>
              <span className="dot" style={{ background: COLORS[i % COLORS.length] }} />
              {variationLabel(v, i)}
              <input
                aria-label={`${label}: percent for ${variationLabel(v, i)}`}
                className="percent"
                inputMode="decimal"
                value={serve.percents[i] ?? "0"}
                onChange={(e) => onChange({ ...serve, percents: serve.percents.map((p, j) => (j === i ? e.target.value : p)) })}
              />
              %
            </label>
          ))}
          <div className="rollout-bar" aria-hidden>
            {serve.percents.map((p, i) => (
              <div key={i} style={{ width: `${Math.max(0, Number.parseFloat(p) || 0)}%`, background: COLORS[i % COLORS.length] }} />
            ))}
          </div>
          <span className={`small ${Math.abs(total - 100) < 0.0005 ? "muted" : ""}`} style={{ color: Math.abs(total - 100) < 0.0005 ? undefined : "var(--danger)" }}>
            {Math.round(total * 1000) / 1000}%
          </span>
          <input aria-label={`${label}: bucket by`} placeholder="bucket by: key" value={serve.bucketBy} onChange={(e) => onChange({ ...serve, bucketBy: e.target.value })} style={{ width: 130 }} />
        </>
      )}
    </div>
  );
}
