import { createContext, useContext } from "react";

export interface LiveStatus {
  online: boolean | null;
  sub: string;
}

const defaultStatus: LiveStatus = { online: null, sub: "连接中…" };
const LiveContext = createContext<LiveStatus>(defaultStatus);

export const LiveStatusProvider = LiveContext.Provider;

export function useLiveStatus(): LiveStatus {
  return useContext(LiveContext);
}
