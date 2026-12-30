import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { api } from "../api/client";
import type { Flag, Variation } from "../api/types";
import { AuditList } from "../components/AuditList";
import { ScheduleTab, useFlagSchedule } from "../components/ScheduleTab";
import { TargetingEditor } from "../components/TargetingEditor";
import { EnvDot, ErrorBox, Switch } from "../components/ui";
import { StillInUse, UsageTab } from "../components/UsageTab";
import { splitList, variationLabel } from "../lib/targeting";
import { usePollInterval } from "../live";
import { useEnv } from "../state";

type Tab = "targeting" | "schedule" | "usage" | "variations" | "settings" | "history";

export function FlagPage() {
  const { key = "" } = useParams();
  const { env, current } = useEnv();
  const qc = useQueryClient();
  const [tab, setTab] = useState<Tab>("targeting");
  const poll = usePollInterval();
  const scheduled = (useFlagSchedule(key).data?.pending ?? []).filter((c) => c.env === env).length;
  const { data: flag, error, isLoading } = useQuery({ queryKey: ["flag", key], queryFn: () => api.flag(key), refetchInterval: poll });
  const toggle = useMutation({
    mutationFn: (enabled: boolean) => api.toggle(key, env, enabled),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["flag", key] });
      qc.invalidateQueries({ queryKey: ["flags"] });
      qc.invalidateQueries({ queryKey: ["audit"] });
    },
  });

  if (isLoading) return <p className="muted">Loading…</p>;
  if (error || !flag) return <ErrorBox error={error ?? new Error("Flag not found")} />;
  const config = flag.environments[env];

  return (
    <div className="stack">
      <div className="small">
        <Link to="/">← All flags</Link>
      </div>
      <div className="row">
        <div className="grow">
          <h1>
            {flag.name} {flag.archived && <span className="pill off">archived</span>}
          </h1>
          <div className="small muted">
            <code>{flag.key}</code> · {flag.kind} · {flag.variations.length} variations {(flag.tags ?? []).map((t) => <span key={t} className="tag">{t}</span>)}
          </div>
          {flag.description && <p style={{ marginBottom: 0 }}>{flag.description}</p>}
        </div>
        {config && !flag.archived && (
          <div className="row panel" style={{ padding: "8px 12px" }}>
            <EnvDot env={current} />
            <span>{current?.name}</span>
            <Switch label={`Toggle in ${env}`} checked={config.enabled} disabled={toggle.isPending} onChange={(v) => toggle.mutate(v)} />
            <span className={`pill ${config.enabled ? "on" : "off"}`}>{config.enabled ? "On" : "Off"}</span>
          </div>
        )}
      </div>
      <ErrorBox error={toggle.error} />
      <div className="tabs" role="tablist">
        {(["targeting", "schedule", "usage", "variations", "settings", "history"] as Tab[]).map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}>
            {t[0]!.toUpperCase() + t.slice(1)}
            {t === "schedule" && scheduled > 0 && ` (${scheduled})`}
          </button>
        ))}
      </div>
      {tab === "targeting" && config && <TargetingEditor key={env} flag={flag} env={env} config={config} />}
      {tab === "schedule" && config && <ScheduleTab key={env} flag={flag} env={env} />}
      {tab === "usage" && <UsageTab flag={flag} env={env} />}
      {tab === "variations" && <VariationsTab flag={flag} />}
      {tab === "settings" && <SettingsTab flag={flag} />}
      {tab === "history" && (
        <div className="panel" style={{ padding: 0 }}>
          <AuditList query={{ resourceType: "flag", resourceKey: flag.key }} showResource={false} />
        </div>
      )}
    </div>
  );
}

