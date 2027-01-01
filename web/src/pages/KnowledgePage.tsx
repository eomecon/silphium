import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  kbCall,
  kbStats,
  listKBEvents,
  listKBItems,
  type KBEvent,
  type KBItem,
  type KBListResult,
} from "../api/kb";
import { fmtDateTime, fmtInt } from "../constants";
import { useDocumentVisible } from "../components/Toasts";
import { PageHeader } from "../components/PageHeader";
import { Tooltip } from "../components/Tooltip";

type KBTab = "items" | "events" | "metrics";
type DialogState =
  | { mode: "propose"; content: string; scope: string; type: string; reason: string }
  | { mode: "edit"; id: string; rev: number; content: string; reason: string }
  | { mode: "merge"; ids: string[]; content: string; reason: string }
  | {
      mode: "action";
      title: string;
      description: string;
      tool: string;
      id: string;
      rev: number;
      reason: string;
    };

const STATUS_TABS: { value: string; label: string }[] = [
  { value: "", label: "全部" },
  { value: "candidate", label: "待确认" },
  { value: "adopted", label: "已入册" },
  { value: "stale", label: "已过期" },
  { value: "deleted", label: "已遗忘" },
];

function statusLabel(status: string): string {
  switch (status) {
    case "candidate":
      return "待确认";
    case "adopted":
      return "已入册";
    case "stale":
      return "已过期";
    case "deleted":
      return "已遗忘";
    default:
      return status || "未知";
  }
}

function scopeLabel(scope: string): string {
  if (scope === "person") return "个人";
  if (scope === "project") return "项目";
  return scope || "未分类";
}

function originLabel(origin: string): string {
  switch (origin) {
    case "agent":
      return "Agent";
    case "extractor":
      return "抽取器";
    case "human":
      return "人工";
    default:
      return origin || "未知";
  }
}

