import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useDeferredValue, useState } from "react";
import {
  getCMDB,
  getCMDBContext,
  getCMDBNeighbors,
  listCMDBEvents,
  searchCMDB,
  type CICI,
  type CMDBEvent,
  type CMDBGraph,
  type CMDBLink,
  type CISummary,
} from "../api/cmdb";
import { useDocumentVisible } from "../components/Toasts";
import { fmtDateTime } from "../constants";
import { PageHeader } from "../components/PageHeader";
import { Tooltip } from "../components/Tooltip";

const CI_TYPES = [
  "service",
  "host",
  "database",
  "kube_cluster",
  "kube_namespace",
  "workload",
  "domain",
] as const;

const TYPE_LABELS: Record<string, string> = {
  service: "服务",
  host: "主机",
  database: "数据库",
  kube_cluster: "K8s 集群",
  kube_namespace: "K8s 命名空间",
  workload: "工作负载",
  domain: "域名",
};

const RELS = ["runs_on", "connects_to", "depends_on", "member_of", "exposes"] as const;

const REL_LABELS: Record<string, string> = {
  runs_on: "运行在",
  connects_to: "连接",
  depends_on: "依赖",
  member_of: "属于",
  exposes: "暴露",
};

const EVENT_LABELS: Record<string, string> = {
  ci_created: "创建 CI",
  ci_updated: "更新 CI",
  ci_retired: "退役",
  ci_restored: "恢复",
  rel_added: "新增关系",
  rel_removed: "删除关系",
  link_added: "新增绑定",
  link_removed: "删除绑定",
};

function typeLabel(type: string): string {
  return TYPE_LABELS[type] ?? type;
}

function relLabel(rel: string): string {
  return REL_LABELS[rel] ?? rel;
}

function eventLabel(kind: string): string {
  return EVENT_LABELS[kind] ?? kind;
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function detailText(detail: Record<string, unknown> | undefined): string {
  if (!detail) return "";
  const entries = Object.entries(detail).filter(([, value]) => value !== undefined && value !== null && value !== "");
  if (entries.length === 0) return "";
  return entries
    .map(([key, value]) => `${key}=${typeof value === "object" ? JSON.stringify(value) : String(value)}`)
    .join("  ");
}

function statusClass(status: string): string {
  return status === "retired" ? "cmdb-badge warn" : "cmdb-badge ok";
}

const CI_STATUS_TIPS: Record<string, string> = {
  active: "在役：当前可用的配置项",
  retired: "已退役：保留历史记录，不再使用",
};

const CI_SOURCE_TIPS: Record<string, string> = {
  manual: "来源 manual：手工登记（CLI 或同步脚本写入）",
  discovered: "来源 discovered：自动发现",
  imported: "来源 imported：导入（种子或批量导入）",
};

function QueryError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <div className="cmdb-error" role="alert">
      <span>加载失败：{errorText(error)}</span>
      <button className="btn small" type="button" onClick={onRetry}>
        重试
      </button>
    </div>
  );
}

function ListItem({
  ci,
  active,
  onSelect,
}: {
  ci: CISummary;
  active: boolean;
  onSelect: () => void;
}) {
  const labels = Object.entries(ci.labels ?? {});
  const meta: string[] = [];
  if (ci.project) meta.push(`project ${ci.project}`);
  if (ci.env) meta.push(`env ${ci.env}`);
  if (ci.owner) meta.push(`owner ${ci.owner}`);
  return (
    <button
      type="button"
      className={"cmdb-item" + (active ? " active" : "")}
      aria-pressed={active}
      onClick={onSelect}
    >
      <div className="cmdb-item-head">
        <span className="cmdb-item-key">{ci.key}</span>
        <Tooltip content={CI_STATUS_TIPS[ci.status] ?? ci.status} focusable={false}>
          <span className={statusClass(ci.status)}>{ci.status}</span>
        </Tooltip>
      </div>
      <div className="cmdb-item-sub">
        {ci.name || typeLabel(ci.type)} <span className="muted">· {ci.type}</span>
      </div>
      {meta.length > 0 && <div className="cmdb-item-meta">{meta.join(" · ")}</div>}
      {labels.length > 0 && (
        <div className="cmdb-item-meta cmdb-item-labels">
          {labels.map(([k, v]) => (
            <span key={k} className="cmdb-label">
              {k}:{v}
            </span>
          ))}
        </div>
      )}
    </button>
  );
}

