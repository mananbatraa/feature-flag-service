/**
 * React bindings: `@ffs/sdk/react`.
 *
 *   const client = createClient({ baseUrl, sdkKey });
 *   <FlagProvider client={client} context={{ key: user.id, attributes: { plan: user.plan } }}>
 *     <App />
 *   </FlagProvider>
 *
 *   function Checkout() {
 *     const newFlow = useFlag("new-checkout", false);   // re-renders on live updates
 *     ...
 *   }
 */
import { createContext, createElement, useContext, useMemo, useSyncExternalStore, type ReactNode } from "react";
import type { FlagClient } from "./client.js";
import type { EvalContext, EvalResult, JSONValue, Ruleset } from "./types.js";

interface FlagState {
  client: FlagClient;
  context: EvalContext;
}

const FlagContext = createContext<FlagState | null>(null);

/** Makes a client and the evaluation context (usually the signed-in user) available to the hooks below. */
export function FlagProvider({ client, context, children }: { client: FlagClient; context: EvalContext; children?: ReactNode }) {
  // Key the memo on the context's content, so an inline object literal does not re-render every consumer.
  const ctxKey = JSON.stringify(context);
  const value = useMemo(() => ({ client, context }), [client, ctxKey]);
  return createElement(FlagContext.Provider, { value }, children);
}

function useFlagState(): FlagState {
  const s = useContext(FlagContext);
  if (!s) throw new Error("feature flags: useFlag must be used inside <FlagProvider>");
  return s;
}

/** The current ruleset; the component re-renders whenever it changes. */
function useRuleset(client: FlagClient): Ruleset | null {
  return useSyncExternalStore(
    (onStoreChange) => client.onChange(onStoreChange),
    () => client.snapshot,
    () => client.snapshot,
  );
}

/** The client from the nearest FlagProvider. */
export function useFlagClient(): FlagClient {
  return useFlagState().client;
}

/** Whether the client has a ruleset (from the server, bootstrap or cache). */
export function useFlagsReady(): boolean {
  const { client } = useFlagState();
  return useRuleset(client) !== null;
}

/** Evaluates a flag with an explanation; re-evaluates on every live update. */
export function useFlagDetail(key: string, context?: EvalContext): EvalResult {
  const s = useFlagState();
  const rs = useRuleset(s.client);
  const ctx = context ?? s.context;
  const ctxKey = JSON.stringify(ctx);
  // rs is in the deps on purpose: a new ruleset means a new answer.
  return useMemo(() => s.client.variationDetail(key, ctx), [s.client, rs, key, ctxKey]);
}

/**
 * Evaluates a flag, returning `def` until the flag can be evaluated or if
 * its value has a different type than `def` (so `useFlag("x", false)` is
 * always a boolean).
 */
export function useFlag<T extends JSONValue>(key: string, def: T, context?: EvalContext): T {
  const r = useFlagDetail(key, context);
  if (r.variation === null) return def;
  const v = r.value;
  if (def !== null && typeof def !== "object" && typeof v !== typeof def) return def;
  return v as T;
}
