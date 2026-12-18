import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import { ErrorBox } from "../components/ui";
import { useEnv } from "../state";

const EXAMPLE = JSON.stringify({ key: "user-42", attributes: { email: "dev@example.com", plan: "pro", country: "IN", appVersion: "2.4.1" } }, null, 2);

function describeReason(r: { kind: string; ruleIndex?: number; ruleId?: string; prerequisiteKey?: string; inRollout?: boolean; errorKind?: string }) {
  switch (r.kind) {
    case "RULE_MATCH":
      return `matched rule ${(r.ruleIndex ?? 0) + 1}${r.ruleId ? ` (${r.ruleId})` : ""}${r.inRollout ? ", in rollout" : ""}`;
    case "FALLTHROUGH":
      return `default rule${r.inRollout ? ", in rollout" : ""}`;
    case "TARGET_MATCH":
      return "individually targeted";
    case "OFF":
      return "targeting is off";
    case "PREREQUISITE_FAILED":
      return `prerequisite ${r.prerequisiteKey} not met`;
    default:
      return `error: ${r.errorKind}`;
  }
}

export function DebuggerPage() {
  const { env, current } = useEnv();
  const [text, setText] = useState(EXAMPLE);
  const run = useMutation({
    mutationFn: () => {
      let ctx: unknown;
      try {
        ctx = JSON.parse(text);
      } catch {
        throw new Error("The context must be valid JSON.");
      }
      return api.evaluate(env, ctx);
    },
  });
  const results = Object.entries(run.data?.results ?? {}).sort(([a], [b]) => a.localeCompare(b));
  return (
    <div className="stack">
      <h1>Debugger</h1>
      <p className="muted small" style={{ margin: 0 }}>
        Evaluate every flag in <strong>{current?.name}</strong> for a context, exactly as the SDKs would, and see why each value was chosen.
      </p>
      <div className="panel stack">
        <label className="field">
          Context (JSON)
          <textarea aria-label="Context JSON" className="mono" rows={10} value={text} onChange={(e) => setText(e.target.value)} />
        </label>
        <div>
          <button className="primary" onClick={() => run.mutate()} disabled={run.isPending}>
            Evaluate
          </button>
        </div>
        <ErrorBox error={run.error} />
      </div>
      {run.data && (
        <div className="panel" style={{ padding: 0 }}>
          <table>
            <thead>
              <tr>
                <th>Flag</th>
                <th>Value</th>
                <th>Why</th>
              </tr>
            </thead>
            <tbody>
              {results.map(([k, r]) => (
                <tr key={k} data-testid="eval-row">
                  <td>
                    <Link to={`/flags/${k}`}>
                      <code>{k}</code>
                    </Link>
                  </td>
                  <td>
                    <code>{JSON.stringify(r.value)}</code>
                  </td>
                  <td className="small">{describeReason(r.reason)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
