import { useState } from "react";
import { AuditList } from "../components/AuditList";
import { useEnv } from "../state";

export function AuditPage() {
  const { envs } = useEnv();
  const [resourceType, setType] = useState("");
  const [env, setEnv] = useState("");
  const [actor, setActor] = useState("");
  const [resourceKey, setKey] = useState("");
  return (
    <div className="stack">
      <h1>Audit log</h1>
      <div className="row">
        <select aria-label="Resource type" value={resourceType} onChange={(e) => setType(e.target.value)}>
          <option value="">All resources</option>
          <option value="flag">Flags</option>
          <option value="segment">Segments</option>
          <option value="apikey">SDK keys</option>
          <option value="environment">Environments</option>
        </select>
        <select aria-label="Environment filter" value={env} onChange={(e) => setEnv(e.target.value)}>
          <option value="">All environments</option>
          {envs.map((e) => (
            <option key={e.key} value={e.key}>
              {e.name}
            </option>
          ))}
        </select>
        <input aria-label="Key filter" placeholder="Resource key" value={resourceKey} onChange={(e) => setKey(e.target.value.trim())} />
        <input aria-label="Actor filter" placeholder="Who" value={actor} onChange={(e) => setActor(e.target.value.trim())} />
      </div>
      <div className="panel" style={{ padding: 0 }}>
        <AuditList query={{ resourceType, env, actor, resourceKey }} />
      </div>
    </div>
  );
}
