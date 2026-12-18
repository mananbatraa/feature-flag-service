import { useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { auth } from "./api/client";
import { staleKeys, watchChanges, type LiveStatus } from "./api/events";

const LiveContext = createContext<LiveStatus>("offline");

/**
 * Keeps the dashboard current: every change committed by anyone (another
 * tab, a teammate, the API) invalidates the queries that show it. While the
 * feed is down, pages fall back to polling (see usePollInterval).
 */
export function LiveProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const [status, setStatus] = useState<LiveStatus>("connecting");
  useEffect(() => {
    const token = auth.get();
    if (!token) return;
    const ctl = new AbortController();
    let first = true;
    void watchChanges({
      token,
      signal: ctl.signal,
      onStatus: setStatus,
      onReady: () => {
        // On a reconnect, refetch: changes made while away are not replayed.
        if (!first) void qc.invalidateQueries();
        first = false;
      },
      onChange: (c) => {
        for (const queryKey of staleKeys(c)) void qc.invalidateQueries({ queryKey });
      },
    });
    return () => ctl.abort();
  }, [qc]);
  return <LiveContext.Provider value={status}>{children}</LiveContext.Provider>;
}

export const useLiveStatus = () => useContext(LiveContext);

/** Polling interval for a query: none while live updates flow. */
export function usePollInterval(ms = 10_000): number | false {
  return useLiveStatus() === "live" ? false : ms;
}

export function LiveBadge() {
  const s = useLiveStatus();
  const label = s === "live" ? "Live" : s === "connecting" ? "Connecting…" : "Polling";
  const title = s === "live" ? "Changes from anyone appear immediately" : "Live updates unavailable; refreshing every 10 seconds";
  return (
    <span className={`live live-${s}`} role="status" title={title}>
      <span className="live-dot" /> {label}
    </span>
  );
}
