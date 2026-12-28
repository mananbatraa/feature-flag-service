import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import type { Flag } from "../api/types";
import { bySeries, explainStatus, formatCount, isRemovalCandidate, seriesOf, STATUS_LABEL, windowLabel } from "../lib/usage";
import { Empty, ErrorBox, timeAgo } from "./ui";
import { UsageChart } from "./UsageChart";

export const USAGE_POLL_MS = 30_000;

export function UsageTab({ flag, env }: { flag: Flag; env: string }) {
  const [days, setDays] = useState(7);
  const { data, error, isPlaceholderData } = useQuery({
    queryKey: ["usage", "flag", flag.key, days],
    queryFn: () => api.flagUsage(flag.key, days),
    refetchInterval: USAGE_POLL_MS,
    placeholderData: keepPreviousData, // keep the old chart while another range loads
  });
  const u = data?.environments[env];
  if (error) return <ErrorBox error={error} />;
  if (!data || !u) return <p className="muted">Loading…</p>;
  const series = seriesOf(u.variations, flag.variations);
  const counts = bySeries(u.variations);
  const explanation = explainStatus(u.status, data.days, series[0]?.label ?? "");
  return (
    <div className="stack">
      <div className="row">
        <select aria-label="Time range" value={days} onChange={(e) => setDays(Number(e.target.value))}>
          {[1, 7, 30].map((d) => (
            <option key={d} value={d}>
              {windowLabel(d).replace(/^l/, "L")}
            </option>
          ))}
        </select>
        <span className={`pill ${u.status === "active" ? "on" : "off"}`} data-testid="usage-status">
          {STATUS_LABEL[u.status]}
        </span>
        <span className="small muted">{u.lastEvaluatedAt ? `Last evaluated ${timeAgo(u.lastEvaluatedAt)}` : "Never evaluated"}</span>
      </div>
      {explanation && !flag.archived && <div className={isRemovalCandidate(u.status) ? "notice" : "small muted"}>{explanation}</div>}
      <div className="panel" style={{ opacity: isPlaceholderData ? 0.5 : 1 }}>
        <h2>
          {formatCount(u.total)} evaluations in {env}, {windowLabel(data.days)}
        </h2>
        {u.total === 0 ? (
          <Empty>Nothing to show. SDKs report about once a minute.</Empty>
        ) : (
          <>
            <UsageChart series={u.series} totals={u.variations} variations={flag.variations} interval={data.interval} />
            <table>
              <thead>
                <tr>
                  <th>Served</th>
                  <th>Evaluations</th>
                  <th>Share</th>
                </tr>
              </thead>
              <tbody>
                {series.map((s) => (
                  <tr key={s.id} data-testid="usage-row">
                    <td>
                      <span className="row" style={{ gap: 6 }}>
                        <span className="usage-swatch" style={{ background: s.color }} />
                        {s.label}
                      </span>
                    </td>
                    <td>{counts.get(s.id)!.toLocaleString("en-US")}</td>
                    <td>{((counts.get(s.id)! / u.total) * 100).toFixed(1)}%</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </>
        )}
      </div>
    </div>
  );
}

/** Warns before archiving or deleting a flag that code still asks for. */
export function StillInUse({ flag }: { flag: Flag }) {
  const { data } = useQuery({ queryKey: ["usage", "flag", flag.key, 7], queryFn: () => api.flagUsage(flag.key, 7), refetchInterval: USAGE_POLL_MS });
  const used = Object.entries(data?.environments ?? {}).filter(([, u]) => u.total > 0);
  if (used.length === 0) return null;
  return (
    <div className="notice" data-testid="still-in-use">
      Code still asks for this flag: {used.map(([env, u]) => `${formatCount(u.total)} evaluations in ${env}`).join(", ")} in the last 7 days.{" "}
      {flag.archived ? "Those calls get the default value written in the code." : "After archiving, those calls will get the default value written in the code."}
    </div>
  );
}
