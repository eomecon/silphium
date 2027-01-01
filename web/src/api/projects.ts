import { api } from "../api";

export interface RepoCallStats {
  count: number;
  last_at?: string;
  by_tool: Record<string, number>;
}

export interface RepoProject {
  name: string;
  path: string;
  sources: string[];
  exists: boolean;
  is_git: boolean;
  calls: RepoCallStats;
}

export interface RepoBuiltinStatus {
  mcp_registered: boolean;
  skill_registered: boolean;
}

export interface RepoProjectsResponse {
  generated_at: string;
  scan_roots: string[] | null;
  projects: RepoProject[] | null;
  unattributed_calls: RepoCallStats;
  builtin: RepoBuiltinStatus;
}

export interface RepoLangCount {
  lang: string;
  files: number;
  symbols: number;
}

export interface RepoSummary {
  root: string;
  files: number;
  symbols: number;
  languages: RepoLangCount[] | null;
  skipped: number;
  truncated: boolean;
  elapsed_ms: number;
}

export interface RepoMapResult {
  root: string;
  scope: string;
  map: string;
  budget: number;
  tokens: number;
  truncated: boolean;
  files_indexed: number;
  files_shown: number;
  symbols_shown: number;
  skipped: number;
  elapsed_ms: number;
}

export interface RepoSearchHit {
  path: string;
  line: number;
  kind: string;
  signature: string;
}

export interface RepoSearchResult {
  root: string;
  scope: string;
  query: string;
  matches: number;
  truncated: boolean;
  files_indexed: number;
  defs_indexed: number;
  skipped: number;
  hits: RepoSearchHit[] | null;
}

function queryString(params: Record<string, string | number | boolean | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined) continue;
    const text = String(value);
    if (text !== "") search.set(key, text);
  }
  const raw = search.toString();
  return raw ? `?${raw}` : "";
}

export async function fetchRepoProjects(): Promise<RepoProjectsResponse> {
  const data = await api<RepoProjectsResponse>("/api/repo/projects");
  return {
    generated_at: data.generated_at,
    scan_roots: data.scan_roots ?? [],
    projects: (data.projects ?? []).map((p) => ({
      ...p,
      sources: p.sources ?? [],
      calls: { ...p.calls, by_tool: p.calls?.by_tool ?? {} },
    })),
    unattributed_calls: {
      ...data.unattributed_calls,
      by_tool: data.unattributed_calls?.by_tool ?? {},
    },
    builtin: {
      mcp_registered: Boolean(data.builtin?.mcp_registered),
      skill_registered: Boolean(data.builtin?.skill_registered),
    },
  };
}

export async function fetchRepoSummary(path: string): Promise<RepoSummary> {
  const data = await api<RepoSummary>("/api/repo/projects/summary" + queryString({ path }));
  return { ...data, languages: data.languages ?? [] };
}

export async function fetchRepoMap(
  path: string,
  opts: { tokens?: number; focus?: string } = {},
): Promise<RepoMapResult> {
  return api<RepoMapResult>(
    "/api/repo/projects/map" +
      queryString({ path, tokens: opts.tokens, focus: opts.focus?.trim() }),
  );
}

export async function searchRepoSymbols(
  path: string,
  opts: { q: string; kind?: string; limit?: number; refs?: boolean },
): Promise<RepoSearchResult> {
  const data = await api<RepoSearchResult>(
    "/api/repo/projects/search" +
      queryString({
        path,
        q: opts.q,
        kind: opts.kind,
        limit: opts.limit,
        refs: opts.refs ? "true" : undefined,
      }),
  );
  return { ...data, hits: data.hits ?? [] };
}
