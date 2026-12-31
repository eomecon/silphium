import { api } from "../api";

// Read-only client for the CMDB ledger API (GET only: the UI never writes).

export interface CICI {
  id?: string;
  key: string;
  type: string;
  name?: string;
  project?: string;
  env?: string;
  owner?: string;
  status: string;
  labels?: Record<string, string>;
  attrs?: Record<string, unknown>;
  source: string;
  rev: number;
  created_at: string;
  created_by?: string;
  updated_at: string;
  updated_by?: string;
}

export interface CISummary {
  key: string;
  type: string;
  name?: string;
  project?: string;
  env?: string;
  owner?: string;
  status: string;
  labels?: Record<string, string>;
  updated_at: string;
}

export interface CMDBRel {
  id?: string;
  from_key: string;
  rel: string;
  to_key: string;
  confidence: number;
  source: string;
  attrs?: Record<string, unknown>;
  created_at: string;
  created_by?: string;
  updated_at?: string;
  updated_by?: string;
}

export interface CMDBLink {
  id?: string;
  ci_key: string;
  ref_kind: string;
  ref_key: string;
  role?: string;
  source: string;
  created_at: string;
  created_by?: string;
}

export interface CMDBEvent {
  id?: string;
  ci_key: string;
  kind: string;
  actor: string;
  detail?: Record<string, unknown>;
  at: string;
}

export interface CMDBGraph {
  root: string;
  nodes: CISummary[];
  edges: CMDBRel[];
  truncated?: boolean;
}

export interface CMDBTargetRef {
  key: string;
  kind?: string;
  address?: string;
  port?: number;
  engine?: string;
  database?: string;
  enabled: boolean;
  missing?: boolean;
}

export interface CMDBDocRef {
  doc_id: string;
  title?: string;
  scope?: string;
  role?: string;
  missing?: boolean;
}

export interface CMDBContextPack {
  ci: CICI;
  neighbors: CMDBGraph;
  targets: CMDBTargetRef[];
  docs: CMDBDocRef[];
  recent_events: CMDBEvent[];
}

export interface CMDBSearchFilter {
  q?: string;
  type?: string;
  project?: string;
  env?: string;
  owner?: string;
  label?: string;
  status?: string;
  limit?: number;
}

function encodeKey(key: string): string {
  return encodeURIComponent(key);
}

function queryString(filter: Record<string, string | number | undefined>): string {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(filter)) {
    if (value === undefined) continue;
    const text = String(value).trim();
    if (text) params.set(key, text);
  }
  const raw = params.toString();
  return raw ? `?${raw}` : "";
}

export async function searchCMDB(
  filter: CMDBSearchFilter = {},
): Promise<{ items: CISummary[]; truncated: boolean }> {
  const data = await api<{ items: CISummary[] | null; truncated?: boolean }>(
    "/api/cmdb/cis" + queryString({ ...filter }),
  );
  return { items: data.items ?? [], truncated: Boolean(data.truncated) };
}

export async function getCMDB(
  key: string,
): Promise<{ ci: CICI; links: CMDBLink[] }> {
  const data = await api<{ ci: CICI; links: CMDBLink[] | null }>(
    `/api/cmdb/cis/${encodeKey(key)}`,
  );
  return { ci: data.ci, links: data.links ?? [] };
}

export async function getCMDBNeighbors(
  key: string,
  opts: { depth?: number; rel?: string; limit?: number } = {},
): Promise<CMDBGraph> {
  const data = await api<CMDBGraph>(
    `/api/cmdb/cis/${encodeKey(key)}/neighbors` + queryString({ ...opts }),
  );
  return {
    root: data.root,
    nodes: data.nodes ?? [],
    edges: data.edges ?? [],
    truncated: Boolean(data.truncated),
  };
}

export async function getCMDBContext(key: string): Promise<CMDBContextPack> {
  const data = await api<CMDBContextPack>(
    `/api/cmdb/cis/${encodeKey(key)}/context`,
  );
  return {
    ci: data.ci,
    neighbors: {
      root: data.neighbors?.root ?? key,
      nodes: data.neighbors?.nodes ?? [],
      edges: data.neighbors?.edges ?? [],
      truncated: Boolean(data.neighbors?.truncated),
    },
    targets: data.targets ?? [],
    docs: data.docs ?? [],
    recent_events: data.recent_events ?? [],
  };
}

export async function listCMDBEvents(
  key: string,
  limit = 20,
): Promise<CMDBEvent[]> {
  const data = await api<{ items: CMDBEvent[] | null }>(
    `/api/cmdb/cis/${encodeKey(key)}/events` + queryString({ limit }),
  );
  return data.items ?? [];
}
