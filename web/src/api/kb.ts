import { api, jsonBody } from "../api";

export type KBScope = "person" | "project";
export type KBStatus = "candidate" | "adopted" | "stale" | "deleted";

export interface KBItem {
  id: string;
  scope: KBScope | string;
  type: string;
  content: string;
  status: KBStatus | string;
  rev: number;
  origin: string;
  adopted_by?: string;
  pinned: boolean;
  importance: number;
  source_turn?: string;
  source_session?: string;
  source_seq?: number;
  source_task?: string;
  tags?: string[];
  use_count: number;
  inject_count: number;
  fetch_count: number;
  cite_count: number;
  ok_count: number;
  fail_count: number;
  created_at: string;
  last_used_at?: string;
  last_accessed_at?: string;
}

export interface KBEvent {
  id: string;
  ts: string;
  kind: string;
  tool: string;
  origin: string;
  session_id?: string;
  turn_id?: string;
  bot_key?: string;
  work_item_id?: string;
  stage_run_id?: string;
  dispatch_id?: string;
  query?: string;
  target_ids?: string[];
  hit_ids?: string[];
  payload?: Record<string, unknown>;
  outcome: string;
  latency_ms: number;
}

export interface KBMemoryStats {
  total: number;
  by_status: Record<string, number>;
  by_origin: Record<string, number>;
  pinned: number;
  use_count: number;
  inject_count: number;
  fetch_count: number;
  cite_count: number;
  ok_count: number;
  fail_count: number;
}

export interface KBEventSummary {
  window_days: number;
  total: number;
  truncated: boolean;
  by_kind: Record<string, number>;
  by_tool: Record<string, number>;
  by_origin: Record<string, number>;
  by_outcome: Record<string, number>;
  top_targets: { id: string; count: number }[];
  top_hits: { id: string; count: number }[];
}

export interface KBDocStats {
  total: number;
  by_status: Record<string, number>;
  by_scope: Record<string, number>;
}

export interface KBAttachStats {
  total: number;
  by_mime: Record<string, number>;
}

export interface KBProjectStats {
  total: number;
}

export interface KBStats {
  memory: KBMemoryStats;
  docs?: KBDocStats;
  attachments?: KBAttachStats;
  projects?: KBProjectStats;
  events: KBEventSummary;
}

export interface KBListResult {
  count: number;
  items: KBItem[];
}

export interface KBEventsResult {
  count: number;
  events: KBEvent[];
}

export interface KBMutationResult {
  id: string;
  item: KBItem;
  previous_id?: string;
  merged?: string[];
}

export interface KBListArgs {
  status?: string;
  scope?: string;
  type?: string;
  limit?: number;
  offset?: number;
}

export function kbStats(days: number): Promise<KBStats> {
  return api<KBStats>(`/api/kb/stats?days=${days}`);
}

export function kbCall<T>(tool: string, args: Record<string, unknown>): Promise<T> {
  return api<T>(`/api/kb/tools/${tool}`, { method: "POST", ...jsonBody(args) });
}

export function listKBItems(args: KBListArgs): Promise<KBListResult> {
  return kbCall<KBListResult>("kb_list", { ...args });
}

export function listKBEvents(days: number, limit: number): Promise<KBEventsResult> {
  return kbCall<KBEventsResult>("kb_events", { days, limit });
}
