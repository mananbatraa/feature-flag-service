import { useState } from "react";
import type { UsageBucket, Variation, VariationCount } from "../api/types";
import { bucketLabel, bucketTotal, bySeries, formatCount, niceMax, seriesOf } from "../lib/usage";

/** Stacked columns: evaluations per hour or day, split by variation served.
 * `totals` decides which series exist, so the legend covers every bar. */
export function UsageChart({ series, totals, variations, interval }: { series: UsageBucket[]; totals: VariationCount[]; variations: Variation[]; interval: "hour" | "day" }) {
  const [active, setActive] = useState<number | null>(null);
  const keys = seriesOf(totals, variations);
  const max = niceMax(Math.max(...series.map(bucketTotal)));
  const every = Math.ceil(series.length / 8);
  return (
    <figure className="usage-chart" aria-label={`Evaluations per ${interval} by variation`}>
      {keys.length > 1 && (
        <figcaption className="row small usage-legend">
          {keys.map((k) => (
            <span key={k.id} className="row" style={{ gap: 6 }}>
              <span className="usage-swatch" style={{ background: k.color }} />
              {k.label}
            </span>
          ))}
        </figcaption>
      )}
      <div className="usage-plot">
        {[max, max / 2, 0].map((t) => (
          <div key={t} className="usage-grid" style={{ bottom: `${(t / max) * 100}%` }}>
            <span>{formatCount(t)}</span>
          </div>
        ))}
        <div className="usage-columns">
          {series.map((b, i) => {
            const total = bucketTotal(b);
            const counts = bySeries(b.counts);
            const shown = keys.filter((k) => counts.has(k.id));
            const label = bucketLabel(b.start, interval);
            return (
              <div
                key={b.start}
                className="usage-column"
                role="img"
                tabIndex={0}
                aria-label={`${label}: ${total === 0 ? "none" : shown.map((k) => `${k.label} ${formatCount(counts.get(k.id)!)}`).join(", ")}`}
                onPointerEnter={() => setActive(i)}
                onPointerLeave={() => setActive(null)}
                onFocus={() => setActive(i)}
                onBlur={() => setActive(null)}
              >
                {total > 0 && (
                  <div className="usage-bar" style={{ height: `${(total / max) * 100}%` }}>
                    {/* Reversed: the first series sits on the baseline. */}
                    {[...shown].reverse().map((k) => (
                      <span key={k.id} style={{ flexGrow: counts.get(k.id)!, background: k.color }} />
                    ))}
                  </div>
                )}
                {i % every === 0 && <span className="usage-tick">{label}</span>}
                {active === i && (
                  <div className={`usage-tip ${i > series.length / 2 ? "left" : ""}`} role="presentation">
                    <div className="muted">{label}</div>
                    {total === 0 && <div>No evaluations</div>}
                    {shown.map((k) => (
                      <div key={k.id} className="row" style={{ gap: 6, flexWrap: "nowrap" }}>
                        <span className="usage-key" style={{ background: k.color }} />
                        <strong>{formatCount(counts.get(k.id)!)}</strong>
                        <span className="muted">{k.label}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </div>
    </figure>
  );
}