function NeighborsSection({
  graph,
  depth,
  rel,
  loading,
  error,
  onDepth,
  onRel,
  onRetry,
}: {
  graph: CMDBGraph | undefined;
  depth: number;
  rel: string;
  loading: boolean;
  error: unknown;
  onDepth: (depth: number) => void;
  onRel: (rel: string) => void;
  onRetry: () => void;
}) {
  const edges = graph?.edges ?? [];
  return (
    <section className="cmdb-section">
      <div className="cmdb-section-head">
        <h3>邻居</h3>
        <div className="cmdb-section-tools">
          <span className="cmdb-toggle" role="group" aria-label="跳数">
            {[1, 2].map((value) => (
              <button
                key={value}
                type="button"
                className={"cmdb-toggle-btn" + (depth === value ? " active" : "")}
                aria-pressed={depth === value}
                onClick={() => onDepth(value)}
              >
                {value} 跳
              </button>
            ))}
          </span>
          <select
            className="input cmdb-mini-select"
            aria-label="按关系过滤"
            value={rel}
            onChange={(event) => onRel(event.target.value)}
          >
            <option value="">全部关系</option>
            {RELS.map((value) => (
              <option key={value} value={value}>
                {relLabel(value)}（{value}）
              </option>
            ))}
          </select>
          {graph?.truncated && (
            <Tooltip content="关系图节点超过展示上限，只显示前一部分">
              <span className="cmdb-badge warn">truncated</span>
            </Tooltip>
          )}
          <span className="cmdb-section-desc">
            {loading
              ? "加载中…"
              : graph
                ? `${graph.nodes.length} 节点 · ${graph.edges.length} 边`
                : ""}
          </span>
        </div>
      </div>
      {error ? (
        <QueryError error={error} onRetry={onRetry} />
      ) : !loading && edges.length === 0 ? (
        <p className="cmdb-empty-line">这个范围内没有登记关系。</p>
      ) : (
        <div className="table-region cmdb-table-region" tabIndex={0}>
          <table className="data-table cmdb-table">
            <thead>
              <tr>
                <th>from</th>
                <th>关系</th>
                <th>to</th>
                <th>置信度</th>
                <th>来源</th>
              </tr>
            </thead>
            <tbody>
              {edges.map((edge) => (
                <tr key={edge.id ?? `${edge.from_key}|${edge.rel}|${edge.to_key}`}>
                  <td>
                    <code>{edge.from_key}</code>
                  </td>
                  <td>
                    {relLabel(edge.rel)} <span className="muted">{edge.rel}</span>
                  </td>
                  <td>
                    <code>{edge.to_key}</code>
                  </td>
                  <td>{edge.confidence > 0 ? edge.confidence.toFixed(2) : "—"}</td>
                  <td>{edge.source}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function EventsSection({
  events,
  loading,
  error,
  onRetry,
}: {
  events: CMDBEvent[];
  loading: boolean;
  error: unknown;
  onRetry: () => void;
}) {
  return (
    <section className="cmdb-section">
      <div className="cmdb-section-head">
        <h3>变更事件</h3>
        <span className="cmdb-section-desc">{loading ? "加载中…" : `最近 ${events.length} 条`}</span>
      </div>
      {error ? (
        <QueryError error={error} onRetry={onRetry} />
      ) : !loading && events.length === 0 ? (
        <p className="cmdb-empty-line">暂无事件。</p>
      ) : (
        <ol className="cmdb-events">
          {events.map((event) => {
            const detail = detailText(event.detail);
            return (
              <li key={event.id ?? `${event.kind}-${event.at}`} className="cmdb-event">
                <div className="cmdb-event-head">
                  <span className="cmdb-event-kind">
                    {eventLabel(event.kind)} <span className="muted">{event.kind}</span>
                  </span>
                  <span className="cmdb-event-meta">
                    {event.actor} · {fmtDateTime(event.at)}
                  </span>
                </div>
                {detail && <code className="cmdb-event-detail">{detail}</code>}
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

function DetailBody({
  ci,
  links,
  targets,
  docs,
  contextLoading,
  contextError,
  onRetryContext,
}: {
  ci: CICI;
  links: CMDBLink[];
  targets: { key: string; kind?: string; address?: string; port?: number; engine?: string; database?: string; enabled: boolean; missing?: boolean }[];
  docs: { doc_id: string; title?: string; scope?: string; role?: string; missing?: boolean }[];
  contextLoading: boolean;
  contextError: unknown;
  onRetryContext: () => void;
}) {
  const labels = Object.entries(ci.labels ?? {});
  const attrs = Object.entries(ci.attrs ?? {});
  const otherLinks = links.filter((link) => link.ref_kind !== "access_target" && link.ref_kind !== "doc");
  return (
    <>
      <header className="cmdb-detail-head">
        <div className="cmdb-detail-title-wrap">
          <h2 className="cmdb-detail-title">{ci.name || ci.key}</h2>
          <div className="cmdb-detail-sub">
            <code>{ci.key}</code>
            <span>·</span>
            <span>
              {typeLabel(ci.type)}（{ci.type}）
            </span>
          </div>
        </div>
        <div className="cmdb-detail-badges">
          <Tooltip content={CI_STATUS_TIPS[ci.status] ?? ci.status}>
            <span className={statusClass(ci.status)}>{ci.status}</span>
          </Tooltip>
          <Tooltip content={`修订号：每次写操作 +1，当前是第 ${ci.rev} 版`}>
            <span className="cmdb-badge">rev {ci.rev}</span>
          </Tooltip>
          <Tooltip content={CI_SOURCE_TIPS[ci.source] ?? `来源：${ci.source}`}>
            <span className="cmdb-badge">{ci.source}</span>
          </Tooltip>
        </div>
      </header>

      <section className="cmdb-section">
        <div className="cmdb-section-head">
          <h3>属性</h3>
        </div>
        <dl className="cmdb-kv">
          <dt>name</dt>
          <dd>{ci.name || "—"}</dd>
          <dt>project / env</dt>
          <dd>{[ci.project, ci.env].filter(Boolean).join(" · ") || "—"}</dd>
          <dt>owner</dt>
          <dd>{ci.owner || "—"}</dd>
          <dt>labels</dt>
          <dd>
            {labels.length === 0 ? (
              "—"
            ) : (
              <span className="cmdb-label-list">
                {labels.map(([key, value]) => (
                  <span key={key} className="cmdb-label">
                    {key}:{value}
                  </span>
                ))}
              </span>
            )}
          </dd>
          <dt>attrs</dt>
          <dd>
            {attrs.length === 0 ? (
              "—"
            ) : (
              <span className="cmdb-attr-list">
                {attrs.map(([key, value]) => (
                  <code key={key} className="cmdb-attr">
                    {key}={typeof value === "object" ? JSON.stringify(value) : String(value)}
                  </code>
                ))}
              </span>
            )}
          </dd>
          <dt>created</dt>
          <dd>
            {fmtDateTime(ci.created_at)}
            {ci.created_by ? ` · ${ci.created_by}` : ""}
          </dd>
          <dt>updated</dt>
          <dd>
            {fmtDateTime(ci.updated_at)}
            {ci.updated_by ? ` · ${ci.updated_by}` : ""}
          </dd>
        </dl>
      </section>

      <section className="cmdb-section">
        <div className="cmdb-section-head">
          <h3>绑定的 access 目标</h3>
          <span className="cmdb-section-desc">{contextLoading ? "加载中…" : `${targets.length} 个`}</span>
        </div>
        {contextError ? (
          <QueryError error={contextError} onRetry={onRetryContext} />
        ) : targets.length === 0 ? (
          <p className="cmdb-empty-line">{contextLoading ? "加载中…" : "没有绑定 access 目标。"}</p>
        ) : (
          <div className="cmdb-bind-list">
            {targets.map((target) => {
              const where = target.address
                ? target.port
                  ? `${target.address}:${target.port}`
                  : target.address
                : "";
              return (
                <div key={target.key} className={"cmdb-bind" + (target.missing ? " missing" : "")}>
                  <div className="cmdb-bind-head">
                    <code>{target.key}</code>
                    {target.kind && <span className="cmdb-badge">{target.kind}</span>}
                    <span className={target.enabled ? "cmdb-badge ok" : "cmdb-badge"}>
                      {target.enabled ? "enabled" : "disabled"}
                    </span>
                    {target.missing && <span className="cmdb-badge warn">missing</span>}
                  </div>
                  <div className="cmdb-bind-meta">
                    {[where, target.engine, target.database].filter(Boolean).join(" · ") || "—"}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      <section className="cmdb-section">
        <div className="cmdb-section-head">
          <h3>绑定的文档</h3>
          <span className="cmdb-section-desc">{contextLoading ? "加载中…" : `${docs.length} 个`}</span>
        </div>
        {contextError ? null : docs.length === 0 ? (
          <p className="cmdb-empty-line">{contextLoading ? "加载中…" : "没有绑定文档。"}</p>
        ) : (
          <ul className="cmdb-bind-list">
            {docs.map((doc) => (
              <li key={doc.doc_id} className={"cmdb-bind" + (doc.missing ? " missing" : "")}>
                <div className="cmdb-bind-head">
                  <span>{doc.title || (doc.missing ? "文档不存在" : "（无标题）")}</span>
                  {doc.role && <span className="cmdb-badge">{doc.role}</span>}
                  {doc.missing && <span className="cmdb-badge warn">missing</span>}
                </div>
                <div className="cmdb-bind-meta">
                  <code>{doc.doc_id}</code>
                  {doc.scope ? ` · ${doc.scope}` : ""}
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>

      {otherLinks.length > 0 && (
        <section className="cmdb-section">
          <div className="cmdb-section-head">
            <h3>其他绑定</h3>
            <span className="cmdb-section-desc">{otherLinks.length} 个</span>
          </div>
          <div className="table-region cmdb-table-region" tabIndex={0}>
            <table className="data-table cmdb-table">
              <thead>
                <tr>
                  <th>ref_kind</th>
                  <th>ref_key</th>
                  <th>role</th>
                  <th>source</th>
                </tr>
              </thead>
              <tbody>
                {otherLinks.map((link) => (
                  <tr key={`${link.ref_kind}|${link.ref_key}`}>
                    <td>{link.ref_kind}</td>
                    <td>
                      <code>{link.ref_key}</code>
                    </td>
                    <td>{link.role || "—"}</td>
                    <td>{link.source}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}

export function CMDBPage() {
  const visible = useDocumentVisible();
  const queryClient = useQueryClient();
  const [q, setQ] = useState("");
  const [type, setType] = useState("");
  const [status, setStatus] = useState("active");
  const [env, setEnv] = useState("");
  const [project, setProject] = useState("");
  const [owner, setOwner] = useState("");
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [depth, setDepth] = useState(1);
  const [rel, setRel] = useState("");
  const deferredQ = useDeferredValue(q);

  const listQuery = useQuery({
    queryKey: ["cmdb-list", deferredQ, type, status, env, project, owner],
    queryFn: () =>
      searchCMDB({
        q: deferredQ,
        type,
        status,
        env,
        project,
        owner,
        limit: 100,
      }),
    refetchInterval: visible ? 15000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const items = listQuery.data?.items ?? [];
  const truncated = Boolean(listQuery.data?.truncated);
  const activeKey = selectedKey ?? items[0]?.key ?? null;

  const detailQuery = useQuery({
    queryKey: ["cmdb-detail", activeKey],
    queryFn: () => getCMDB(activeKey ?? ""),
    enabled: activeKey !== null,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const contextQuery = useQuery({
    queryKey: ["cmdb-context", activeKey],
    queryFn: () => getCMDBContext(activeKey ?? ""),
    enabled: activeKey !== null,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const neighborsQuery = useQuery({
    queryKey: ["cmdb-neighbors", activeKey, depth, rel],
    queryFn: () => getCMDBNeighbors(activeKey ?? "", { depth, rel: rel || undefined }),
    enabled: activeKey !== null,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const eventsQuery = useQuery({
    queryKey: ["cmdb-events", activeKey],
    queryFn: () => listCMDBEvents(activeKey ?? "", 20),
    enabled: activeKey !== null,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const refresh = useMutation({
    mutationFn: () => queryClient.invalidateQueries({ queryKey: ["cmdb-"] }),
  });

  const detail = detailQuery.data;
  const context = contextQuery.data;
  const currentCI = detail?.ci ?? context?.ci;
  const links = detail?.links ?? [];

  return (
    <section className="page cmdb-page">
      <PageHeader
        title="配置项台账"
        desc={<>
            只读浏览配置项（CI）、关系、到 access 目标与文档的绑定和变更事件；写操作请用{" "}
            <code>silphium cmdb …</code> CLI。此页不展示任何凭据。
        </>}
        right={
          <>
            {listQuery.isFetching
              ? "刷新中…"
              : listQuery.dataUpdatedAt
                ? `更新于 ${fmtDateTime(listQuery.dataUpdatedAt)}`
                : "—"}
            <div>
              <button
                className="btn small"
                type="button"
                onClick={() => refresh.mutate()}
                disabled={refresh.isPending}
              >
                刷新
              </button>
            </div>
          </>
        }
      />

      <div className="cmdb-toolbar" role="search">
        <input
          className="input cmdb-search"
          type="search"
          aria-label="搜索配置项"
          placeholder="搜索 key / 名称 / 负责人 / 项目（如 payment）"
          value={q}
          onChange={(event) => setQ(event.target.value)}
        />
        <label className="cmdb-field">
          <span>类型</span>
          <select
            className="input"
            value={type}
            onChange={(event) => setType(event.target.value)}
          >
            <option value="">全部类型</option>
            {CI_TYPES.map((value) => (
              <option key={value} value={value}>
                {typeLabel(value)}（{value}）
              </option>
            ))}
          </select>
        </label>
        <label className="cmdb-field">
          <span>状态</span>
          <select
            className="input"
            value={status}
            onChange={(event) => setStatus(event.target.value)}
          >
            <option value="active">active</option>
            <option value="retired">retired</option>
            <option value="all">全部</option>
          </select>
        </label>
        <label className="cmdb-field">
          <span>env</span>
          <input
            className="input cmdb-field-input"
            value={env}
            placeholder="prod"
            onChange={(event) => setEnv(event.target.value)}
          />
        </label>
        <label className="cmdb-field">
          <span>project</span>
          <input
            className="input cmdb-field-input"
            value={project}
            placeholder="pay"
            onChange={(event) => setProject(event.target.value)}
          />
        </label>
        <label className="cmdb-field">
          <span>owner</span>
          <input
            className="input cmdb-field-input"
            value={owner}
            placeholder="team-pay"
            onChange={(event) => setOwner(event.target.value)}
          />
        </label>
        <span className="cmdb-toolbar-meta">
          {listQuery.isFetching
            ? "加载中…"
            : `${items.length} 个 CI${truncated ? "（已截断，请缩小过滤条件）" : ""}`}
        </span>
      </div>

      {listQuery.isError && (
        <QueryError error={listQuery.error} onRetry={() => void listQuery.refetch()} />
      )}

      <div className="cmdb-layout">
        <aside className="cmdb-list-panel" aria-label="配置项列表">
          <div className="cmdb-list-head">
            <span>配置项</span>
            <span>
              {items.length}
              {truncated ? "+" : ""}
            </span>
          </div>
          <div className="cmdb-list">
            {listQuery.isLoading ? (
              <div className="cmdb-placeholder">加载中…</div>
            ) : items.length === 0 ? (
              <div className="cmdb-placeholder">
                没有匹配的 CI。
                {status === "active" && (
                  <button
                    className="btn small"
                    type="button"
                    onClick={() => setStatus("all")}
                  >
                    包含 retired
                  </button>
                )}
              </div>
            ) : (
              items.map((ci) => (
                <ListItem
                  key={ci.key}
                  ci={ci}
                  active={ci.key === activeKey}
                  onSelect={() => setSelectedKey(ci.key)}
                />
              ))
            )}
          </div>
        </aside>

        <article className="cmdb-detail-card" aria-live="polite">
          {activeKey === null ? (
            <div className="empty-state">
              <h3>选择左侧的 CI 查看详情</h3>
              <p>详情包含属性、邻居、绑定的 access 目标与文档，以及最近事件。</p>
            </div>
          ) : detailQuery.isError && !currentCI ? (
            <QueryError error={detailQuery.error} onRetry={() => void detailQuery.refetch()} />
          ) : !currentCI ? (
            <div className="cmdb-placeholder">加载中…</div>
          ) : (
            <>
              <DetailBody
                ci={currentCI}
                links={links}
                targets={context?.targets ?? []}
                docs={context?.docs ?? []}
                contextLoading={contextQuery.isLoading}
                contextError={contextQuery.isError ? contextQuery.error : null}
                onRetryContext={() => void contextQuery.refetch()}
              />
              <NeighborsSection
                graph={neighborsQuery.data}
                depth={depth}
                rel={rel}
                loading={neighborsQuery.isLoading}
                error={neighborsQuery.isError ? neighborsQuery.error : null}
                onDepth={setDepth}
                onRel={setRel}
                onRetry={() => void neighborsQuery.refetch()}
              />
              <EventsSection
                events={eventsQuery.data ?? []}
                loading={eventsQuery.isLoading}
                error={eventsQuery.isError ? eventsQuery.error : null}
                onRetry={() => void eventsQuery.refetch()}
              />
            </>
          )}
        </article>
      </div>
    </section>
  );
}
