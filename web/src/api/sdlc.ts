import { api, jsonBody } from "../api";

export type SdlcWorkItemType = "bugfix" | "feature" | "maintenance";
export type SdlcWorkItemStatus =
  | "open"
  | "in_progress"
  | "waiting_approval"
  | "blocked"
  | "done"
  | "canceled";
export type SdlcStageName =
  | "requirement"
  | "design"
  | "implementation"
  | "review"
  | "test"
  | "release"
  | "done";

export interface SdlcWorkItem {
  id: string;
  project_id?: string;
  title: string;
  description: string;
  type: SdlcWorkItemType;
  workflow_key: string;
  workspace?: string;
  status: SdlcWorkItemStatus;
  current_stage: SdlcStageName;
  intent?: string;
  intent_confidence?: number;
  summary?: string;
  error?: string;
  created_at: string;
  updated_at: string;
  completed_at?: string;
}

export interface SdlcStageRun {
  id: string;
  work_item_id: string;
  stage: SdlcStageName;
  attempt: number;
  role: string;
  status: string;
  outcome?: string;
  summary?: string;
  output?: Record<string, unknown>;
  error?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
}

export interface SdlcTask {
  id: string;
  work_item_id: string;
  stage_run_id: string;
  title: string;
  role: string;
  status: string;
  summary?: string;
  created_at: string;
  updated_at: string;
}

export interface SdlcGate {
  id: string;
  work_item_id: string;
  stage_run_id: string;
  stage: SdlcStageName;
  kind: string;
  status: string;
  title: string;
  description?: string;
  decision_note?: string;
  decided_by?: string;
  created_at: string;
  decided_at?: string;
}

export interface SdlcArtifact {
  id: string;
  work_item_id: string;
  stage_run_id: string;
  kind: string;
  name: string;
  content?: string;
  data?: Record<string, unknown>;
  created_at: string;
}

export interface SdlcDispatch {
  id: string;
  work_item_id: string;
  stage_run_id: string;
  task_id?: string;
  bot_id?: string;
  bot_key: string;
  bot_role: string;
  driver_key: string;
  workflow_key: string;
  stage: SdlcStageName;
  status: string;
  session_id?: string;
  model?: string;
  permission_mode?: string;
  cwd?: string;
  prompt_version_id?: string;
  prompt_hash?: string;
  error?: string;
  usage?: Record<string, unknown>;
  created_at: string;
  started_at: string;
  completed_at?: string;
}

export interface SdlcDispatchEvent {
  id: string;
  dispatch_id: string;
  work_item_id: string;
  seq: number;
  type: string;
  payload?: Record<string, unknown>;
  created_at: string;
}

export interface SdlcInboxMessage {
  id: string;
  work_item_id: string;
  from: string;
  to: string;
  kind: string;
  content: string;
  data?: Record<string, unknown>;
  created_at: string;
}

export interface SdlcPromptVersion {
  id: string;
  template_id: string;
  template_key: string;
  version: number;
  hash: string;
  text: string;
  layers?: Record<string, unknown>;
  created_at: string;
}

export interface SdlcStageDefinition {
  stage: SdlcStageName;
  name: string;
  instructions: string;
  role: string;
  task_title: string;
  human_gate?: boolean;
  gate_title?: string;
  gate_body?: string;
  transitions: Record<string, SdlcStageName>;
}

export interface SdlcWorkflow {
  key: string;
  name: string;
  description: string;
  type: SdlcWorkItemType;
  version: number;
  start: SdlcStageName;
  stages: SdlcStageDefinition[];
}

export interface SdlcWorkflowTemplate {
  id: string;
  key: string;
  name: string;
  description: string;
  type: SdlcWorkItemType;
  version: number;
  workflow: SdlcWorkflow;
  created_at: string;
  updated_at: string;
}

