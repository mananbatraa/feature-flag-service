import { useInfiniteQuery } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { api, type AuditQuery } from "../api/client";
import type { AuditEntry } from "../api/types";
import { Empty, ErrorBox, timeAgo } from "./ui";

/** Line diff of two JSON documents (LCS over pretty-printed lines). */
export function diffLines(before: string[], after: string[]): { left: { text: string; del: boolean }[]; right: { text: string; add: boolean }[] } {
  const m = before.length;
  const n = after.length;
  const lcs = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) for (let j = n - 1; j >= 0; j--) lcs[i]![j] = before[i] === after[j] ? lcs[i + 1]![j + 1]! + 1 : Math.max(lcs[i + 1]![j]!, lcs[i]![j + 1]!);
  const keepLeft = new Set<number>();
  const keepRight = new Set<number>();
  for (let i = 0, j = 0; i < m && j < n; ) {
    if (before[i] === after[j]) {
      keepLeft.add(i++);
      keepRight.add(j++);
    } else if (lcs[i + 1]![j]! >= lcs[i]![j + 1]!) i++;
    else j++;
  }
  return {
    left: before.map((text, i) => ({ text, del: !keepLeft.has(i) })),
    right: after.map((text, j) => ({ text, add: !keepRight.has(j) })),
  };
}

const pretty = (v: unknown) => (v === undefined || v === null ? [] : JSON.stringify(v, null, 2).split("\n"));

function Diff({ entry }: { entry: AuditEntry }) {
  const { left, right } = diffLines(pretty(entry.before), pretty(entry.after));
  if (left.length === 0 && right.length === 0) return <p className="small muted">No details recorded for this action.</p>;
  return (
    <div className="diff" data-testid="diff">
      <div>
        <div className="small muted">Before</div>
        <pre>{left.length ? left.map((l, i) => <span key={i} className={l.del ? "del" : undefined}>{l.text + "\n"}</span>) : "—"}</pre>
      </div>
      <div>
        <div className="small muted">After</div>
        <pre>{right.length ? right.map((l, i) => <span key={i} className={l.add ? "add" : undefined}>{l.text + "\n"}</span>) : "—"}</pre>
      </div>
    </div>
  );
}

const ACTION_LABELS: Record<string, string> = {
  "flag.create": "created the flag",
  "flag.update": "edited the flag",
  "flag.targeting": "changed targeting",
  "flag.turn_on": "turned the flag on",
  "flag.turn_off": "turned the flag off",
  "flag.schedule": "scheduled a change",
  "flag.unschedule": "cancelled a scheduled change",
  "flag.scheduled_change": "changed targeting on schedule",
  "flag.schedule_failed": "scheduled change failed",
  "flag.archive": "archived the flag",
  "flag.restore": "restored the flag",
  "flag.delete": "deleted the flag",
  "segment.create": "created the segment",
  "segment.update": "edited the segment",
  "segment.delete": "deleted the segment",
  "apikey.create": "created an SDK key",
  "apikey.revoke": "revoked an SDK key",
  "environment.create": "created the environment",
};

export function AuditList({ query, showResource = true }: { query: AuditQuery; showResource?: boolean }) {
  const [open, setOpen] = useState<number | null>(null);
  const q = useInfiniteQuery({
    queryKey: ["audit", query],
    queryFn: ({ pageParam }) => api.audit({ ...query, before: pageParam || undefined, limit: 25 }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextBefore || undefined,
  });
  const entries = q.data?.pages.flatMap((p) => p.items) ?? [];
  if (q.error) return <ErrorBox error={q.error} />;
  if (!q.isLoading && entries.length === 0) return <Empty>No changes recorded yet.</Empty>;
  return (
    <div>
      <table>
        <thead>
          <tr>
            <th>When</th>
            <th>Who</th>
            <th>What</th>
            {showResource && <th>Resource</th>}
            <th>Env</th>
          </tr>
        </thead>
        <tbody>
          {entries.map((e) => (
            <Fragment key={e.id}>
              <tr className="clickable" onClick={() => setOpen(open === e.id ? null : e.id)} data-testid="audit-row">
                <td className="small" title={new Date(e.at).toLocaleString()}>
                  {timeAgo(e.at)}
                </td>
                <td>{e.actor}</td>
                <td>
                  {ACTION_LABELS[e.action] ?? e.action}
                  {e.comment && <div className="small muted">“{e.comment}”</div>}
                </td>
                {showResource && (
                  <td>
                    <span className="small muted">{e.resourceType}</span> <code>{e.resourceKey}</code>
                  </td>
                )}
                <td className="small">{e.env || "all"}</td>
              </tr>
              {open === e.id && (
                <tr>
                  <td colSpan={showResource ? 5 : 4}>
                    <Diff entry={e} />
                  </td>
                </tr>
              )}
            </Fragment>
          ))}
        </tbody>
      </table>
      {q.hasNextPage && (
        <div style={{ padding: 10 }}>
          <button onClick={() => q.fetchNextPage()} disabled={q.isFetchingNextPage}>
            Load older changes
          </button>
        </div>
      )}
    </div>
  );
}
