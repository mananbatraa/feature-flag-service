import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { EnvConfig, Flag } from "../api/types";
import { duplicateRule, emptyClause, fromForm, newRuleId, serveToForm, toForm, variationLabel, type RuleForm, type TargetingForm } from "../lib/targeting";
import { ClauseEditor } from "./ClauseEditor";
import { ServeEditor } from "./ServeEditor";
import { ErrorBox, Switch } from "./ui";

/** Edits one flag's targeting in one environment (the parent remounts it per
 * environment). A newer stored config replaces the form only while there are
 * no unsaved edits; otherwise saving reports the conflict. */
export function TargetingEditor({ flag, env, config }: { flag: Flag; env: string; config: EnvConfig }) {
  const qc = useQueryClient();
  const [base, setBase] = useState<EnvConfig>(config);
  const [form, setForm] = useState<TargetingForm>(() => toForm(config, flag.variations));
  const [comment, setComment] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const { data: segments = [] } = useQuery({ queryKey: ["segments", env], queryFn: () => api.segments(env) });
  const { data: allFlags = [] } = useQuery({ queryKey: ["flags", false], queryFn: () => api.flags(false) });
  const dirty = JSON.stringify(form) !== JSON.stringify(toForm(base, flag.variations));
  const n = flag.variations.length;
  if (config.version > base.version && !dirty) {
    setBase(config);
    setForm(toForm(config, flag.variations));
  }
  const changedElsewhere = config.version > base.version && dirty;

  const save = useMutation({
    mutationFn: () => api.updateConfig(flag.key, env, fromForm(form, base.version, comment)),
    onSuccess: (next) => {
      setBase(next);
      setForm(toForm(next, flag.variations));
      setSaved(true);
      setComment("");
      qc.invalidateQueries({ queryKey: ["flag", flag.key] });
      qc.invalidateQueries({ queryKey: ["flags"] });
      qc.invalidateQueries({ queryKey: ["audit"] });
    },
    onError: setError,
  });

  const update = (patch: Partial<TargetingForm>) => {
    setSaved(false);
    setForm({ ...form, ...patch });
  };
  const setRule = (i: number, r: RuleForm) => update({ rules: form.rules.map((x, j) => (j === i ? r : x)) });
  const moveRule = (i: number, d: -1 | 1) => {
    const rules = [...form.rules];
    const [r] = rules.splice(i, 1);
    rules.splice(i + d, 0, r!);
    update({ rules });
  };

  const canSave = dirty && !save.isPending;
  // Warn before a reload or tab close would throw away unsaved edits.
  useEffect(() => {
    if (!dirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);
  const submit = () => {
    setError(null);
    save.mutate();
  };

  return (
    <div
      className="stack"
      onKeyDown={(e) => {
        // Ctrl/Cmd+S saves from anywhere inside the editor.
        if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
          e.preventDefault();
          if (canSave) submit();
        }
      }}
    >
      <div className="panel">
        <div className="row">
          <Switch label="Targeting enabled" checked={form.enabled} onChange={(enabled) => update({ enabled })} />
          <strong>{form.enabled ? "Targeting is on" : "Targeting is off"}</strong>
          <span className="muted small grow">
            {form.enabled ? "Rules below decide what each context gets." : `Everyone gets the off variation.`}
          </span>
          <label className="row small">
            Off variation
            <select aria-label="Off variation" value={form.offVariation} onChange={(e) => update({ offVariation: Number(e.target.value) })}>
              {flag.variations.map((v, i) => (
                <option key={i} value={i}>
                  {variationLabel(v, i)}
                </option>
              ))}
            </select>
          </label>
        </div>
      </div>

      <div className="panel">
        <h3>Prerequisites</h3>
        <p className="small muted" style={{ marginTop: 0 }}>
          This flag serves its off variation unless every prerequisite flag is on and serving the chosen variation.
        </p>
        {form.prerequisites.map((p, i) => {
          const pf = allFlags.find((f) => f.key === p.key);
          return (
            <div className="row" key={i} style={{ marginBottom: 6 }}>
              <select aria-label={`Prerequisite ${i + 1}`} value={p.key} onChange={(e) => update({ prerequisites: form.prerequisites.map((x, j) => (j === i ? { key: e.target.value, variation: 0 } : x)) })}>
                <option value="">choose a flag…</option>
                {allFlags
                  .filter((f) => f.key !== flag.key)
                  .map((f) => (
                    <option key={f.key} value={f.key}>
                      {f.name} ({f.key})
                    </option>
                  ))}
              </select>
              <span className="small muted">is serving</span>
              <select aria-label={`Prerequisite ${i + 1} variation`} value={p.variation} onChange={(e) => update({ prerequisites: form.prerequisites.map((x, j) => (j === i ? { ...x, variation: Number(e.target.value) } : x)) })}>
                {(pf?.variations ?? []).map((v, j) => (
                  <option key={j} value={j}>
                    {variationLabel(v, j)}
                  </option>
                ))}
              </select>
              <button type="button" className="link" onClick={() => update({ prerequisites: form.prerequisites.filter((_, j) => j !== i) })}>
                Remove
              </button>
            </div>
          );
        })}
        <button type="button" className="link" onClick={() => update({ prerequisites: [...form.prerequisites, { key: "", variation: 0 }] })}>
          + Add prerequisite
        </button>
      </div>

      <div className="panel">
        <h3>Individual targets</h3>
        {flag.variations.map((v, i) => (
          <label key={i} className="field" style={{ marginBottom: 8 }}>
            Serve {variationLabel(v, i)} to these context keys
            <input aria-label={`Targets for ${variationLabel(v, i)}`} placeholder="context keys, comma separated" value={form.targets[i] ?? ""} onChange={(e) => update({ targets: form.targets.map((t, j) => (j === i ? e.target.value : t)) })} />
          </label>
        ))}
      </div>

      <div className="panel">
        <h3>Rules</h3>
        <p className="small muted" style={{ marginTop: 0 }}>
          Evaluated top to bottom; the first rule whose conditions all match decides.
        </p>
        {form.rules.map((r, i) => (
          <div className="rule" key={r.id} data-testid="rule">
            <div className="row" style={{ marginBottom: 8 }}>
              <strong>Rule {i + 1}</strong>
              <input aria-label={`Rule ${i + 1} description`} className="grow" placeholder="description (optional)" value={r.description} onChange={(e) => setRule(i, { ...r, description: e.target.value })} />
              <button type="button" className="link" disabled={i === 0} onClick={() => moveRule(i, -1)} aria-label={`Move rule ${i + 1} up`}>
                ↑
              </button>
              <button type="button" className="link" disabled={i === form.rules.length - 1} onClick={() => moveRule(i, 1)} aria-label={`Move rule ${i + 1} down`}>
                ↓
              </button>
              <button type="button" className="link" onClick={() => update({ rules: [...form.rules.slice(0, i + 1), duplicateRule(r), ...form.rules.slice(i + 1)] })} aria-label={`Duplicate rule ${i + 1}`}>
                Duplicate
              </button>
              <button type="button" className="link" style={{ color: "var(--danger)" }} onClick={() => update({ rules: form.rules.filter((_, j) => j !== i) })}>
                Delete rule
              </button>
            </div>
            {r.clauses.map((c, j) => (
              <ClauseEditor
                key={j}
                index={j}
                clause={c}
                segments={segments.map((s) => s.key)}
                onChange={(nc) => setRule(i, { ...r, clauses: r.clauses.map((x, k) => (k === j ? nc : x)) })}
                onRemove={() => setRule(i, { ...r, clauses: r.clauses.filter((_, k) => k !== j) })}
              />
            ))}
            <button type="button" className="link" onClick={() => setRule(i, { ...r, clauses: [...r.clauses, emptyClause()] })}>
              + Add condition
            </button>
            <ServeEditor label={`Rule ${i + 1}`} serve={r.serve} variations={flag.variations} onChange={(serve) => setRule(i, { ...r, serve })} />
          </div>
        ))}
        <button
          type="button"
          style={{ marginTop: 10 }}
          onClick={() => update({ rules: [...form.rules, { id: newRuleId(), description: "", clauses: [emptyClause()], serve: serveToForm({ variation: 0 }, n) }] })}
        >
          + Add rule
        </button>
      </div>

      <div className="panel">
        <h3>Default rule</h3>
        <p className="small muted" style={{ marginTop: 0 }}>
          When targeting is on and no target or rule matches.
        </p>
        <ServeEditor label="Default rule" serve={form.fallthrough} variations={flag.variations} onChange={(fallthrough) => update({ fallthrough })} />
      </div>

      {changedElsewhere && <div className="notice">Someone else saved this flag while you were editing. Discard to load their version, or save to see the conflict.</div>}
      <ErrorBox error={error} />
      {saved && !dirty && <div className="success">Saved. Connected SDKs receive the change within milliseconds.</div>}
      <div className="row" style={{ position: "sticky", bottom: 0, background: "var(--bg)", padding: "10px 0" }}>
        <input aria-label="Change comment" className="grow" placeholder="Comment for the audit log (optional)" value={comment} onChange={(e) => setComment(e.target.value)} />
        <button
          type="button"
          disabled={!dirty}
          onClick={() => {
            setError(null);
            setBase(config);
            setForm(toForm(config, flag.variations));
          }}
        >
          Discard
        </button>
        <button
          type="button"
          className="primary"
          disabled={!canSave}
          onClick={submit}
          title="Save changes (Ctrl/⌘+S)"
        >
          {save.isPending ? "Saving…" : "Save changes"}
        </button>
      </div>
    </div>
  );
}
