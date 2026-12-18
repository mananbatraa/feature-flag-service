import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { BrowserRouter, MemoryRouter, NavLink, Navigate, Route, Routes } from "react-router";
import { api, auth, setUnauthorizedHandler } from "./api/client";
import { EnvDot } from "./components/ui";
import { AuditPage } from "./pages/AuditPage";
import { DebuggerPage } from "./pages/DebuggerPage";
import { FlagPage } from "./pages/FlagPage";
import { FlagsPage } from "./pages/FlagsPage";
import { KeysPage } from "./pages/KeysPage";
import { LoginPage } from "./pages/LoginPage";
import { SegmentsPage } from "./pages/SegmentsPage";
import { EnvProvider, useEnv } from "./state";

function EnvSwitcher() {
  const { envs, env, current, setEnv } = useEnv();
  return (
    <label className="row" style={{ gap: 6 }}>
      <EnvDot env={current} />
      <select aria-label="Environment" value={env} onChange={(e) => setEnv(e.target.value)}>
        {envs.map((e) => (
          <option key={e.key} value={e.key}>
            {e.name}
          </option>
        ))}
      </select>
    </label>
  );
}

function Shell({ onLogout }: { onLogout: () => void }) {
  const { data: me } = useQuery({ queryKey: ["me"], queryFn: () => api.me() });
  return (
    <EnvProvider>
      <div className="layout">
        <nav className="sidebar" aria-label="Main">
          <div className="brand">
            <img src="/flag.svg" alt="" width={18} height={18} style={{ filter: "invert(1)" }} /> Feature Flags
          </div>
          <NavLink to="/" end>
            Flags
          </NavLink>
          <NavLink to="/segments">Segments</NavLink>
          <NavLink to="/keys">SDK keys</NavLink>
          <NavLink to="/audit">Audit log</NavLink>
          <NavLink to="/debugger">Debugger</NavLink>
          <div className="spacer" />
          <div className="who">
            Signed in as <strong>{me?.actor ?? "…"}</strong>
            <br />
            <button className="link" style={{ color: "#a5b4fc", padding: 0 }} onClick={onLogout}>
              Sign out
            </button>
          </div>
        </nav>
        <main className="main">
          <div className="topbar">
            <div />
            <EnvSwitcher />
          </div>
          <Routes>
            <Route path="/" element={<FlagsPage />} />
            <Route path="/flags/:key" element={<FlagPage />} />
            <Route path="/segments" element={<SegmentsPage />} />
            <Route path="/keys" element={<KeysPage />} />
            <Route path="/audit" element={<AuditPage />} />
            <Route path="/debugger" element={<DebuggerPage />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </main>
      </div>
    </EnvProvider>
  );
}

function Root() {
  const [token, setToken] = useState(auth.get());
  useEffect(() => {
    setUnauthorizedHandler(() => {
      auth.clear();
      setToken(null);
    });
  }, []);
  if (!token) {
    return (
      <LoginPage
        onLogin={(t) => {
          auth.set(t);
          setToken(t);
        }}
      />
    );
  }
  return (
    <Shell
      onLogout={() => {
        auth.clear();
        setToken(null);
      }}
    />
  );
}

export function App({ client, initialPath }: { client?: QueryClient; initialPath?: string }) {
  const [qc] = useState(() => client ?? new QueryClient({ defaultOptions: { queries: { retry: 1, refetchOnWindowFocus: true, staleTime: 2000 } } }));
  return (
    <QueryClientProvider client={qc}>
      {initialPath ? (
        <MemoryRouter initialEntries={[initialPath]}>
          <Root />
        </MemoryRouter>
      ) : (
        <BrowserRouter>
          <Root />
        </BrowserRouter>
      )}
    </QueryClientProvider>
  );
}