export interface SdlcBot {
  id: string;
  key: string;
  name: string;
  role: string;
  description: string;
  system_prompt: string;
  driver_profile_key: string;
  allowed_tools: string[];
  skill_keys: string[];
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface SdlcBotInput {
  key: string;
  name: string;
  role: string;
  description: string;
  system_prompt: string;
  driver_profile_key: string;
  allowed_tools: string[];
  skill_keys: string[];
  enabled: boolean;
}

export interface SdlcSkill {
  id: string;
  key: string;
  name: string;
  description: string;
  path: string;
  source: string;
  source_path: string;
  created_at?: string;
  updated_at?: string;
}

export type SdlcMCPTransport = "stdio" | "http" | "sse" | "ws";

export interface SdlcMCPServer {
  id: string;
  key: string;
  name: string;
  description: string;
  transport: SdlcMCPTransport | string;
  command: string;
  args: string[];
  url: string;
  env: Record<string, string>;
  headers: Record<string, string>;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface SdlcMCPServerInput {
  key: string;
  name: string;
  description: string;
  transport: SdlcMCPTransport | string;
  command: string;
  args: string[];
  url: string;
  env: Record<string, string>;
  headers: Record<string, string>;
  enabled: boolean;
}

export interface SdlcDriverProfile {
  id: string;
  key: string;
  name: string;
  driver: string;
  model?: string;
  permission_mode?: string;
  timeout_seconds: number;
}

export interface SdlcDriverDescriptor {
  name: string;
  capabilities?: Record<string, boolean>;
}

export interface SdlcWorkItemDetail {
  work_item: SdlcWorkItem;
  stage_runs: SdlcStageRun[];
  tasks: SdlcTask[];
  gates: SdlcGate[];
  dispatches: SdlcDispatch[];
  artifacts: SdlcArtifact[];
  inbox: SdlcInboxMessage[];
  prompt_versions: SdlcPromptVersion[];
}

export interface SdlcIntent {
  type: SdlcWorkItemType;
  workflow: string;
  confidence: number;
  reasons?: string[];
}

export interface SdlcEvent {
  type: string;
  work_item_id: string;
  data: unknown;
}

export interface CreateSdlcWorkItemInput {
  title: string;
  description: string;
  workspace: string;
  type?: SdlcWorkItemType;
  workflow_key?: string;
}

export async function listSdlcWorkItems(): Promise<SdlcWorkItem[]> {
  const res = await api<{ work_items: SdlcWorkItem[] }>("/api/sdlc/work-items");
  return res.work_items;
}

export async function createSdlcWorkItem(input: CreateSdlcWorkItemInput): Promise<SdlcWorkItem> {
  return api<SdlcWorkItem>("/api/sdlc/work-items", {
    method: "POST",
    ...jsonBody(input),
  });
}

export async function getSdlcDetail(id: string): Promise<SdlcWorkItemDetail> {
  return api<SdlcWorkItemDetail>(`/api/sdlc/work-items/${encodeURIComponent(id)}`);
}

export async function startSdlcWorkItem(id: string): Promise<SdlcWorkItem> {
  const res = await api<{ work_item: SdlcWorkItem }>(
    `/api/sdlc/work-items/${encodeURIComponent(id)}/start`,
    { method: "POST" },
  );
  return res.work_item;
}

export async function retrySdlcWorkItem(id: string): Promise<SdlcWorkItem> {
  const res = await api<{ work_item: SdlcWorkItem }>(
    `/api/sdlc/work-items/${encodeURIComponent(id)}/retry`,
    { method: "POST" },
  );
  return res.work_item;
}

export async function cancelSdlcWorkItem(id: string): Promise<SdlcWorkItem> {
  const res = await api<{ work_item: SdlcWorkItem }>(
    `/api/sdlc/work-items/${encodeURIComponent(id)}/cancel`,
    { method: "POST" },
  );
  return res.work_item;
}

export async function listSdlcSkills(): Promise<SdlcSkill[]> {
  const res = await api<{ skills: SdlcSkill[] }>("/api/sdlc/skills");
  return res.skills;
}

export async function listSdlcMCPServers(): Promise<SdlcMCPServer[]> {
  const res = await api<{ servers: SdlcMCPServer[] }>("/api/sdlc/mcp");
  return res.servers;
}

export async function createSdlcMCPServer(input: SdlcMCPServerInput): Promise<SdlcMCPServer> {
  const res = await api<{ server: SdlcMCPServer }>("/api/sdlc/mcp", {
    method: "POST",
    ...jsonBody(input),
  });
  return res.server;
}

export async function updateSdlcMCPServer(
  key: string,
  input: SdlcMCPServerInput,
): Promise<SdlcMCPServer> {
  const res = await api<{ server: SdlcMCPServer }>(`/api/sdlc/mcp/${encodeURIComponent(key)}`, {
    method: "PUT",
    ...jsonBody(input),
  });
  return res.server;
}

export async function deleteSdlcMCPServer(key: string): Promise<void> {
  await api<{ deleted: boolean }>(`/api/sdlc/mcp/${encodeURIComponent(key)}`, {
    method: "DELETE",
  });
}

export async function decideSdlcGate(
  gateId: string,
  approve: boolean,
  note: string,
): Promise<SdlcGate> {
  const res = await api<{ gate: SdlcGate }>(
    `/api/sdlc/gates/${encodeURIComponent(gateId)}/decide`,
    {
      method: "POST",
      ...jsonBody({ approve, note, by: "user" }),
    },
  );
  return res.gate;
}

export async function listSdlcDispatchEvents(dispatchId: string): Promise<SdlcDispatchEvent[]> {
  const res = await api<{ events: SdlcDispatchEvent[] }>(
    `/api/sdlc/dispatches/${encodeURIComponent(dispatchId)}/events`,
  );
  return res.events;
}

export async function listSdlcTemplates(): Promise<SdlcWorkflowTemplate[]> {
  const res = await api<{ templates: SdlcWorkflowTemplate[] }>("/api/sdlc/templates");
  return res.templates;
}

export async function listSdlcBots(): Promise<SdlcBot[]> {
  const res = await api<{ bots: SdlcBot[] }>("/api/sdlc/bots");
  return res.bots;
}

export async function createSdlcBot(input: SdlcBotInput): Promise<SdlcBot> {
  const res = await api<{ bot: SdlcBot }>("/api/sdlc/bots", {
    method: "POST",
    ...jsonBody(input),
  });
  return res.bot;
}

export async function updateSdlcBot(key: string, input: SdlcBotInput): Promise<SdlcBot> {
  const res = await api<{ bot: SdlcBot }>(`/api/sdlc/bots/${encodeURIComponent(key)}`, {
    method: "PUT",
    ...jsonBody(input),
  });
  return res.bot;
}

export async function deleteSdlcBot(key: string): Promise<void> {
  await api<{ deleted: boolean }>(`/api/sdlc/bots/${encodeURIComponent(key)}`, {
    method: "DELETE",
  });
}

export async function listSdlcDrivers(): Promise<{
  profiles: SdlcDriverProfile[];
  drivers: SdlcDriverDescriptor[];
}> {
  return api<{ profiles: SdlcDriverProfile[]; drivers: SdlcDriverDescriptor[] }>(
    "/api/sdlc/drivers",
  );
}

export async function classifySdlcIntent(text: string): Promise<SdlcIntent> {
  const res = await api<{ intent: SdlcIntent }>("/api/sdlc/intent", {
    method: "POST",
    ...jsonBody({ text }),
  });
  return res.intent;
}

export function subscribeSdlcEvents(
  workItemId: string,
  onEvent: (event: SdlcEvent) => void,
  onState?: (connected: boolean) => void,
): () => void {
  const source = new EventSource(
    `/api/sdlc/events?work_item=${encodeURIComponent(workItemId)}`,
  );
  source.onopen = () => onState?.(true);
  source.onerror = () => onState?.(false);
  source.onmessage = (message) => {
    try {
      const event = JSON.parse(message.data) as SdlcEvent;
      if (event && event.type && event.type !== "ready") onEvent(event);
    } catch {
      // Ignore malformed frames; EventSource will keep the stream alive.
    }
  };
  return () => source.close();
}
