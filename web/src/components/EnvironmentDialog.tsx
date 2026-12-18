import { useMutation } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { Environment } from "../api/types";
import { slug } from "../lib/targeting";
import { ErrorBox, Modal } from "./ui";

const PALETTE = ["#3b82f6", "#22c55e", "#f59e0b", "#ef4444", "#a855f7", "#14b8a6"];

/** Creates an environment. Every existing flag gets a default (off) configuration in it. */
export function EnvironmentDialog({ onClose, onCreated, taken }: { onClose: () => void; onCreated: (e: Environment) => void; taken: number }) {
  const [name, setName] = useState("");
  const [key, setKey] = useState("");
  const [keyTouched, setKeyTouched] = useState(false);
  const [color, setColor] = useState(PALETTE[taken % PALETTE.length]!);
  const create = useMutation({ mutationFn: () => api.createEnvironment(key, name.trim() || key, color), onSuccess: onCreated });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate();
  };
  return (
    <Modal title="New environment" onClose={onClose}>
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
          Key
          <input
            className="mono"
            value={key}
            onChange={(e) => {
              setKeyTouched(true);
              setKey(e.target.value);
            }}
          />
        </label>
        <label className="field">
          Color
          <input type="color" value={color} onChange={(e) => setColor(e.target.value)} style={{ width: 60, padding: 2 }} />
        </label>
        <p className="small muted">Existing flags start switched off in the new environment. Create an SDK key for it on the SDK keys page.</p>
        <ErrorBox error={create.error} />
        <div className="dialog-actions">
          <button type="button" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="primary" disabled={create.isPending || !key}>
            Create environment
          </button>
        </div>
      </form>
    </Modal>
  );
}
