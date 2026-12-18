import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import type { Segment } from "../api/types";
import { ClauseEditor } from "../components/ClauseEditor";
import { Empty, ErrorBox } from "../components/ui";
import { clauseToForm, emptyClause, newRuleId, segmentRulesFromForm, splitList, weightToPercent, type ClauseForm } from "../lib/targeting";
import { useEnv } from "../state";

interface SegmentRuleForm {
  id: string;
  clauses: ClauseForm[];
  percent: string;
  bucketBy: string;
}

export function SegmentsPage() {
  const { env, current } = useEnv();
  const [selected, setSelected] = useState<string | "new" | null>(null);
  const { data: segments = [], error } = useQuery({ queryKey: ["segments", env], queryFn: () => api.segments(env), enabled: env !== "" });
  const seg = segments.find((s) => s.key === selected);
  return (
    <div className="stack">
      <div className="row">
        <h1 className="grow">Segments</h1>
        <button className="primary" onClick={() => setSelected("new")}>
          New segment
        </button>
      </div>
      <p className="muted small" style={{ margin: 0 }}>
        Segments are reusable groups of contexts in <strong>{current?.name}</strong>. Use them in flag rules with “is in segment”.
      </p>
      <ErrorBox error={error} />
      <div style={{ display: "grid", gridTemplateColumns: "260px 1fr", gap: 14, alignItems: "start" }}>
        <div className="panel" style={{ padding: 0 }}>
          {segments.length === 0 ? (
            <Empty>No segments in this environment.</Empty>
          ) : (
            <table>
              <tbody>
                {segments.map((s) => (
                  <tr key={s.key} className="clickable" onClick={() => setSelected(s.key)} style={selected === s.key ? { background: "var(--accent-soft)" } : undefined}>
                    <td>
                      <strong>{s.name || s.key}</strong>
                      <div className="small muted">
                        <code>{s.key}</code> · {(s.included ?? []).length} included · {(s.rules ?? []).length} rules
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
        {selected === "new" ? (
          <SegmentEditor key={`new-${env}`} env={env} onDone={(k) => setSelected(k)} />
        ) : seg ? (
          <SegmentEditor key={`${env}-${seg.key}-${seg.version}`} env={env} segment={seg} onDone={(k) => setSelected(k)} />
        ) : (
          <div className="panel">
            <Empty>Select a segment, or create one.</Empty>
          </div>
        )}
      </div>
    </div>
  );
}

function SegmentEditor({ env, segment, onDone }: { env: string; segment?: Segment; onDone: (key: string | null) => void }) {
  const qc = useQueryClient();
  const [key, setKey] = useState(segment?.key ?? "");
  const [name, setName] = useState(segment?.name ?? "");
  const [description, setDescription] = useState(segment?.description ?? "");
  const [included, setIncluded] = useState((segment?.included ?? []).join(", "));
  const [excluded, setExcluded] = useState((segment?.excluded ?? []).join(", "));
  const [rules, setRules] = useState<SegmentRuleForm[]>(() =>
    (segment?.rules ?? []).map((r) => ({ id: r.id, clauses: r.clauses.map(clauseToForm), percent: r.weight === undefined ? "" : weightToPercent(r.weight), bucketBy: r.bucketBy ?? "" })),
  );
  const [error, setError] = useState<unknown>(null);
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["segments", env] });
    qc.invalidateQueries({ queryKey: ["audit"] });
  };
  const save = useMutation({
    mutationFn: () => {
      const input = { key, name, description, included: splitList(included), excluded: splitList(excluded), rules: segmentRulesFromForm(rules), version: segment?.version };
      return segment ? api.updateSegment(env, input) : api.createSegment(env, input);
    },
    onSuccess: (s) => {
      refresh();
      onDone(s.key);
    },
    onError: setError,
  });
  const del = useMutation({
    mutationFn: () => api.deleteSegment(env, segment!.key),
    onSuccess: () => {
      refresh();
      onDone(null);
    },
    onError: setError,
  });
  const setRule = (i: number, r: SegmentRuleForm) => setRules(rules.map((x, j) => (j === i ? r : x)));

  return (
    <div className="panel stack">
      <h2 style={{ margin: 0 }}>{segment ? segment.name || segment.key : "New segment"}</h2>
      <div className="row">
        <label className="field grow">
          Key
          <input className="mono" value={key} disabled={!!segment} onChange={(e) => setKey(e.target.value)} />
        </label>
        <label className="field grow">
          Name
          <input value={name} onChange={(e) => setName(e.target.value)} />
        </label>
      </div>
      <label className="field">
        Description
        <input value={description} onChange={(e) => setDescription(e.target.value)} />
      </label>
      <label className="field">
        Always include these context keys
        <textarea value={included} onChange={(e) => setIncluded(e.target.value)} placeholder="user-1, user-2" />
      </label>
      <label className="field">
        Never include these context keys (wins over rules)
        <textarea value={excluded} onChange={(e) => setExcluded(e.target.value)} />
      </label>
      <div>
        <h3>Rules</h3>
        <p className="small muted" style={{ marginTop: 0 }}>
          A context is in the segment if it matches any rule (all conditions of that rule). A percentage includes only that share of the matching contexts.
        </p>
        {rules.map((r, i) => (
          <div className="rule" key={r.id}>
            {r.clauses.map((c, j) => (
              <ClauseEditor
                key={j}
                index={j}
                clause={c}
                segments={[]}
                allowSegments={false}
                onChange={(nc) => setRule(i, { ...r, clauses: r.clauses.map((x, k) => (k === j ? nc : x)) })}
                onRemove={() => setRule(i, { ...r, clauses: r.clauses.filter((_, k) => k !== j) })}
              />
            ))}
            <div className="row">
              <button type="button" className="link" onClick={() => setRule(i, { ...r, clauses: [...r.clauses, emptyClause()] })}>
                + Add condition
              </button>
              <span className="grow" />
              <label className="row small">
                Include
                <input aria-label={`Segment rule ${i + 1} percent`} className="percent" placeholder="100" value={r.percent} onChange={(e) => setRule(i, { ...r, percent: e.target.value })} />% of matches
              </label>
              <button type="button" className="link" style={{ color: "var(--danger)" }} onClick={() => setRules(rules.filter((_, j) => j !== i))}>
                Delete rule
              </button>
            </div>
          </div>
        ))}
        <button type="button" style={{ marginTop: 8 }} onClick={() => setRules([...rules, { id: newRuleId(), clauses: [emptyClause()], percent: "", bucketBy: "" }])}>
          + Add rule
        </button>
      </div>
      <ErrorBox error={error} />
      <div className="row">
        <button className="primary" disabled={save.isPending || key.trim() === ""} onClick={() => (setError(null), save.mutate())}>
          {segment ? "Save segment" : "Create segment"}
        </button>
        {segment && (
          <button className="danger" onClick={() => (setError(null), del.mutate())}>
            Delete
          </button>
        )}
      </div>
    </div>
  );
}
