import { useQuery } from "@tanstack/react-query";
import { createContext, useContext, useState, type ReactNode } from "react";
import { api } from "./api/client";
import type { Environment } from "./api/types";

interface EnvState {
  envs: Environment[];
  env: string;
  current: Environment | undefined;
  setEnv: (key: string) => void;
}

const EnvContext = createContext<EnvState | null>(null);
const ENV_KEY = "ffs.env";

export function EnvProvider({ children }: { children: ReactNode }) {
  const { data: envs = [] } = useQuery({ queryKey: ["environments"], queryFn: api.environments });
  const [chosen, setChosen] = useState(() => localStorage.getItem(ENV_KEY) ?? "");
  const env = envs.some((e) => e.key === chosen) ? chosen : (envs[0]?.key ?? "");
  const setEnv = (key: string) => {
    localStorage.setItem(ENV_KEY, key);
    setChosen(key);
  };
  return <EnvContext.Provider value={{ envs, env, current: envs.find((e) => e.key === env), setEnv }}>{children}</EnvContext.Provider>;
}

export function useEnv(): EnvState {
  const s = useContext(EnvContext);
  if (!s) throw new Error("useEnv outside EnvProvider");
  return s;
}
