import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import { Empty, ErrorBox, timeAgo } from "../components/ui";
import { useEnv } from "../state";

export function KeysPage() {
  const { env, current } = useEnv();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [secret, setSecret] = useState<string | null>(null);
  const { data: keys = [], error } = useQuery({ queryKey: ["keys", env], queryFn: () => api.keys(env), enabled: env !== "" });
  const refresh = () => qc.invalidateQueries({ queryKey: ["keys", env] });
  const create = useMutation({
    mutationFn: () => api.createKey(env, name),
    onSuccess: (k) => {
      setSecret(k.secret);
      setName("");
      refresh();
    },
  });
  const revoke = useMutation({ mutationFn: (id: string) => api.revokeKey(env, id), onSuccess: refresh });

  return (
    <div className="stack">
      <h1>SDK keys</h1>
      <p className="muted small" style={{ margin: 0 }}>
        Keys let SDKs read the flags of <strong>{current?.name}</strong>. Only a hash is stored, so a key is shown once. Revoking a key disconnects SDKs that use it.
      </p>
      <div className="panel row">
        <input aria-label="Key name" placeholder="Name, e.g. checkout-service" value={name} onChange={(e) => setName(e.target.value)} className="grow" />
        <button className="primary" onClick={() => create.mutate()} disabled={create.isPending}>
          Create key
        </button>
      </div>
      {secret && (
        <div className="panel stack" data-testid="new-secret">
          <strong>Copy this key now. It will not be shown again.</strong>
          <div className="secret mono">{secret}</div>
          <div className="row">
            <button onClick={() => navigator.clipboard?.writeText(secret)}>Copy</button>
            <button className="link" onClick={() => setSecret(null)}>
              Done
            </button>
          </div>
        </div>
      )}
      <ErrorBox error={error ?? create.error ?? revoke.error} />
      <div className="panel" style={{ padding: 0 }}>
        {keys.length === 0 ? (
          <Empty>No keys for this environment yet.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Key</th>
                <th>Created</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id}>
                  <td>{k.name}</td>
                  <td>
                    <code>{k.prefix}…</code>
                  </td>
                  <td className="small muted">{timeAgo(k.createdAt)}</td>
                  <td>{k.revokedAt ? <span className="pill off">revoked {timeAgo(k.revokedAt)}</span> : <span className="pill on">active</span>}</td>
                  <td>
                    {!k.revokedAt && (
                      <button className="danger" onClick={() => revoke.mutate(k.id)}>
                        Revoke
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
