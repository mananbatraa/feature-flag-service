import { useState, type FormEvent } from "react";
import { api } from "../api/client";
import { ErrorBox } from "../components/ui";

export function LoginPage({ onLogin }: { onLogin: (token: string) => void }) {
  const [token, setToken] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.me(token.trim());
      onLogin(token.trim());
    } catch (err) {
      setError(err instanceof Error && "status" in err && err.status === 401 ? new Error("That token was not accepted.") : err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="login">
      <form className="panel stack" onSubmit={submit}>
        <h1>Feature Flags</h1>
        <p className="muted" style={{ margin: 0 }}>
          Sign in with an admin token (configured with <code>FFS_ADMIN_TOKENS</code> on the server).
        </p>
        <label className="field">
          Admin token
          <input type="password" autoFocus value={token} onChange={(e) => setToken(e.target.value)} autoComplete="current-password" />
        </label>
        <ErrorBox error={error} />
        <button className="primary" type="submit" disabled={busy || token.trim() === ""}>
          {busy ? "Checking…" : "Sign in"}
        </button>
      </form>
    </div>
  );
}
