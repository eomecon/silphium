import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useDeferredValue, useEffect, useMemo, useRef, useState } from "react";
import {
  fetchRepoMap,
  fetchRepoProjects,
  fetchRepoSummary,
  searchRepoSymbols,
  type RepoBuiltinStatus,
  type RepoMapResult,
  type RepoProject,
  type RepoSearchResult,
  type RepoSummary,
} from "../api/projects";
import { fmtDateTime } from "../constants";
import { PageHeader } from "../components/PageHeader";
import { Tooltip } from "../components/Tooltip";

const SOURCE_LABELS: Record<string, string> = {
  project: "项目记录",
  workspace: "工作区",
  session: "会话",
  work_item: "工作项",
  scan: "本机扫描",
};

const SOURCE_ORDER = ["project", "workspace", "session", "work_item", "scan"];

const TOOLS = ["repo_map", "repo_outline", "repo_search_symbol"] as const;

const SEARCH_KINDS = [
  { value: "", label: "全部" },
  { value: "function", label: "function" },
  { value: "method", label: "method" },
  { value: "type", label: "type" },
  { value: "class", label: "class" },
  { value: "interface", label: "interface" },
  { value: "struct", label: "struct" },
  { value: "enum", label: "enum" },
  { value: "const", label: "const" },
  { value: "var", label: "var" },
  { value: "module", label: "module" },
];

const EXTERNAL_AGENT_NOTE = "统计口径：近 7 天经 Silphium gateway 的调用；外部 agent 的调用不计入。";

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function sourceLabel(kind: string): string {
  return SOURCE_LABELS[kind] ?? kind;
}

function sortedSources(sources: string[]): string[] {
  return [...sources].sort((a, b) => {
    const ia = SOURCE_ORDER.indexOf(a);
    const ib = SOURCE_ORDER.indexOf(b);
    return (ia < 0 ? SOURCE_ORDER.length : ia) - (ib < 0 ? SOURCE_ORDER.length : ib);
  });
}

// The page runs in the user's local browser; abbreviate the home prefix so
// long paths stay readable in the list. The full path stays available in the
// title attribute and the detail panel.
function abbrPath(path: string): string {
  return path.replace(/^\/(?:Users|home)\/[^/]+/, "~");
}

function externalCommand(path: string): string {
  return `claude mcp add --scope user silphium-repo -- silphium mcp repo --root ${path}`;
}

function builtinRegistered(builtin: RepoBuiltinStatus): boolean {
  return builtin.mcp_registered && builtin.skill_registered;
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through to the legacy path
  }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

function SourceTags({ sources }: { sources: string[] }) {
  return (
    <>
      {sortedSources(sources).map((src) => (
        <span key={src} className="cmdb-label">
          {sourceLabel(src)}
        </span>
      ))}
    </>
  );
}