function VariationsTab({ flag }: { flag: Flag }) {
  const qc = useQueryClient();
  const [vars, setVars] = useState(() => flag.variations.map((v) => ({ name: v.name ?? "", description: v.description ?? "", value: JSON.stringify(v.value) })));
  const [error, setError] = useState<unknown>(null);
  const [done, setDone] = useState(false);
  const save = useMutation({
    mutationFn: () => {
      let variations: Variation[];
      try {
        variations = vars.map((v) => ({ value: JSON.parse(v.value) as Variation["value"], name: v.name || undefined, description: v.description || undefined }));
      } catch {
        throw new Error("Each value must be valid JSON (strings need quotes).");
      }
      return api.updateFlag(flag.key, { variations });
    },
    onSuccess: () => {
      setDone(true);
      qc.invalidateQueries({ queryKey: ["flag", flag.key] });
    },
    onError: setError,
  });
  return (
    <div className="panel stack">
      <p className="small muted" style={{ margin: 0 }}>
        Variations can be renamed or given new values. They cannot be added or removed, because targeting refers to them by position.
      </p>
      <table>
        <thead>
          <tr>
            <th>#</th>
            <th>Name</th>
            <th>Value (JSON)</th>
            <th>Description</th>
          </tr>
        </thead>
        <tbody>
          {vars.map((v, i) => (
            <tr key={i}>
              <td>{i}</td>
              <td>
                <input aria-label={`Variation ${i} name`} value={v.name} placeholder={variationLabel(flag.variations[i], i)} onChange={(e) => setVars(vars.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)))} />
              </td>
              <td>
                <input aria-label={`Variation ${i} value`} className="mono" value={v.value} disabled={flag.kind === "boolean"} onChange={(e) => setVars(vars.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)))} />
              </td>
              <td>
                <input aria-label={`Variation ${i} description`} value={v.description} onChange={(e) => setVars(vars.map((x, j) => (j === i ? { ...x, description: e.target.value } : x)))} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <ErrorBox error={error} />
      {done && <div className="success">Variations saved.</div>}
      <div>
        <button
          className="primary"
          onClick={() => {
            setError(null);
            setDone(false);
            save.mutate();
          }}
          disabled={save.isPending}
        >
          Save variations
        </button>
      </div>
    </div>
  );
}

function SettingsTab({ flag }: { flag: Flag }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [name, setName] = useState(flag.name);
  const [description, setDescription] = useState(flag.description);
  const [tags, setTags] = useState((flag.tags ?? []).join(", "));
  const [confirm, setConfirm] = useState("");
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["flag", flag.key] });
    qc.invalidateQueries({ queryKey: ["flags"] });
  };
  const save = useMutation({ mutationFn: () => api.updateFlag(flag.key, { name, description, tags: splitList(tags) }), onSuccess: refresh });
  const archive = useMutation({ mutationFn: (a: boolean) => api.archiveFlag(flag.key, a), onSuccess: refresh });
  const del = useMutation({
    mutationFn: () => api.deleteFlag(flag.key),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["flags"] });
      navigate("/");
    },
  });
  return (
    <div className="stack">
      <div className="panel stack">
        <label className="field">
          Name
          <input value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="field">
          Description
          <textarea value={description} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <label className="field">
          Tags
          <input value={tags} onChange={(e) => setTags(e.target.value)} />
        </label>
        <ErrorBox error={save.error} />
        {save.isSuccess && <div className="success">Saved.</div>}
        <div>
          <button className="primary" onClick={() => save.mutate()} disabled={save.isPending}>
            Save settings
          </button>
        </div>
      </div>
      <div className="panel stack">
        <h3>{flag.archived ? "Restore or delete" : "Archive"}</h3>
        <p className="small muted" style={{ margin: 0 }}>
          {flag.archived
            ? "Archived flags are invisible to SDKs (they serve your code's default). Restore to bring it back, or delete it permanently."
            : "Archive a flag once it is fully rolled out and removed from code. SDKs will serve your code's default value."}
        </p>
        <StillInUse flag={flag} />
        <ErrorBox error={archive.error ?? del.error} />
        <div className="row">
          <button className={flag.archived ? "" : "danger"} onClick={() => archive.mutate(!flag.archived)}>
            {flag.archived ? "Restore flag" : "Archive flag"}
          </button>
          {flag.archived && (
            <>
              <input aria-label="Type the flag key to confirm" placeholder={`type ${flag.key} to confirm`} value={confirm} onChange={(e) => setConfirm(e.target.value)} />
              <button className="danger" disabled={confirm !== flag.key || del.isPending} onClick={() => del.mutate()}>
                Delete permanently
              </button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