function shortID(id: string): string {
  const idx = id.indexOf(":");
  return idx >= 0 ? id.slice(idx + 1) : id;
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function payloadReason(ev: KBEvent): string {
  const reason = ev.payload?.reason;
  return typeof reason === "string" ? reason : "";
}

function Breakdown({
  title,
  values,
}: {
  title: string;
  values: Record<string, number>;
}) {
  const rows = useMemo(
    () =>
      Object.entries(values || {})
        .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
        .slice(0, 12),
    [values],
  );
  const max = rows.length ? Math.max(...rows.map(([, v]) => v)) : 0;
  return (
    <article className="kb-panel">
      <h3>{title}</h3>
      {rows.length === 0 ? (
        <p className="kb-panel-empty">暂无数据</p>
      ) : (
        <div className="kb-bars">
          {rows.map(([key, value]) => (
            <div className="kb-bar-row" key={key}>
              <span className="kb-bar-label" title={key}>
                {key || "未命名"}
              </span>
              <span className="kb-bar-track" aria-hidden="true">
                <span
                  className="kb-bar-fill"
                  style={{ width: `${max > 0 ? Math.max(4, Math.round((value / max) * 100)) : 0}%` }}
                />
              </span>
              <span className="kb-bar-value">{fmtInt(value)}</span>
            </div>
          ))}
        </div>
      )}
    </article>
  );
}

function TopList({
  title,
  entries,
}: {
  title: string;
  entries: { id: string; count: number }[];
}) {
  return (
    <article className="kb-panel">
      <h3>{title}</h3>
      {!entries || entries.length === 0 ? (
        <p className="kb-panel-empty">暂无数据</p>
      ) : (
        <ol className="kb-top-list">
          {entries.map((entry) => (
            <li key={entry.id}>
              <code title={entry.id}>{shortID(entry.id)}</code>
              <span>{fmtInt(entry.count)}</span>
            </li>
          ))}
        </ol>
      )}
    </article>
  );
}

export function KnowledgePage() {
  const visible = useDocumentVisible();
  const queryClient = useQueryClient();
  const [tab, setTab] = useState<KBTab>("items");
  const [status, setStatus] = useState("");
  const [scope, setScope] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const [searchTerm, setSearchTerm] = useState("");
  const [days, setDays] = useState(30);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    const timer = window.setTimeout(() => setSearchTerm(searchInput.trim()), 300);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  const statsQuery = useQuery({
    queryKey: ["kb", "stats", days],
    queryFn: () => kbStats(days),
    refetchInterval: visible ? 15000 : false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const itemsQuery = useQuery<KBListResult>({
    queryKey: ["kb", "items", status, scope, searchTerm],
    queryFn: () => {
      if (searchTerm) {
        const args: Record<string, unknown> = { query: searchTerm, limit: 50 };
        if (scope) args.scope = scope;
        return kbCall<KBListResult>("kb_search", args);
      }
      return listKBItems({
        ...(status ? { status } : {}),
        ...(scope ? { scope } : {}),
        limit: 200,
      });
    },
    refetchOnWindowFocus: false,
    retry: false,
  });

  const eventsQuery = useQuery({
    queryKey: ["kb", "events", days],
    queryFn: () => listKBEvents(days, 100),
    enabled: tab === "events",
    refetchOnWindowFocus: false,
    retry: false,
  });

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["kb"] });
  };

  const mutation = useMutation({
    mutationFn: ({ tool, args }: { tool: string; args: Record<string, unknown> }) =>
      kbCall<unknown>(tool, args),
    onSuccess: () => {
      setDialog(null);
      setActionError("");
      setSelected(new Set());
      refresh();
    },
    onError: (error) => setActionError(errorText(error)),
  });

  const recordMutation = useMutation({
    mutationFn: ({ id, outcome }: { id: string; outcome: "ok" | "fail" }) =>
      kbCall<unknown>("kb_record", { id, outcome }),
    onSuccess: () => {
      setActionError("");
      refresh();
    },
    onError: (error) => setActionError(errorText(error)),
  });

  const stats = statsQuery.data;
  const memory = stats?.memory;
  const docs = stats?.docs;
  const attachments = stats?.attachments;
  const projects = stats?.projects;
  const events = stats?.events;
  const items = useMemo(() => itemsQuery.data?.items ?? [], [itemsQuery.data]);
  const selectedItems = useMemo(
    () => items.filter((item) => selected.has(item.id)),
    [items, selected],
  );

  const toggleSelected = (id: string) => {
    setSelected((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const openAction = (item: KBItem, tool: string, title: string, description: string) => {
    setActionError("");
    setDialog({
      mode: "action",
      title,
      description,
      tool,
      id: item.id,
      rev: item.rev,
      reason: defaultReason(tool),
    });
  };

  const submitDialog = (event: FormEvent) => {
    event.preventDefault();
    if (!dialog) return;
    const reason = dialog.reason.trim();
    if (!reason) {
      setActionError("请填写原因，所有治理变更都会写入审计记录");
      return;
    }
    if (dialog.mode === "propose") {
      mutation.mutate({
        tool: "kb_propose",
        args: {
          content: dialog.content.trim(),
          scope: dialog.scope,
          type: dialog.type.trim(),
          reason,
        },
      });
      return;
    }
    if (dialog.mode === "edit") {
      mutation.mutate({
        tool: "kb_edit",
        args: { id: dialog.id, rev: dialog.rev, content: dialog.content.trim(), reason },
      });
      return;
    }
    if (dialog.mode === "merge") {
      mutation.mutate({
        tool: "kb_merge",
        args: { ids: dialog.ids, content: dialog.content.trim(), reason },
      });
      return;
    }
    mutation.mutate({
      tool: dialog.tool,
      args: { id: dialog.id, rev: dialog.rev, reason },
    });
  };

  const openMerge = () => {
    if (selectedItems.length < 2) return;
    setActionError("");
    setDialog({
      mode: "merge",
      ids: selectedItems.map((item) => item.id),
      content: selectedItems.map((item) => item.content).join("\n"),
      reason: "合并重复或相近的记忆",
    });
  };

  const statsError = statsQuery.error;

  return (
    <section className="page kb-page" aria-labelledby="kb-title">
      <PageHeader
        title="知识库"
        titleId="kb-title"
        desc={<>
            查看并治理 Silphium 内置知识库（记忆、文档、附件与项目）。所有变更都会记录原因和事件，方便回溯。
        </>}
        right={
          <>
            {statsQuery.isFetching ? "刷新中…" : statsQuery.dataUpdatedAt ? `更新于 ${fmtDateTime(statsQuery.dataUpdatedAt)}` : "—"}
            <div>
              <button className="btn small" type="button" onClick={refresh}>
                刷新
              </button>
            </div>
          </>
        }
      />

      {statsError && (
        <div className="notice" role="alert">
          <span>{`加载知识库指标失败：${errorText(statsError)}`}</span>
          <button className="btn small" type="button" onClick={() => void statsQuery.refetch()}>
            重试
          </button>
        </div>
      )}

      <div className="kpi-grid kb-kpi-grid" aria-label="知识库指标">
        <div className="kpi">
          <Tooltip content="知识库里的记忆总条数：已入册 + 待确认 + 已过期">
            <span className="kpi-label has-tip">记忆总数</span>
          </Tooltip>
          <span className="value">{memory ? fmtInt(memory.total) : "—"}</span>
        </div>
        <div className="kpi">
          <Tooltip content="已确认入册的记忆：会随上下文注入">
            <span className="kpi-label has-tip">已入册</span>
          </Tooltip>
          <span className="value">{memory ? fmtInt(memory.by_status?.adopted ?? 0) : "—"}</span>
        </div>
        <div className="kpi">
          <Tooltip content="Agent 写入的候选记忆：确认入册前不会注入">
            <span className="kpi-label has-tip">待确认</span>
          </Tooltip>
          <span className="value">{memory ? fmtInt(memory.by_status?.candidate ?? 0) : "—"}</span>
        </div>
        <div className="kpi">
          <Tooltip content="已被取代或标记过期的记忆：不再注入">
            <span className="kpi-label has-tip">已过期</span>
          </Tooltip>
          <span className="value">{memory ? fmtInt(memory.by_status?.stale ?? 0) : "—"}</span>
        </div>
        <div className="kpi">
          <Tooltip content="引用：回答里按 [kb:<id>] 引用的次数；注入：随上下文自动注入的次数">
            <span className="kpi-label has-tip">引用 / 注入</span>
          </Tooltip>
          <span className="value">
            {memory ? `${fmtInt(memory.cite_count)} / ${fmtInt(memory.inject_count)}` : "—"}
          </span>
        </div>
        <div className="kpi">
          <Tooltip content="使用反馈里标记为有效 / 失效的累计次数">
            <span className="kpi-label has-tip">有效 / 失效</span>
          </Tooltip>
          <span className={"value" + (memory && memory.fail_count > memory.ok_count ? " bad" : "")}>
            {memory ? `${fmtInt(memory.ok_count)} / ${fmtInt(memory.fail_count)}` : "—"}
          </span>
        </div>
      </div>

      <section className="section kb-main" aria-label="知识库内容">
        <div className="kb-toolbar">
          <div className="tools-tabs" role="tablist" aria-label="知识库视图">
            {(
              [
                ["items", "记忆", itemsQuery.data?.count ?? memory?.total ?? 0],
                ["events", "事件", events?.total ?? 0],
                ["metrics", "指标", days],
              ] as [KBTab, string, number][]
            ).map(([value, label, count]) => (
              <button
                key={value}
                type="button"
                role="tab"
                aria-selected={tab === value}
                className={"tools-tab" + (tab === value ? " active" : "")}
                onClick={() => setTab(value)}
              >
                <span>{label}</span>
                <span className="tools-tab-count">{fmtInt(count)}</span>
              </button>
            ))}
          </div>

          <div className="kb-toolbar-actions">
            {tab === "items" && (
              <>
                <input
                  className="input kb-search"
                  type="search"
                  value={searchInput}
                  onChange={(event) => setSearchInput(event.target.value)}
                  placeholder="搜索已入册记忆…"
                  aria-label="搜索知识库"
                />
                <select
                  className="work-select kb-select"
                  value={scope}
                  onChange={(event) => setScope(event.target.value)}
                  aria-label="按范围筛选"
                >
                  <option value="">全部范围</option>
                  <option value="person">个人</option>
                  <option value="project">项目</option>
                </select>
                <button
                  className="btn small"
                  type="button"
                  disabled={selectedItems.length < 2}
                  onClick={openMerge}
                >
                  合并选中（{selectedItems.length}）
                </button>
                <button
                  className="btn primary small"
                  type="button"
                  onClick={() => {
                    setActionError("");
                    setDialog({
                      mode: "propose",
                      content: "",
                      scope: "person",
                      type: "preference",
                      reason: "",
                    });
                  }}
                >
                  新增候选
                </button>
              </>
            )}
            {(tab === "events" || tab === "metrics") && (
              <select
                className="work-select kb-select"
                value={days}
                onChange={(event) => setDays(Number(event.target.value))}
                aria-label="统计窗口"
              >
                <option value={7}>最近 7 天</option>
                <option value={30}>最近 30 天</option>
                <option value={90}>最近 90 天</option>
                <option value={180}>最近 180 天</option>
              </select>
            )}
          </div>
        </div>

        {actionError && (
          <div className="notice kb-error" role="alert">
            <span>{actionError}</span>
            <button className="btn small" type="button" onClick={() => setActionError("")}>
              关闭
            </button>
          </div>
        )}

        {tab === "items" && (
          <>
            <div className="kb-status-filters" role="group" aria-label="按状态筛选">
              {STATUS_TABS.map((entry) => (
                <button
                  key={entry.value || "all"}
                  type="button"
                  className={"kb-filter" + (status === entry.value ? " active" : "")}
                  aria-pressed={status === entry.value}
                  onClick={() => {
                    setStatus(entry.value);
                    setSelected(new Set());
                  }}
                >
                  {entry.label}
                  <span>
                    {entry.value
                      ? fmtInt(memory?.by_status?.[entry.value] ?? 0)
                      : fmtInt(memory?.total ?? 0)}
                  </span>
                </button>
              ))}
              {searchTerm && (
                <span className="kb-search-hint">搜索 “{searchTerm}” 仅返回已入册记忆</span>
              )}
            </div>

            {itemsQuery.isError ? (
              <div className="notice" role="alert">
                <span>{`加载记忆失败：${errorText(itemsQuery.error)}`}</span>
                <button className="btn small" type="button" onClick={() => void itemsQuery.refetch()}>
                  重试
                </button>
              </div>
            ) : itemsQuery.isLoading ? (
              <div className="empty-state">
                <h3>正在加载记忆…</h3>
              </div>
            ) : items.length === 0 ? (
              <div className="empty-state">
                <h3>暂无符合条件的记忆</h3>
                <p>
                  {searchTerm
                    ? "换一个关键词，或清空搜索查看全部记忆。"
                    : "可以让 Agent 通过 kb_propose 提出候选，或在右上角新增一条候选。"}
                </p>
              </div>
            ) : (
              <div className="kb-memory-list">
                {items.map((item) => (
                  <article className={`kb-memory kb-status-${item.status}`} key={item.id}>
                    <div className="kb-memory-head">
                      {item.status !== "deleted" && (
                        <input
                          type="checkbox"
                          aria-label={`选择记忆 ${shortID(item.id)}`}
                          checked={selected.has(item.id)}
                          onChange={() => toggleSelected(item.id)}
                        />
                      )}
                      <span className={`kb-status-badge kb-status-badge-${item.status}`}>
                        {statusLabel(item.status)}
                      </span>
                      <span className="badge">{scopeLabel(item.scope)}</span>
                      <span className="badge">{item.type}</span>
                      {item.pinned && <span className="badge good">置顶</span>}
                      <span className="kb-memory-origin">
                        {originLabel(item.origin)}
                        {item.adopted_by ? ` · ${item.adopted_by}` : ""}
                      </span>
                      <code className="kb-memory-id" title={item.id}>
                        {shortID(item.id)}
                      </code>
                    </div>
                    <p className="kb-memory-content">{item.content}</p>
                    <div className="kb-memory-foot">
                      <Tooltip content="引用：回答里按 [kb:<id>] 引用的次数；注入：随上下文注入的次数；抓取：被 kb_get 取用的次数；有效 / 失效：使用反馈次数；末尾是创建时间。">
                        <div className="kb-memory-metrics has-tip">
                          {item.cite_count > 0 && <span>引用 {fmtInt(item.cite_count)}</span>}
                          {item.inject_count > 0 && <span>注入 {fmtInt(item.inject_count)}</span>}
                          {item.fetch_count > 0 && <span>抓取 {fmtInt(item.fetch_count)}</span>}
                          {item.ok_count > 0 && <span>有效 {fmtInt(item.ok_count)}</span>}
                          {item.fail_count > 0 && <span>失效 {fmtInt(item.fail_count)}</span>}
                          <span>{fmtDateTime(item.created_at)}</span>
                        </div>
                      </Tooltip>
                      <div className="kb-memory-actions">
                        {item.status === "candidate" && (
                          <>
                            <button
                              className="btn small primary"
                              type="button"
                              disabled={mutation.isPending}
                              onClick={() =>
                                openAction(item, "kb_adopt", "入册记忆", "确认后该记忆会参与后续检索与注入。")
                              }
                            >
                              入册
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              onClick={() => {
                                setActionError("");
                                setDialog({
                                  mode: "edit",
                                  id: item.id,
                                  rev: item.rev,
                                  content: item.content,
                                  reason: "",
                                });
                              }}
                            >
                              改写
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              disabled={mutation.isPending}
                              onClick={() =>
                                openAction(item, "kb_drop", "丢弃候选", "候选会标记为已丢弃，不再出现在待确认列表。")
                              }
                            >
                              丢弃
                            </button>
                          </>
                        )}
                        {item.status === "adopted" && (
                          <>
                            <button
                              className="btn small"
                              type="button"
                              onClick={() => {
                                setActionError("");
                                setDialog({
                                  mode: "edit",
                                  id: item.id,
                                  rev: item.rev,
                                  content: item.content,
                                  reason: "",
                                });
                              }}
                            >
                              改写
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              disabled={mutation.isPending}
                              onClick={() =>
                                openAction(
                                  item,
                                  item.pinned ? "kb_unpin" : "kb_pin",
                                  item.pinned ? "取消置顶" : "置顶记忆",
                                  item.pinned
                                    ? "取消置顶后按正常排序参与注入。"
                                    : "置顶记忆会优先进入上下文。",
                                )
                              }
                            >
                              {item.pinned ? "取消置顶" : "置顶"}
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              disabled={recordMutation.isPending}
                              onClick={() => recordMutation.mutate({ id: item.id, outcome: "ok" })}
                            >
                              有效 +1
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              disabled={recordMutation.isPending}
                              onClick={() => recordMutation.mutate({ id: item.id, outcome: "fail" })}
                            >
                              失效 +1
                            </button>
                            <button
                              className="btn small"
                              type="button"
                              disabled={mutation.isPending}
                              onClick={() =>
                                openAction(item, "kb_forget", "遗忘记忆", "记忆会被软删除，仍可恢复并保留审计记录。")
                              }
                            >
                              遗忘
                            </button>
                          </>
                        )}
                        {item.status === "stale" && (
                          <>
                            <button
                              className="btn small"
                              type="button"
                              disabled={mutation.isPending}
                              onClick={() =>
                                openAction(item, "kb_forget", "遗忘记忆", "已过期记忆会被软删除，仍可恢复。")
                              }
                            >
                              遗忘
                            </button>
                          </>
                        )}
                        {item.status === "deleted" && (
                          <button
                            className="btn small"
                            type="button"
                            disabled={mutation.isPending}
                            onClick={() =>
                              openAction(item, "kb_restore", "恢复记忆", "恢复后会回到遗忘前的状态。")
                            }
                          >
                            恢复
                          </button>
                        )}
                      </div>
                    </div>
                  </article>
                ))}
              </div>
            )}
          </>
        )}

        {tab === "events" && (
          <div className="table-region">
            <div className="table-scroll kb-event-scroll">
              <table className="data-table kb-event-table">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>事件</th>
                    <th>来源 / 执行者</th>
                    <th>目标</th>
                    <th>结果</th>
                    <th>延迟</th>
                    <th>详情</th>
                  </tr>
                </thead>
                <tbody>
                  {eventsQuery.isError ? (
                    <tr>
                      <td colSpan={7} className="empty-cell">
                        {`加载事件失败：${errorText(eventsQuery.error)}`}
                      </td>
                    </tr>
                  ) : eventsQuery.isLoading ? (
                    <tr>
                      <td colSpan={7} className="empty-cell">
                        正在加载事件…
                      </td>
                    </tr>
                  ) : (eventsQuery.data?.events ?? []).length === 0 ? (
                    <tr>
                      <td colSpan={7} className="empty-cell">
                        最近 {days} 天没有知识库事件
                      </td>
                    </tr>
                  ) : (
                    (eventsQuery.data?.events ?? []).map((ev) => (
                      <tr key={ev.id}>
                        <td className="num">{fmtDateTime(ev.ts)}</td>
                        <td>
                          <span className="badge">{ev.kind}</span>
                        </td>
                        <td>
                          {ev.origin || "direct"}
                          {ev.bot_key ? ` · ${ev.bot_key}` : ""}
                        </td>
                        <td className="ellipsis" title={(ev.target_ids ?? []).join(", ")}>
                          {(ev.target_ids ?? []).map(shortID).join(", ") || "—"}
                        </td>
                        <td>
                          {ev.outcome ? (
                            <span className={"badge " + (ev.outcome === "error" ? "bad" : "good")}>
                              {ev.outcome === "error" ? "失败" : ev.outcome}
                            </span>
                          ) : (
                            "—"
                          )}
                        </td>
                        <td className="num">{ev.latency_ms ? `${ev.latency_ms} ms` : "—"}</td>
                        <td className="ellipsis" title={payloadReason(ev) || ev.query || ""}>
                          {payloadReason(ev) || ev.query || "—"}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        )}

        {tab === "metrics" && (
          <div className="kb-metrics-view">
            <div className="kb-panel-grid">
              <Breakdown title="事件类型" values={events?.by_kind ?? {}} />
              <Breakdown title="事件来源" values={events?.by_origin ?? {}} />
              <Breakdown title="事件结果" values={events?.by_outcome ?? {}} />
              <Breakdown title="调用工具" values={events?.by_tool ?? {}} />
              <Breakdown title="记忆状态" values={memory?.by_status ?? {}} />
              <Breakdown title="记忆来源" values={memory?.by_origin ?? {}} />
              <Breakdown title="文档状态" values={docs?.by_status ?? {}} />
              <Breakdown title="文档范围" values={docs?.by_scope ?? {}} />
            </div>
            <div className="kb-panel-grid kb-panel-grid-2">
              <TopList title="被治理最多的记忆" entries={events?.top_targets ?? []} />
              <TopList title="命中次数最多的记忆" entries={events?.top_hits ?? []} />
            </div>
            <p className="kb-metrics-note">
              文档 {fmtInt(docs?.total ?? 0)} 篇、附件 {fmtInt(attachments?.total ?? 0)} 个、项目 {fmtInt(projects?.total ?? 0)} 个。
              统计窗口最近 {days} 天，共 {fmtInt(events?.total ?? 0)} 条事件
              {events?.truncated ? "（窗口内事件过多，已截断采样）" : ""}。
            </p>
          </div>
        )}
      </section>

      {dialog && (
        <div
          className="modal-overlay"
          role="presentation"
          onClick={() => {
            if (!mutation.isPending) setDialog(null);
          }}
        >
          <form
            className="modal-content kb-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="kb-dialog-title"
            onClick={(event) => event.stopPropagation()}
            onSubmit={submitDialog}
          >
            <h3 id="kb-dialog-title">
              {dialog.mode === "propose"
                ? "新增候选记忆"
                : dialog.mode === "edit"
                  ? "改写记忆"
                  : dialog.mode === "merge"
                    ? `合并 ${dialog.ids.length} 条记忆`
                    : dialog.title}
            </h3>
            {dialog.mode === "action" && <p className="kb-dialog-desc">{dialog.description}</p>}
            {dialog.mode === "merge" && (
              <p className="kb-dialog-desc">原记忆会标记为已过期，并生成一条新的已入册记忆。</p>
            )}

            {(dialog.mode === "propose" || dialog.mode === "edit" || dialog.mode === "merge") && (
              <div className="modal-field">
                <label htmlFor="kb-dialog-content">正文</label>
                <textarea
                  id="kb-dialog-content"
                  className="work-textarea"
                  rows={dialog.mode === "merge" ? 6 : 4}
                  value={dialog.content}
                  onChange={(event) =>
                    setDialog((current) =>
                      current && current.mode !== "action"
                        ? { ...current, content: event.target.value }
                        : current,
                    )
                  }
                  required
                />
              </div>
            )}

            {dialog.mode === "propose" && (
              <div className="bots-form-row">
                <div className="modal-field">
                  <label htmlFor="kb-dialog-scope">范围</label>
                  <select
                    id="kb-dialog-scope"
                    className="work-select"
                    value={dialog.scope}
                    onChange={(event) =>
                      setDialog((current) =>
                        current?.mode === "propose" ? { ...current, scope: event.target.value } : current,
                      )
                    }
                  >
                    <option value="person">个人</option>
                    <option value="project">项目</option>
                  </select>
                </div>
                <div className="modal-field">
                  <label htmlFor="kb-dialog-type">类型</label>
                  <input
                    id="kb-dialog-type"
                    className="input"
                    value={dialog.type}
                    onChange={(event) =>
                      setDialog((current) =>
                        current?.mode === "propose" ? { ...current, type: event.target.value } : current,
                      )
                    }
                    placeholder="preference / convention / fact…"
                    required
                  />
                </div>
              </div>
            )}

            <div className="modal-field">
              <label htmlFor="kb-dialog-reason">原因</label>
              <input
                id="kb-dialog-reason"
                className="input"
                value={dialog.reason}
                onChange={(event) =>
                  setDialog((current) => (current ? { ...current, reason: event.target.value } : current))
                }
                placeholder="为什么做这次变更（必填，写入审计事件）"
                required
              />
            </div>

            {actionError && (
              <div className="notice kb-dialog-error" role="alert">
                <span>{actionError}</span>
              </div>
            )}

            <div className="kb-dialog-actions">
              <button
                className="btn"
                type="button"
                disabled={mutation.isPending}
                onClick={() => setDialog(null)}
              >
                取消
              </button>
              <button className="btn primary" type="submit" disabled={mutation.isPending}>
                {mutation.isPending ? "提交中…" : "确认"}
              </button>
            </div>
          </form>
        </div>
      )}
    </section>
  );
}

function defaultReason(tool: string): string {
  switch (tool) {
    case "kb_adopt":
      return "确认采纳为长期记忆";
    case "kb_drop":
      return "候选不再适用";
    case "kb_pin":
      return "需要优先注入";
    case "kb_unpin":
      return "不再需要优先注入";
    case "kb_forget":
      return "请求遗忘";
    case "kb_restore":
      return "恢复此前遗忘的记忆";
    default:
      return "";
  }
}
