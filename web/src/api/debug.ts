import { api, jsonBody } from "../api";

export interface DebugFeedback {
  rating: "" | "good" | "bad" | string;
  tags: string[];
  note: string;
  updated_at: string;
}

export interface DebugCallItem {
  id: string;
  source: string;
  source_label: string;
  kind: "llm" | "agent" | string;
  session_id?: string;
  turn_id?: string;
  work_item_id?: string;
  stage?: string;
  model?: string;
  status: string;
  error?: string;
  latency_ms: number;
  ttft_ms: number;
  finish_reason?: string;
  prompt_chars: number;
  system_chars: number;
  messages_count: number;
  tools_count: number;
  output_chars: number;
  tool_call_count: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  cache_write_tokens: number;
  cache_hit_rate: number;
  feedback?: DebugFeedback;
  created_at: string;
}

export interface DebugTagCount {
  tag: string;
  count: number;
}

export interface DebugSignal {
  level: "info" | "warn" | string;
  title: string;
  detail: string;
}

export interface DebugSummary {
  total: number;
  errors: number;
  error_rate: number;
  prompt_tokens: number;
  completion_tokens: number;
  cached_tokens: number;
  cache_hit_rate: number;
  avg_latency_ms: number;
  p50_latency_ms: number;
  p95_latency_ms: number;
  avg_ttft_ms: number;
  p95_ttft_ms: number;
  output_tps: number;
  avg_prompt_tokens: number;
  avg_completion_tokens: number;
  avg_prompt_chars: number;
  avg_system_chars: number;
  avg_messages: number;
  avg_tools_count: number;
  truncated: number;
  empty_outputs: number;
  tool_calls: number;
  feedback_total: number;
  positive_feedback: number;
  negative_feedback: number;
  feedback_rate: number;
  positive_rate: number;
  feedback_tags: DebugTagCount[];
  signals: DebugSignal[];
  by_source: Record<string, number>;
}

export interface DebugCallsResponse {
  calls: DebugCallItem[];
  summary: DebugSummary;
  retention_days: number;
}

export interface DebugEvent {
  seq: number;
  type: string;
  payload?: Record<string, unknown>;
  created_at: string;
}

export interface DebugCallDetail extends DebugCallItem {
  raw_request: string;
  raw_response: string;
  output_text: string;
  tool_calls?: unknown;
  events?: DebugEvent[];
  prompt_hash?: string;
  cwd?: string;
  endpoint?: string;
  request_truncated: boolean;
  response_truncated: boolean;
  reasoning_redacted: boolean;
}

export function listDebugCalls(executor: string): Promise<DebugCallsResponse> {
  const query = executor ? `?executor=${encodeURIComponent(executor)}` : "";
  return api<DebugCallsResponse>(`/api/debug/calls${query}`);
}

export function getDebugCall(id: string): Promise<DebugCallDetail> {
  return api<DebugCallDetail>(`/api/debug/calls/${encodeURIComponent(id).replace(/%3A/gi, ":")}`);
}

export function saveDebugFeedback(
  id: string,
  payload: { rating: string; tags: string[]; note: string },
): Promise<{ feedback: DebugFeedback | null }> {
  return api<{ feedback: DebugFeedback | null }>(
    `/api/debug/calls/${encodeURIComponent(id).replace(/%3A/gi, ":")}/feedback`,
    { method: "PUT", ...jsonBody(payload) },
  );
}