export function ProjectsPage() {
  const [selectedPath, setSelectedPath] = useState<string | null>(null);
  const [filter, setFilter] = useState("");
  const [refreshTick, setRefreshTick] = useState(0);
  const deferredFilter = useDeferredValue(filter);

  const projectsQuery = useQuery({
    queryKey: ["repo-projects"],
    queryFn: fetchRepoProjects,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const projects = useMemo(() => projectsQuery.data?.projects ?? [], [projectsQuery.data]);
  const filtered = useMemo(() => {
    const needle = deferredFilter.trim().toLowerCase();
    if (!needle) return projects;
    return projects.filter(
      (p) =>
        p.name.toLowerCase().includes(needle) ||
        p.path.toLowerCase().includes(needle) ||
        abbrPath(p.path).toLowerCase().includes(needle),
    );
  }, [projects, deferredFilter]);

  const selected = projects.find((p) => p.path === selectedPath) ?? null;
  const builtin = projectsQuery.data?.builtin ?? { mcp_registered: false, skill_registered: false };

  useEffect(() => {
    if (selectedPath && projectsQuery.data && !selected) {
      setSelectedPath(null);
    }
  }, [selectedPath, projectsQuery.data, selected]);

  const refresh = () => {
    void projectsQuery.refetch();
    setRefreshTick((n) => n + 1);
  };

  const data = projectsQuery.data;
  const registered = builtinRegistered(builtin);
  const unattributed = data?.unattributed_calls;

  return (
    <section className="page projects-page">
      <PageHeader
        title="项目"
        desc={<>
            本机已有的项目，以及 repo-map 的覆盖与调用情况。本页只读，增删改项目请到知识库、会话或工作区原处操作。
        </>}
        right={
          <>
            <div className="projects-head-tools">
              <Tooltip
                content={
                  registered
                    ? "silphium-repo 内置接入：MCP 与技能都已注册"
                    : `silphium-repo 内置接入：MCP ${builtin.mcp_registered ? "已注册" : "未注册"}；技能 ${builtin.skill_registered ? "已注册" : "未注册"}（重启 gateway 会自动注册）`
                }
              >
                <span className={"cmdb-badge " + (registered ? "ok" : "warn")}>
                  内置接入：{registered ? "已注册" : "未注册"}
                </span>
              </Tooltip>
              <button
                className="btn small"
                type="button"
                onClick={refresh}
                disabled={projectsQuery.isFetching}
              >
                {projectsQuery.isFetching ? "刷新中…" : "刷新"}
              </button>
            </div>
            <div>
              {data?.generated_at ? `数据生成于 ${fmtDateTime(data.generated_at)}` : "—"}
            </div>
          </>
        }
      />

      {projectsQuery.isError ? (
        <div className="cmdb-error" role="alert">
          <span>加载项目列表失败：{errorText(projectsQuery.error)}</span>
          <button className="btn small" type="button" onClick={() => void projectsQuery.refetch()}>
            重试
          </button>
        </div>
      ) : (
        <div className="cmdb-layout">
          <aside className="cmdb-list-panel" aria-label="项目列表">
            <div className="projects-filter">
              <input
                className="input"
                type="search"
                value={filter}
                placeholder="按名称或路径过滤"
                aria-label="过滤项目"
                onChange={(event) => setFilter(event.target.value)}
              />
            </div>
            <div className="cmdb-list-head">
              <span>项目</span>
              <span>
                {filtered.length}
                {filtered.length !== projects.length ? ` / ${projects.length}` : ""}
              </span>
            </div>
            <div className="cmdb-list">
              {projectsQuery.isLoading ? (
                <div className="cmdb-placeholder">加载中…</div>
              ) : projects.length === 0 ? (
                <div className="cmdb-placeholder">
                  还没有发现任何项目。可以在以下三处添加，然后点「刷新」：
                  <br />
                  1. 在知识库登记项目；
                  <br />
                  2. 在会话里绑定项目目录；
                  <br />
                  3. 在 <code>~/.silphium/config.toml</code> 的 <code>[repo] scan_roots</code>{" "}
                  配置扫描根（例如 <code>~/code</code>）。
                </div>
              ) : filtered.length === 0 ? (
                <div className="cmdb-placeholder">没有匹配的项目。</div>
              ) : (
                filtered.map((p) => (
                  <ProjectRow
                    key={p.path}
                    project={p}
                    active={p.path === selectedPath}
                    onSelect={() => setSelectedPath(p.path)}
                  />
                ))
              )}
            </div>
          </aside>

          <article className="cmdb-detail-card" aria-live="polite">
            {selected === null ? (
              <div className="empty-state">
                <h3>从左侧选择一个项目</h3>
                <p>选中后可以查看 repo-map 摘要、地图预览、符号搜索与近 7 天调用统计。</p>
              </div>
            ) : (
              <ProjectDetail
                key={selected.path}
                project={selected}
                builtin={builtin}
                refreshTick={refreshTick}
              />
            )}
          </article>
        </div>
      )}

      <footer className="projects-foot">
        {unattributed && unattributed.count > 0 && (
          <div>
            未归属调用 {unattributed.count} 次
            {unattributed.last_at ? `（最近 ${fmtDateTime(unattributed.last_at)}）` : ""}
            ：这些调用来自未绑定项目目录的会话，或所属目录已不在列表中。
          </div>
        )}
        <div>{EXTERNAL_AGENT_NOTE}</div>
      </footer>
    </section>
  );
}

function ProjectRow({
  project,
  active,
  onSelect,
}: {
  project: RepoProject;
  active: boolean;
  onSelect: () => void;
}) {
  const callCount = project.calls?.count ?? 0;
  return (
    <button
      type="button"
      className={"cmdb-item projects-item" + (active ? " active" : "")}
      aria-pressed={active}
      onClick={onSelect}
    >
      <div className="cmdb-item-head">
        <span className="cmdb-item-key">{project.name}</span>
        {callCount > 0 && (
          <Tooltip content="近 7 天经 Silphium 调用 repo-map 的次数（repo_map / repo_search_symbol）" focusable={false}>
            <span className="cmdb-badge ok">近 7 天 {callCount} 次</span>
          </Tooltip>
        )}
      </div>
      <Tooltip content={project.path} focusable={false}>
        <span className="projects-path">{abbrPath(project.path)}</span>
      </Tooltip>
      <div className="projects-tags">
        <SourceTags sources={project.sources} />
        {!project.exists && <span className="cmdb-badge warn">目录不存在</span>}
      </div>
    </button>
  );
}

interface MapState {
  loading: boolean;
  error: string | null;
  data: RepoMapResult | null;
}

interface SearchState {
  loading: boolean;
  error: string | null;
  data: RepoSearchResult | null;
  searched: boolean;
}

function ProjectDetail({
  project,
  builtin,
  refreshTick,
}: {
  project: RepoProject;
  builtin: RepoBuiltinStatus;
  refreshTick: number;
}) {
  const [copied, setCopied] = useState(false);
  const copyTimer = useRef<number | null>(null);

  const summaryQuery = useQuery({
    queryKey: ["repo-summary", project.path],
    queryFn: () => fetchRepoSummary(project.path),
    enabled: project.exists,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const [tokensInput, setTokensInput] = useState("1024");
  const [focusInput, setFocusInput] = useState("");
  const [mapState, setMapState] = useState<MapState>({ loading: false, error: null, data: null });
  const mapSeq = useRef(0);
  const lastMap = useRef<{ tokens: string; focus: string } | null>(null);

  const [searchQ, setSearchQ] = useState("");
  const [searchKind, setSearchKind] = useState("");
  const [searchState, setSearchState] = useState<SearchState>({
    loading: false,
    error: null,
    data: null,
    searched: false,
  });
  const searchSeq = useRef(0);
  const lastSearch = useRef<{ q: string; kind: string } | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
    };
  }, []);

  const runMap = async (tokens: string, focus: string) => {
    lastMap.current = { tokens, focus };
    const trimmed = tokens.trim();
    const num = Number(trimmed);
    if (trimmed === "" || !Number.isFinite(num) || !Number.isInteger(num)) {
      setMapState({ loading: false, error: `tokens 必须是整数：${tokens}`, data: null });
      return;
    }
    const seq = ++mapSeq.current;
    setMapState((prev) => ({ ...prev, loading: true, error: null }));
    try {
      const data = await fetchRepoMap(project.path, { tokens: num, focus });
      if (seq === mapSeq.current) setMapState({ loading: false, error: null, data });
    } catch (error) {
      if (seq === mapSeq.current) {
        setMapState({ loading: false, error: errorText(error), data: null });
      }
    }
  };

  const runSearch = async (q: string, kind: string) => {
    const query = q.trim();
    lastSearch.current = { q, kind };
    if (!query) {
      setSearchState({ loading: false, error: "请输入要搜索的符号名", data: null, searched: true });
      return;
    }
    const seq = ++searchSeq.current;
    setSearchState((prev) => ({ ...prev, loading: true, error: null, searched: true }));
    try {
      const data = await searchRepoSymbols(project.path, { q: query, kind: kind || undefined });
      if (seq === searchSeq.current) setSearchState({ loading: false, error: null, data, searched: true });
    } catch (error) {
      if (seq === searchSeq.current) {
        setSearchState({ loading: false, error: errorText(error), data: null, searched: true });
      }
    }
  };

  // 「刷新」 re-pulls everything the detail currently shows.
  useEffect(() => {
    if (refreshTick === 0) return;
    if (project.exists) void summaryQuery.refetch();
    if (lastMap.current) void runMap(lastMap.current.tokens, lastMap.current.focus);
    if (lastSearch.current) void runSearch(lastSearch.current.q, lastSearch.current.kind);
    // runMap / runSearch read stable refs and props only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshTick]);

  const handleCopy = async () => {
    const ok = await copyText(externalCommand(project.path));
    if (!ok) return;
    setCopied(true);
    if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
    copyTimer.current = window.setTimeout(() => setCopied(false), 2000);
  };

  const registered = builtinRegistered(builtin);
  const callCount = project.calls?.count ?? 0;
  const byTool = project.calls?.by_tool ?? {};

  return (
    <>
      <header className="cmdb-detail-head">
        <div className="cmdb-detail-title-wrap">
          <h2 className="cmdb-detail-title">{project.name}</h2>
          <div className="cmdb-detail-sub">
            <code>{project.path}</code>
          </div>
          <div className="cmdb-detail-badges projects-tags">
            <SourceTags sources={project.sources} />
            <Tooltip
              content={
                project.exists
                  ? "本机目录存在，repo-map 可以读取"
                  : "本机找不到这个目录，repo-map 暂时无法读取"
              }
            >
              <span className={project.exists ? "cmdb-badge ok" : "cmdb-badge warn"}>
                {project.exists ? "目录存在" : "目录不存在"}
              </span>
            </Tooltip>
            <Tooltip
              content={
                project.is_git
                  ? "Git 仓库：目录里有 .git"
                  : "非 Git 目录：仍可建 repo-map，但没有提交历史"
              }
            >
              <span className="cmdb-badge ok">{project.is_git ? "Git 仓库" : "非 Git 目录"}</span>
            </Tooltip>
          </div>
        </div>
      </header>

      <section className="cmdb-section" aria-label="概览">
        <div className="cmdb-section-head">
          <h3>概览</h3>
        </div>
        <dl className="cmdb-kv">
          <dt>完整路径</dt>
          <dd>
            <code>{project.path}</code>
          </dd>
          <dt>来源</dt>
          <dd>
            {sortedSources(project.sources)
              .map(sourceLabel)
              .join("、") || "—"}
          </dd>
          <dt>目录 / Git</dt>
          <dd>
            {project.exists ? "目录存在" : "目录不存在"}
            {" · "}
            {project.is_git ? "Git 仓库" : "非 Git 目录"}
          </dd>
          <dt>内置接入</dt>
          <dd>
            silphium-repo：{registered ? "已注册" : "未注册"}
            {!registered && "（重启 gateway 会自动注册 MCP 与技能）"}
          </dd>
        </dl>
        <div className="projects-cmd">
          <code>{externalCommand(project.path)}</code>
          <button className="btn small" type="button" onClick={() => void handleCopy()}>
            {copied ? "已复制" : "复制外部接入命令"}
          </button>
        </div>
        <p className="projects-note">
          在外部 Claude Code 等 agent 里使用上面的命令接入本项目的 repo-map；本页的页面预览与搜索展示的是同一套
          repo-map 输出（只读，不含函数体与敏感文件）。
        </p>
      </section>

      {!project.exists ? (
        <section className="cmdb-section" aria-label="repo-map 摘要">
          <div className="cmdb-section-head">
            <h3>repo-map 摘要</h3>
          </div>
          <p className="cmdb-empty-line">目录不存在，无法读取 repo-map 摘要。目录恢复后点「刷新」。</p>
        </section>
      ) : (
        <>
          <SummarySection query={summaryQuery} />
          <section className="cmdb-section" aria-label="地图预览">
            <div className="cmdb-section-head">
              <h3>地图预览</h3>
              <span className="cmdb-section-desc">等价于 repo_map；默认 1024 tokens</span>
            </div>
            <div className="projects-form-row">
              <label className="cmdb-field">
                <span>tokens（200–8000）</span>
                <input
                  className="input cmdb-field-input projects-num"
                  inputMode="numeric"
                  value={tokensInput}
                  onChange={(event) => setTokensInput(event.target.value)}
                />
              </label>
              <label className="cmdb-field projects-focus-field">
                <span>focus（可选关键词）</span>
                <input
                  className="input cmdb-field-input"
                  value={focusInput}
                  placeholder="例如 gateway / auth"
                  onChange={(event) => setFocusInput(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") void runMap(tokensInput, focusInput);
                  }}
                />
              </label>
              <button
                className="btn small"
                type="button"
                disabled={mapState.loading}
                onClick={() => void runMap(tokensInput, focusInput)}
              >
                {mapState.loading ? "生成中…" : mapState.data ? "重新生成" : "查看地图"}
              </button>
            </div>
            {mapState.error && (
              <div className="cmdb-error" role="alert">
                <span>无法生成地图：{mapState.error}</span>
                <button
                  className="btn small"
                  type="button"
                  onClick={() => void runMap(tokensInput, focusInput)}
                >
                  重试
                </button>
              </div>
            )}
            {mapState.data && (
              <>
                <div className="projects-map-meta">
                  <span>
                    tokens {mapState.data.tokens} / 预算 {mapState.data.budget}
                  </span>
                  <span>
                    文件 {mapState.data.files_shown} / {mapState.data.files_indexed}
                  </span>
                  <span>符号 {mapState.data.symbols_shown}</span>
                  <span>跳过 {mapState.data.skipped}</span>
                  <span>耗时 {mapState.data.elapsed_ms} ms</span>
                  {mapState.data.truncated && <span className="cmdb-badge warn">truncated</span>}
                </div>
                <pre className="projects-map" tabIndex={0} aria-label="repo-map 文本结果">
                  {mapState.data.map}
                </pre>
              </>
            )}
          </section>

          <section className="cmdb-section" aria-label="符号搜索">
            <div className="cmdb-section-head">
              <h3>符号搜索</h3>
              <span className="cmdb-section-desc">等价于 repo_search_symbol；最多 128 个字符</span>
            </div>
            <div className="projects-form-row">
              <label className="cmdb-field projects-search-field">
                <span>符号名</span>
                <input
                  className="input cmdb-field-input"
                  value={searchQ}
                  placeholder="例如 OutlineFile"
                  onChange={(event) => setSearchQ(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") void runSearch(searchQ, searchKind);
                  }}
                />
              </label>
              <label className="cmdb-field">
                <span>种类</span>
                <select
                  className="input cmdb-field-input cmdb-mini-select"
                  value={searchKind}
                  onChange={(event) => setSearchKind(event.target.value)}
                >
                  {SEARCH_KINDS.map((k) => (
                    <option key={k.value} value={k.value}>
                      {k.label}
                    </option>
                  ))}
                </select>
              </label>
              <button
                className="btn small"
                type="button"
                disabled={searchState.loading}
                onClick={() => void runSearch(searchQ, searchKind)}
              >
                {searchState.loading ? "搜索中…" : "搜索"}
              </button>
            </div>
            {searchState.error && (
              <div className="cmdb-error" role="alert">
                <span>搜索失败：{searchState.error}</span>
              </div>
            )}
            {searchState.data && !searchState.error && (
              <>
                <div className="projects-map-meta">
                  <span>
                    命中 {searchState.data.matches}
                    {searchState.data.truncated ? "+" : ""} 个
                  </span>
                  <span>
                    索引 {searchState.data.files_indexed} 个文件 / {searchState.data.defs_indexed} 个定义
                  </span>
                  <span>跳过 {searchState.data.skipped}</span>
                </div>
                {(searchState.data.hits ?? []).length === 0 ? (
                  <p className="cmdb-empty-line">没有找到符号。</p>
                ) : (
                  <div className="table-region cmdb-table-region" tabIndex={0}>
                    <table className="data-table cmdb-table projects-hits">
                      <thead>
                        <tr>
                          <th>位置</th>
                          <th>种类</th>
                          <th>签名</th>
                        </tr>
                      </thead>
                      <tbody>
                        {(searchState.data.hits ?? []).map((hit, i) => (
                          <tr key={`${hit.path}:${hit.line}:${i}`}>
                            <td>
                              <code>
                                {hit.path}:{hit.line}
                              </code>
                            </td>
                            <td>{hit.kind}</td>
                            <td>
                              <code>{hit.signature}</code>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            )}
            {searchState.searched &&
              !searchState.loading &&
              !searchState.error &&
              !searchState.data && (
                <p className="cmdb-empty-line">没有找到符号。</p>
              )}
          </section>
        </>
      )}

      <section className="cmdb-section" aria-label="近 7 天调用">
        <div className="cmdb-section-head">
          <h3>近 7 天调用</h3>
          <span className="cmdb-section-desc">
            {callCount > 0 ? `最近一次 ${project.calls.last_at ? fmtDateTime(project.calls.last_at) : "—"}` : "无调用"}
          </span>
        </div>
        {callCount === 0 ? (
          <p className="cmdb-empty-line">
            近 7 天没有经 Silphium 的 repo-map 调用记录。在绑定了该项目目录的会话里调用 repo_map /
            repo_outline / repo_search_symbol 后会出现在这里（外部 agent 的调用不计入）。
          </p>
        ) : (
          <>
            <dl className="cmdb-kv">
              <dt>调用次数</dt>
              <dd>{callCount}</dd>
              <dt>最近一次</dt>
              <dd>{project.calls.last_at ? fmtDateTime(project.calls.last_at) : "—"}</dd>
            </dl>
            <table className="data-table cmdb-table projects-tools">
              <thead>
                <tr>
                  <th>工具</th>
                  <th>次数</th>
                </tr>
              </thead>
              <tbody>
                {TOOLS.map((tool) => (
                  <tr key={tool}>
                    <td>
                      <code>{tool}</code>
                    </td>
                    <td>{byTool[tool] ?? 0}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </>
        )}
      </section>
    </>
  );
}

function SummarySection({ query }: { query: UseQueryResult<RepoSummary> }) {
  const sum = query.data;
  return (
    <section className="cmdb-section" aria-label="repo-map 摘要">
      <div className="cmdb-section-head">
        <h3>repo-map 摘要</h3>
        <span className="cmdb-section-desc">
          {query.isFetching ? "统计中…" : "只统计定义，不含函数体"}
        </span>
      </div>
      {query.isError && !sum ? (
        <div className="cmdb-error" role="alert">
          <span>无法读取 repo-map 摘要：{errorText(query.error)}</span>
          <button className="btn small" type="button" onClick={() => void query.refetch()}>
            重试
          </button>
        </div>
      ) : !sum ? (
        <p className="cmdb-empty-line">加载中…</p>
      ) : (
        <>
          <div className="projects-stats">
            <div className="projects-stat">
              <div className="projects-stat-value">{sum.files}</div>
              <div className="projects-stat-label">文件</div>
            </div>
            <div className="projects-stat">
              <div className="projects-stat-value">{sum.symbols}</div>
              <div className="projects-stat-label">定义</div>
            </div>
            <div className="projects-stat">
              <div className="projects-stat-value">{sum.skipped}</div>
              <div className="projects-stat-label">跳过</div>
            </div>
            <div className="projects-stat">
              <div className="projects-stat-value">{sum.elapsed_ms} ms</div>
              <div className="projects-stat-label">耗时</div>
            </div>
          </div>
          {sum.truncated && (
            <p className="projects-note">
              <span className="cmdb-badge warn">truncated</span>{" "}
              文件数超过上限，只统计了前 {sum.files} 个文件。
            </p>
          )}
          {(sum.languages ?? []).length === 0 ? (
            <p className="cmdb-empty-line">没有可统计的源码文件（支持 Go / TypeScript / TSX / JavaScript / Python）。</p>
          ) : (
            <table className="data-table cmdb-table projects-langs">
              <thead>
                <tr>
                  <th>语言</th>
                  <th>文件数</th>
                  <th>定义数</th>
                </tr>
              </thead>
              <tbody>
                {(sum.languages ?? []).map((lc) => (
                  <tr key={lc.lang}>
                    <td>{lc.lang}</td>
                    <td>{lc.files}</td>
                    <td>{lc.symbols}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
    </section>
  );
}
