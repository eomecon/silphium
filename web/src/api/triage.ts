import { api, jsonBody } from "../api";

export type TriageRunState = "running" | "done" | "failed";
export type TriageVerdict = "yes" | "no" | "unknown";
export type TriageDecision = "open" | "adopted" | "corrected" | "ignored";
export type TriageSendState = "not_sent" | "sent" | "failed" | "not_applicable";
export type TriageEvidenceType = "memory" | "cmdb" | "kb";
export type TriageListState = "none" | "running" | "deciding" | "closed" | "failed";

export interface TriageEvidence {
  type: TriageEvidenceType | string;
  ref_id: string;
  title: string;
  value: string;
  version: string;
  note: string;
}

export interface TriageLastCase {
  closed_at: string;
  decision: string;
  answer: string;
}

export interface TriageMetrics {
  same_7d: number;
  same_30d: number;
  same_total: number;
  consecutive_days: number;
  last_case?: TriageLastCase | null;
  source_compare: "unchanged" | "changed" | "first" | "";
  old_value?: string;
  new_value?: string;
}

export interface TriageCheck {
  code: string;
  pass: boolean;
  detail: string;
}

export interface TriageCorrection {
  field: string;
  before: string;
  after: string;
}

export interface Triage {
  id: string;
  event_id: string;
  event_kind: string;
  state: TriageRunState;
  current: boolean;
  error: string;
  /** How many segment messages this run saw (an event with a larger message_count has 有新消息). */
  message_count: number;
  category: string;
  category_def: string;
  evidence: TriageEvidence[];
  draft: string;
  metrics: TriageMetrics;
  checks: TriageCheck[];
  verdict: TriageVerdict;
  ai_verdict: TriageVerdict;
  decision: TriageDecision;
  corrections: TriageCorrection[];
  send_state: TriageSendState;
  send_error: string;
  created_at: string;
  started_at?: string | null;
  finished_at?: string | null;
  decided_at?: string | null;
  sent_at?: string | null;
}

export interface TriageDecisionInput {
  decision: "adopted" | "corrected" | "ignored";
  draft?: string;
  category?: string;
  category_def?: string;
  verdict?: TriageVerdict;
}

export function getTriage(eventId: string): Promise<{ item: Triage | null }> {
  return api<{ item: Triage | null }>(`/api/triage/items/${encodeURIComponent(eventId)}`);
}

export function rerunTriage(eventId: string): Promise<{ item: Triage }> {
  return api<{ item: Triage }>(`/api/triage/items/${encodeURIComponent(eventId)}/rerun`, {
    method: "POST",
  });
}

export function decideTriage(eventId: string, input: TriageDecisionInput): Promise<{ item: Triage }> {
  return api<{ item: Triage }>(`/api/triage/items/${encodeURIComponent(eventId)}/decision`, {
    method: "POST",
    ...jsonBody(input),
  });
}

export function sendTriage(eventId: string): Promise<{ item: Triage }> {
  return api<{ item: Triage }>(`/api/triage/items/${encodeURIComponent(eventId)}/send`, {
    method: "POST",
  });
}
