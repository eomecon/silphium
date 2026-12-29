import { api, jsonBody } from "../api";

export interface AccessSession {
  id?: string;
  key: string;
  trace_session?: string;
  trace_turn?: string;
  trace_run?: string;
  trace_step?: string;
  actor?: string;
  profile_key?: string;
  target_key: string;
  account_key?: string;
  protocol: string;
  mode: string;
  status: string;
  effect: string;
  command?: string;
  policy_snapshot?: Record<string, unknown>;
  approval_ref?: string;
  host_key_fingerprint?: string;
  host_key_address?: string;
  gateway_key?: string;
  started_at?: string;
  ended_at?: string;
  exit_code: number;
  error_kind?: string;
  error?: string;
  bytes_in: number;
  bytes_out: number;
  truncated: boolean;
  recording_key?: string;
  event_seq?: number;
  created_at: string;
  updated_at: string;
}

export interface AccessEvent {
  id?: string;
  session_key: string;
  seq: number;
  ts: string;
  kind: string;
  actor?: string;
  payload?: Record<string, unknown>;
}

export interface AccessRecordingView {
  session_key: string;
  format: string;
  content: string;
  sha256: string;
  size: number;
  truncated: boolean;
}

export interface AccessHostKey {
  id?: string;
  key: string;
  session_key: string;
  target_key?: string;
  address: string;
  algorithm: string;
  fingerprint: string;
  status: string;
  first_seen: string;
  approved_at?: string;
  approved_by?: string;
}

export interface AccessTarget {
  id?: string;
  key: string;
  kind: string;
  name?: string;
  project?: string;
  env?: string;
  address?: string;
  port?: number;
  engine?: string;
  database?: string;
  kube_context?: string;
  gateway_key?: string;
}

export interface AccessSessionQuery {
  limit?: number;
  target?: string;
  status?: string;
  trace?: string;
}

interface AccessList<T> {
  items: T[];
}

function encodeKey(key: string): string {
  return encodeURIComponent(key);
}

function actorInit(extra?: RequestInit): RequestInit {
  return {
    ...extra,
    headers: {
      ...(extra?.headers as Record<string, string> | undefined),
      "X-Silphium-Actor": "web",
    },
  };
}

export async function listAccessSessions(query: AccessSessionQuery = {}): Promise<AccessSession[]> {
  const params = new URLSearchParams();
  if (query.limit !== undefined) params.set("limit", String(query.limit));
  if (query.target) params.set("target", query.target);
  if (query.status) params.set("status", query.status);
  if (query.trace) params.set("trace", query.trace);
  const qs = params.toString();
  const data = await api<AccessList<AccessSession>>(`/api/access/sessions${qs ? `?${qs}` : ""}`);
  return data.items;
}

export async function getAccessSession(key: string): Promise<AccessSession> {
  return api<AccessSession>(`/api/access/sessions/${encodeKey(key)}`);
}

export async function listAccessSessionEvents(key: string): Promise<AccessEvent[]> {
  const data = await api<AccessList<AccessEvent>>(`/api/access/sessions/${encodeKey(key)}/events`);
  return data.items;
}

export async function getAccessSessionRecording(key: string): Promise<AccessRecordingView> {
  return api<AccessRecordingView>(`/api/access/sessions/${encodeKey(key)}/recording`);
}

export async function approveAccessSession(key: string, comment = ""): Promise<AccessSession> {
  const body = jsonBody({ comment });
  return api<AccessSession>(
    `/api/access/sessions/${encodeKey(key)}/approve`,
    actorInit({ method: "POST", ...body }),
  );
}

export async function rejectAccessSession(key: string, reason = ""): Promise<AccessSession> {
  const body = jsonBody({ reason });
  return api<AccessSession>(
    `/api/access/sessions/${encodeKey(key)}/reject`,
    actorInit({ method: "POST", ...body }),
  );
}

export async function cancelAccessSession(key: string, reason = ""): Promise<AccessSession> {
  const body = jsonBody({ reason });
  return api<AccessSession>(
    `/api/access/sessions/${encodeKey(key)}/cancel`,
    actorInit({ method: "POST", ...body }),
  );
}

export async function trustAccessSessionHostKey(key: string): Promise<AccessHostKey> {
  return api<AccessHostKey>(
    `/api/access/sessions/${encodeKey(key)}/trust-host-key`,
    actorInit({ method: "POST" }),
  );
}

export async function listAccessTargets(): Promise<AccessTarget[]> {
  const data = await api<AccessList<AccessTarget>>("/api/access/targets");
  return data.items;
}
