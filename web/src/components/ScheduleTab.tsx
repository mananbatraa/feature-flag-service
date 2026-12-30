import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { Flag, ScheduledChange } from "../api/types";
import { defaultRunAt, describeChange, timeUntil, toLocalInput } from "../lib/schedule";
import { FormError, serveFromForm, serveToForm } from "../lib/targeting";
import { usePollInterval } from "../live";
import { ServeEditor } from "./ServeEditor";
import { Empty, ErrorBox } from "./ui";

export function useFlagSchedule(key: string) {
  return useQuery({ queryKey: ["schedule", "flag", key], queryFn: () => api.flagSchedule(key), refetchInterval: usePollInterval() });
}

/** Plans changes to a flag in the selected environment and lists the plan. */
export function ScheduleTab({ flag, env }: { flag: Flag; env: string }) {
  const qc = useQueryClient();
  const { data, error } = useFlagSchedule(flag.key);
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["schedule"] });
    void qc.invalidateQueries({ queryKey: ["audit"] });
  };
  const cancel = useMutation({ mutationFn: (id: string) => api.cancelScheduled(flag.key, id), onSettled: refresh });
  const pending = (data?.pending ?? []).filter((c) => c.env === env);
  const finished = (data?.finished ?? []).filter((c) => c.env === env);
  return (
    <div className="stack">
      {!flag.archived && <ScheduleForm flag={flag} env={env} onSaved={refresh} />}
      <ErrorBox error={error ?? cancel.error} />
      <div className="panel" style={{ padding: 0 }}>
        {!data ? (
          <Empty>Loading…</Empty>
        ) : pending.length === 0 ? (
          <Empty>Nothing is scheduled in {env}.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>When</th>
                <th>Change</th>
                <th>By</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {pending.map((c) => (
                <tr key={c.id} data-testid="scheduled-row">
                  <td>
                    {new Date(c.runAt).toLocaleString()} <div className="small muted">{timeUntil(c.runAt)}</div>
                  </td>
                  <ChangeCell change={c} flag={flag} />
                  <td>{c.createdBy}</td>
                  <td>
                    <button className="danger" aria-label={`Cancel: ${describeChange(c, flag.variations)}`} disabled={cancel.isPending} onClick={() => cancel.mutate(c.id)}>
                      Cancel
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {finished.length > 0 && (
        <div className="panel" style={{ padding: 0 }}>
          <table aria-label="Past scheduled changes">
            <thead>
              <tr>
                <th>Scheduled for</th>
                <th>Change</th>
                <th>By</th>
                <th>Result</th>
              </tr>
            </thead>
            <tbody>
              {finished.map((c) => (
                <tr key={c.id} data-testid="finished-row">
                  <td>{new Date(c.runAt).toLocaleString()}</td>
                  <ChangeCell change={c} flag={flag} />
                  <td>{c.createdBy}</td>
                  <td>
                    <span className={`pill ${c.status === "applied" ? "on" : c.status === "failed" ? "candidate" : "off"}`}>{c.status}</span>
                    {c.error && <div className="small muted">{c.error}</div>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function ChangeCell({ change, flag }: { change: ScheduledChange; flag: Flag }) {
  return (
    <td>
      {describeChange(change, flag.variations)}
      {change.comment && <div className="small muted">“{change.comment}”</div>}
    </td>
  );
}

function ScheduleForm({ flag, env, onSaved }: { flag: Flag; env: string; onSaved: () => void }) {
  const [runAt, setRunAt] = useState(() => toLocalInput(defaultRunAt()));
  const [state, setState] = useState<"on" | "off" | "keep">("on");
  const [withServe, setWithServe] = useState(false);
  const [serve, setServe] = useState(() => serveToForm(flag.environments[env]?.fallthrough, flag.variations.length));
  const [comment, setComment] = useState("");
  const create = useMutation({
    mutationFn: () => {
      const problems: { field: string; message: string }[] = [];
      const at = new Date(runAt); // no offset in the value: read as local time
      if (Number.isNaN(at.getTime())) problems.push({ field: "runAt", message: "enter a date and time" });
      if (state === "keep" && !withServe) problems.push({ field: "enabled", message: "choose something to change" });
      const fallthrough = withServe ? serveFromForm(serve, "fallthrough", problems) : undefined;
      if (problems.length > 0) throw new FormError(problems);
      return api.scheduleChange(flag.key, env, { runAt: at.toISOString(), enabled: state === "keep" ? undefined : state === "on", fallthrough, comment });
    },
    onSuccess: () => {
      setComment("");
      onSaved();
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate();
  };
  return (
    <form className="panel stack" onSubmit={submit} noValidate>
      <h3 style={{ margin: 0 }}>Schedule a change in {env}</h3>
      <div className="row" style={{ alignItems: "flex-end" }}>
        <label className="field">
          When ({Intl.DateTimeFormat().resolvedOptions().timeZone})
          <input type="datetime-local" aria-label="Run at" value={runAt} onChange={(e) => setRunAt(e.target.value)} />
        </label>
        <label className="field">
          Flag
          <select aria-label="Scheduled state" value={state} onChange={(e) => setState(e.target.value as typeof state)}>
            <option value="on">Turn on</option>
            <option value="off">Turn off</option>
            <option value="keep">Leave on or off as it is</option>
          </select>
        </label>
        <label className="field grow">
          Comment
          <input aria-label="Schedule comment" value={comment} onChange={(e) => setComment(e.target.value)} />
        </label>
      </div>
      <label className="row small">
        <input type="checkbox" checked={withServe} onChange={(e) => setWithServe(e.target.checked)} /> Also change the default rule
      </label>
      {withServe && <ServeEditor label="Scheduled default rule" serve={serve} variations={flag.variations} onChange={setServe} />}
      <p className="small muted" style={{ margin: 0 }}>
        Only what you set here changes. Targets, rules and any edits made before then are kept.
      </p>
      <ErrorBox error={create.error} />
      <div>
        <button type="submit" className="primary" disabled={create.isPending}>
          Schedule change
        </button>
      </div>
    </form>
  );
}
