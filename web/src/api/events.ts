import { api, jsonBody } from "../api";

export type EventSourceId = "im" | "oa" | "mail";
export type EventKind = "im_private" | "im_group_at" | "im_group" | "oa_approval" | "mail";
export type EventStatus = "unread" | "read" | "ignored";
export type EventNotifyState = "not_sent" | "sent" | "failed";

export interface EventMessage {
  sender_name: string;
  sender_id: string;
  body: string;
  occurred_at: string;
  mentioned: boolean;
}

export interface EventItem {
  id: string;
  source: EventSourceId;
  kind: EventKind;
  title: string;
  body: string;
  body_truncated: boolean;
  sender_name: string;
  sender_id: string;
  conversation_name: string;
  conversation_id: string;
  /** IM conversation segment: number of messages inside the segment (1 otherwise). */
  message_count: number;
  /** Only filled by the detail endpoint: the whole segment in time order. */
  messages?: EventMessage[];
  occurred_at: string;
  received_at: string;
  status: EventStatus;
  notify_state: EventNotifyState;
  notified_at?: string;
  notify_error: string;
  oa_state: "" | "pending" | "done";
  triage_state: "none" | "running" | "deciding" | "closed" | "failed";
  /** The segment took in new messages after its current triage ran. */
  triage_has_new?: boolean;
}

export interface EventListResult {
  items: EventItem[];
  next_before: string;
  unread: number;
}

export interface EventListenerStatus {
  kind: string;
  state: string;
  detail: string;
}

export interface EventSourceStatus {
  source: EventSourceId;
  state: string;
  detail: string;
  paused: boolean;
  last_event_at?: string;
  listeners?: EventListenerStatus[];
  dropped: number;
  last_drop: string;
}

export interface EventListQuery {
  status: string;
  source?: string;
  kind?: string;
  q?: string;
  triage?: string;
  before?: string;
  limit?: number;
}

export function listEvents(q: EventListQuery): Promise<EventListResult> {
  const params = new URLSearchParams();
  params.set("status", q.status || "active");
  if (q.source) params.set("source", q.source);
  if (q.kind) params.set("kind", q.kind);
  if (q.q) params.set("q", q.q);
  if (q.triage) params.set("triage", q.triage);
  if (q.before) params.set("before", q.before);
  if (q.limit) params.set("limit", String(q.limit));
  return api<EventListResult>(`/api/events/items?${params.toString()}`);
}

export function getEvent(id: string): Promise<{ item: EventItem }> {
  return api<{ item: EventItem }>(`/api/events/items/${encodeURIComponent(id)}`);
}

export function setEventStatus(id: string, status: EventStatus): Promise<{ item: EventItem }> {
  return api<{ item: EventItem }>(`/api/events/items/${encodeURIComponent(id)}/status`, {
    method: "POST",
    ...jsonBody({ status }),
  });
}

export function listEventSources(): Promise<{ items: EventSourceStatus[] }> {
  return api<{ items: EventSourceStatus[] }>("/api/events/sources");
}

export function pauseEventSource(source: string): Promise<{ source: EventSourceStatus }> {
  return api<{ source: EventSourceStatus }>(`/api/events/sources/${encodeURIComponent(source)}/pause`, {
    method: "POST",
  });
}

export function resumeEventSource(source: string): Promise<{ source: EventSourceStatus }> {
  return api<{ source: EventSourceStatus }>(`/api/events/sources/${encodeURIComponent(source)}/resume`, {
    method: "POST",
  });
}
