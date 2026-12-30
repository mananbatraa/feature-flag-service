import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState, type CSSProperties, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { api } from "../api/client";
import type { Flag, FlagUsageSummary, Kind, ScheduledChange, Variation } from "../api/types";
import { EnvDot, ErrorBox, Empty, Modal, Switch, timeAgo } from "../components/ui";
import { USAGE_POLL_MS } from "../components/UsageTab";
import { describeChange, timeUntil } from "../lib/schedule";
import { describeServe, slug, sortFlags, splitList, type FlagSort, type FlagSortKey } from "../lib/targeting";
import { formatCount, isRemovalCandidate, STATUS_LABEL } from "../lib/usage";
import { usePollInterval } from "../live";
import { useEnv } from "../state";

export function FlagsPage() {
  const { env, envs } = useEnv();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [search, setSearch] = useState("");
  const [tag, setTag] = useState("");
  const [archived, setArchived] = useState(false);
  const [creating, setCreating] = useState(false);
  const [sort, setSort] = useState<FlagSort>(loadSort);
  const poll = usePollInterval();
  const { data: flags = [], isLoading, error } = useQuery({ queryKey: ["flags", archived], queryFn: () => api.flags(archived), refetchInterval: poll });

  const [cleanup, setCleanup] = useState(false);
  const usageQuery = useQuery({ queryKey: ["usage", "env", env], queryFn: () => api.envUsage(env), enabled: env !== "", refetchInterval: USAGE_POLL_MS });
  const usage = useMemo(() => new Map((usageQuery.data?.items ?? []).map((u) => [u.flag, u])), [usageQuery.data]);

  const { data: scheduled = [] } = useQuery({ queryKey: ["schedule", "env", env], queryFn: () => api.envSchedule(env), enabled: env !== "", refetchInterval: poll });
  // The next change per flag: the list is in running order.
  const nextChange = useMemo(() => {
    const m = new Map<string, ScheduledChange>();
    for (const c of scheduled) if (!m.has(c.flag)) m.set(c.flag, c);
    return m;
  }, [scheduled]);

  const toggle = useMutation({
    mutationFn: ({ key, enabled }: { key: string; enabled: boolean }) => api.toggle(key, env, enabled),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["flags"] }),
  });

  const tags = useMemo(() => [...new Set(flags.flatMap((f) => f.tags ?? []))].sort(), [flags]);
  const shown = sortFlags(
    flags.filter((f) => {
      const q = search.trim().toLowerCase();
      if (q && !f.key.includes(q) && !f.name.toLowerCase().includes(q) && !f.description.toLowerCase().includes(q)) return false;
      if (cleanup && !archived && !isRemovalCandidate(usage.get(f.key)?.status)) return false;
      return !tag || (f.tags ?? []).includes(tag);
    }),
    sort,
    env,
  );
  const changeSort = (by: FlagSortKey) => {
    const next: FlagSort = { by, dir: sort.by === by && sort.dir === "asc" ? "desc" : sort.by === by ? "asc" : by === "updated" ? "desc" : "asc" };
    setSort(next);
    try {
      localStorage.setItem(SORT_STORAGE_KEY, JSON.stringify(next));
    } catch {
      /* storage unavailable: keep the order for this page view only */
    }
  };

  return (
    <div className="stack">
      <div className="row">
        <h1 className="grow">Flags</h1>
        <button className="primary" onClick={() => setCreating(true)}>
          New flag
        </button>
      </div>
      <div className="row">
        <input aria-label="Search flags" placeholder="Search by key, name or description" value={search} onChange={(e) => setSearch(e.target.value)} style={{ minWidth: 280 }} />
        <select aria-label="Filter by tag" value={tag} onChange={(e) => setTag(e.target.value)}>
          <option value="">All tags</option>
          {tags.map((t) => (
            <option key={t}>{t}</option>
          ))}
        </select>
        {!archived && (
          <label className="row small muted" title={`Flags not evaluated in ${env} in the last 7 days, or serving everyone the same value`}>
            <input type="checkbox" checked={cleanup} onChange={(e) => setCleanup(e.target.checked)} /> Removal candidates
          </label>
        )}
        <label className="row small muted">
          <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} /> Show archived
        </label>
      </div>
      <ErrorBox error={error ?? toggle.error ?? usageQuery.error} />
      <div className="panel" style={{ padding: 0 }}>
        {isLoading ? (
          <Empty>Loading…</Empty>
        ) : shown.length === 0 ? (
          <Empty>{flags.length === 0 ? "No flags yet. Create your first one." : "No flags match."}</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <SortHeader label="Flag" by="name" sort={sort} onSort={changeSort} />
                <th>Serving in {env}</th>
                <th>Environments</th>
                <th>Evaluations (7d)</th>
                <SortHeader label="Updated" by="updated" sort={sort} onSort={changeSort} />
                {archived ? <th style={{ width: 70 }} /> : <SortHeader label="On" by="status" sort={sort} onSort={changeSort} style={{ width: 70 }} />}
              </tr>
            </thead>
            <tbody>
              {shown.map((f) => {
                const c = f.environments[env];
                const next = archived ? undefined : nextChange.get(f.key);
                return (
                  <tr key={f.key} className="clickable" onClick={() => navigate(`/flags/${f.key}`)}>
                    <td>
                      <Link to={`/flags/${f.key}`} onClick={(e) => e.stopPropagation()}>
                        <strong>{f.name}</strong>
                      </Link>
                      <div className="small muted">
                        <code>{f.key}</code> · {f.kind} {(f.tags ?? []).map((t) => <span key={t} className="tag">{t}</span>)}
                      </div>
                    </td>
                    <td className="small">{c ? (c.enabled ? describeServe(c.fallthrough, f.variations) + ((c.rules ?? []).length ? ` (+${(c.rules ?? []).length} rules)` : "") : <span className="muted">off</span>) : "—"}
                      {next && (
                        <div className="muted" data-testid="next-change" title={new Date(next.runAt).toLocaleString()}>
                          {describeChange(next, f.variations)} {timeUntil(next.runAt)}
                        </div>
                      )}
                    </td>
                    <td>
                      <div className="row" style={{ gap: 10 }}>
                        {envs.map((e) => (
                          <span key={e.key} className="row small" style={{ gap: 4 }} title={`${e.name}: ${f.environments[e.key]?.enabled ? "on" : "off"}`}>
                            <EnvDot env={e} />
                            <span className={f.environments[e.key]?.enabled ? "" : "muted"}>{f.environments[e.key]?.enabled ? "on" : "off"}</span>
                          </span>
                        ))}
                      </div>
                    </td>
                    <td className="small">
                      <UsageCell usage={usage.get(f.key)} archived={archived} />
                    </td>
                    <td className="small muted">{timeAgo(c?.updatedAt ?? f.updatedAt)}</td>
                    <td onClick={(e) => e.stopPropagation()}>
                      {!archived && c && (
                        <Switch label={`Toggle ${f.key} in ${env}`} checked={c.enabled} disabled={toggle.isPending} onChange={(enabled) => toggle.mutate({ key: f.key, enabled })} />
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
      {creating && (
        <CreateFlagDialog
          onClose={() => setCreating(false)}
          onCreated={(f) => {
            setCreating(false);
            qc.invalidateQueries({ queryKey: ["flags"] });
            navigate(`/flags/${f.key}`);
          }}
        />
      )}
    </div>
  );
}

function UsageCell({ usage, archived }: { usage: FlagUsageSummary | undefined; archived: boolean }) {
  if (!usage) return <span className="muted">…</span>;
  const pill = archived ? (usage.total > 0 ? "Still in code" : "") : isRemovalCandidate(usage.status) ? STATUS_LABEL[usage.status] : "";
  return (
    <>
      {usage.status === "unknown" || usage.status === "new" ? <span className="muted">{STATUS_LABEL[usage.status]}</span> : formatCount(usage.total)}
      {pill && <span className="pill candidate">{pill}</span>}
      {usage.lastEvaluatedAt && <div className="muted">{timeAgo(usage.lastEvaluatedAt)}</div>}
    </>
  );
}

const SORT_STORAGE_KEY = "ffs.flagSort";
const SORT_KEYS: FlagSortKey[] = ["name", "key", "updated", "status"];

function loadSort(): FlagSort {
  try {
    const v = JSON.parse(localStorage.getItem(SORT_STORAGE_KEY) ?? "null") as Partial<FlagSort> | null;
    if (v && SORT_KEYS.includes(v.by as FlagSortKey) && (v.dir === "asc" || v.dir === "desc")) return v as FlagSort;
  } catch {
    /* ignore corrupt or unavailable storage */
  }
  return { by: "name", dir: "asc" };
}

/** A column header that sorts the table; announces its state via aria-sort. */
function SortHeader({ label, by, sort, onSort, style }: { label: string; by: FlagSortKey; sort: FlagSort; onSort: (by: FlagSortKey) => void; style?: CSSProperties }) {
  const active = sort.by === by;
  return (
    <th aria-sort={active ? (sort.dir === "asc" ? "ascending" : "descending") : "none"} style={style}>
      <button type="button" className="link sort" onClick={() => onSort(by)}>
        {label}
        <span aria-hidden="true" className={active ? "" : "muted"}>
          {active ? (sort.dir === "asc" ? " ▲" : " ▼") : " ↕"}
        </span>
      </button>
    </th>
  );
}

export function parseVariationValue(kind: Kind, text: string): Variation["value"] {
  if (kind === "string") return text;
  if (kind === "number") return Number(text);
  return JSON.parse(text) as Variation["value"];
}

function CreateFlagDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (f: Flag) => void }) {
  const [name, setName] = useState("");
  const [key, setKey] = useState("");
  const [keyTouched, setKeyTouched] = useState(false);
  const [kind, setKind] = useState<Kind>("boolean");
  const [description, setDescription] = useState("");
  const [tags, setTags] = useState("");
  const [values, setValues] = useState(["", ""]);
  const [error, setError] = useState<unknown>(null);
  const create = useMutation({ mutationFn: api.createFlag, onSuccess: onCreated, onError: setError });

  function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    let variations: Variation[] | undefined;
    if (kind !== "boolean") {
      try {
        variations = values.map((v) => ({ value: parseVariationValue(kind, v) }));
      } catch {
        setError(new Error("Each JSON variation must be valid JSON."));
        return;
      }
    }
    create.mutate({ key: key || slug(name), name, description, kind, variations, tags: splitList(tags) });
  }

  return (
    <Modal title="New flag" onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <label className="field">
          Name
          <input
            autoFocus
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              if (!keyTouched) setKey(slug(e.target.value));
            }}
          />
        </label>
        <label className="field">
          Key (used in code)
          <input
            value={key}
            onChange={(e) => {
              setKeyTouched(true);
              setKey(e.target.value);
            }}
            className="mono"
          />
        </label>
        <label className="field">
          Description
          <input value={description} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <div className="row">
          <label className="field">
            Kind
            <select value={kind} onChange={(e) => setKind(e.target.value as Kind)}>
              <option value="boolean">Boolean</option>
              <option value="string">String</option>
              <option value="number">Number</option>
              <option value="json">JSON</option>
            </select>
          </label>
          <label className="field grow">
            Tags (comma separated)
            <input value={tags} onChange={(e) => setTags(e.target.value)} />
          </label>
        </div>
        {kind !== "boolean" && (
          <div className="stack" style={{ gap: 6 }}>
            <span className="small muted">Variations</span>
            {values.map((v, i) => (
              <div className="row" key={i}>
                <input
                  aria-label={`Variation ${i + 1}`}
                  className="grow mono"
                  value={v}
                  placeholder={kind === "json" ? '{"limit": 10}' : kind === "number" ? "10" : "value"}
                  onChange={(e) => setValues(values.map((x, j) => (j === i ? e.target.value : x)))}
                />
                {values.length > 2 && (
                  <button type="button" className="link" onClick={() => setValues(values.filter((_, j) => j !== i))}>
                    Remove
                  </button>
                )}
              </div>
            ))}
            <div>
              <button type="button" className="link" onClick={() => setValues([...values, ""])}>
                + Add variation
              </button>
            </div>
          </div>
        )}
        <ErrorBox error={error} />
        <div className="dialog-actions">
          <button type="button" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="primary" disabled={create.isPending || (!key && !name)}>
            Create flag
          </button>
        </div>
      </form>
    </Modal>
  );
}
