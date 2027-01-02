import { Link } from "@tanstack/react-router";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState } from "react";
import {
  getEvent,
  listEventSources,
  listEvents,
  pauseEventSource,
  resumeEventSource,
  setEventStatus,
  type EventItem,
  type EventSourceStatus,
  type EventStatus,
} from "../api/events";
import { InlineMarkdown, Markdown } from "../components/Markdown";
import { EventTriage, triageListStateLabel, triageListStateTone } from "../components/EventTriage";
import { useToast } from "../components/Toasts";
import { fmtDateTime } from "../constants";
import { Tooltip } from "../components/Tooltip";

const SOURCE_LABELS: Record<string, string> = { im: "钉钉 IM", oa: "OA 审批", mail: "新邮件" };

const KIND_LABELS: Record<string, string> = {
  im_private: "私聊消息",
  im_group_at: "群聊 @我",
  im_group: "群聊消息",
  oa_approval: "待我审批",
  mail: "新邮件",
};

const KIND_TIPS: Record<string, string> = {
  im_private: "私聊消息：发给我的单聊",
  im_group_at: "群聊 @我：群里点到我的消息",
  im_group: "群聊消息：群里没 @我",
  oa_approval: "待我审批：OA 里等我处理的审批任务",
  mail: "新邮件：邮箱里收到的新邮件",
};

const NOTIFY_TIP =
  "事件只入账，不推送到钉钉：原消息你已经在钉钉里收到过，再发一条就是重复打扰。「已发送 / 失败」是旧版逐条推送留下的历史记录。";

const KIND_OPTIONS: { value: string; label: string }[] = [
  { value: "", label: "全部类型" },
  { value: "im_private", label: "私聊消息" },
  { value: "im_group_at", label: "群聊 @我" },
  { value: "im_group", label: "群聊消息" },
  { value: "oa_approval", label: "待我审批" },
  { value: "mail", label: "新邮件" },
];

const TRIAGE_OPTIONS: { value: string; label: string }[] = [
  { value: "", label: "全部研判" },
  { value: "deciding", label: "待我决定" },
  { value: "closed", label: "已结案" },
  { value: "none", label: "未研判" },
];

const STATUS_TABS: { value: string; label: string }[] = [
  { value: "active", label: "全部" },
  { value: "unread", label: "未读" },
  { value: "read", label: "已读" },
  { value: "ignored", label: "已忽略" },
];

const STATE_LABELS: Record<string, string> = {
  connected: "已连接",
  waiting_login: "等待登录",
  disconnected: "已断开",
  paused: "已暂停",
};

const STATE_TONE: Record<string, string> = {
  connected: "good",
  waiting_login: "warn",
  disconnected: "bad",
  paused: "",
};

const STATE_TIPS: Record<string, string> = {
  connected: "已连接：dws 监听进程运行中，新事件实时入账",
  waiting_login: "等待登录：dws 还没登录，到平台集成页登录后会自动重连",
  disconnected: "已断开：监听进程退出，gateway 会按退避间隔重试",
  paused: "已暂停：暂停期间的新事件不入账，已有事件保留；点「恢复」继续",
};

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = window.setTimeout(() => setDebounced(value), delayMs);
    return () => window.clearTimeout(timer);
  }, [value, delayMs]);
  return debounced;
}

function summarizeSources(sources: EventSourceStatus[]): { tone: "good" | "warn" | "bad"; label: string; tip: string } {
  const disconnected = sources.filter((s) => s.state === "disconnected").length;
  const attention = sources.filter((s) => s.state === "waiting_login" || s.state === "paused").length;
  if (disconnected > 0) {
    return { tone: "bad", label: `来源异常 · ${disconnected}`, tip: "有来源已断开，点开查看原因" };
  }
  if (attention > 0) {
    return { tone: "warn", label: `来源待处理 · ${attention}`, tip: "有来源等待登录或已暂停，点开查看" };
  }
  return { tone: "good", label: "来源正常", tip: "三个来源都已连接，点开查看详情或暂停" };
}

function SourceStatusButton({
  sources,
  pendingSource,
  needDws,
  needLogin,
  onToggle,
}: {
  sources: EventSourceStatus[];
  pendingSource: string;
  needDws: boolean;
  needLogin: boolean;
  onToggle: (source: string, paused: boolean) => void;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const menuId = useId();
  const summary = summarizeSources(sources);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", onPointerDown);
    return () => document.removeEventListener("pointerdown", onPointerDown);
  }, [open]);

  const close = () => {
    setOpen(false);
    triggerRef.current?.focus();
  };

  return (
    <div className="events-source-status" ref={rootRef}>
      <button
        ref={triggerRef}
        type="button"
        className={`events-source-btn ${summary.tone}`}
        title={summary.tip}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={menuId}
        onClick={() => setOpen((value) => !value)}
        onKeyDown={(event) => {
          if (event.key === "Escape" && open) {
            event.stopPropagation();
            close();
          }
        }}
      >
        <span className="events-source-dot" aria-hidden="true" />
        <span>{summary.label}</span>
        <span className="events-source-caret" aria-hidden="true" />
      </button>
      {open && (
        <div
          id={menuId}
          className="events-source-pop"
          role="dialog"
          aria-label="来源状态"
          onKeyDown={(event) => {
            if (event.key === "Escape") {
              event.stopPropagation();
              close();
            }
          }}
        >
          {needDws && (
            <div className="events-source-hint" role="status">
              <span>
                未找到可用的 dws：安装 <code>dingtalk-workspace-cli</code>，并确认 <code>[events].dws_bin</code> 指向可执行文件。
              </span>
              <Link to="/settings/integrations" className="events-source-hint-link">
                前往平台集成下载
              </Link>
            </div>
          )}
          {needLogin && (
            <div className="events-source-hint" role="status">
              <span>
                dws 等待登录：在终端运行 <code>dws auth login</code>，或在平台集成页点「登录钉钉」，登录后来源会自动重连。
              </span>
              <Link to="/settings/integrations" className="events-source-hint-link">
                前往平台集成登录
              </Link>
            </div>
          )}
          {sources.map((s) => (
            <div key={s.source} className="events-source-row">
              <div className="events-source-head">
                <span className="events-source-name">{SOURCE_LABELS[s.source] ?? s.source}</span>
                <Tooltip content={STATE_TIPS[s.paused ? "paused" : s.state] ?? s.state}>
                  <span className={`badge ${STATE_TONE[s.state] ?? ""}`}>{STATE_LABELS[s.state] ?? s.state}</span>
                </Tooltip>
              </div>
              {s.detail && <div className="events-source-detail">{s.detail}</div>}
              <div className="events-source-foot">
                <span className="events-source-time">
                  {s.last_event_at ? `最近事件 ${fmtDateTime(s.last_event_at)}` : "还没有事件"}
                </span>
                <button
                  type="button"
                  className="events-source-toggle"
                  onClick={() => onToggle(s.source, !s.paused)}
                  disabled={pendingSource === s.source}
                >
                  {s.paused ? "恢复" : "暂停"}
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function notifyLabel(ev: EventItem): string {
  if (ev.notify_state === "sent") {
    return ev.notified_at ? `已发送（${fmtDateTime(ev.notified_at)}，旧版）` : "已发送（旧版）";
  }
  if (ev.notify_state === "failed") {
    return `失败：${ev.notify_error || "未知原因"}`;
  }
  return "不推送（只入账）";
}

export function EventsPage() {
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const [statusFilter, setStatusFilter] = useState("active");
  const [sourceFilter, setSourceFilter] = useState("");
  const [kindFilter, setKindFilter] = useState("");
  const [triageFilter, setTriageFilter] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const q = useDebouncedValue(searchInput.trim(), 300);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [announce, setAnnounce] = useState("");
  const detailRef = useRef<HTMLElement | null>(null);

  const sourcesQuery = useQuery({
    queryKey: ["events-sources"],
    queryFn: listEventSources,
    refetchInterval: 10000,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const listQuery = useInfiniteQuery({
    queryKey: ["events-items", statusFilter, sourceFilter, kindFilter, triageFilter, q],
    queryFn: ({ pageParam }) =>
      listEvents({
        status: statusFilter,
        source: sourceFilter,
        kind: kindFilter,
        triage: triageFilter,
        q,
        before: pageParam,
        limit: 50,
      }),
    initialPageParam: "",
    getNextPageParam: (lastPage) => lastPage.next_before || undefined,
    refetchInterval: 10000,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const detailQuery = useQuery({
    queryKey: ["events-item", selectedId],
    queryFn: () => getEvent(selectedId as string),
    enabled: selectedId !== null,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const statusMutation = useMutation({
    mutationFn: (vars: { id: string; status: EventStatus }) => setEventStatus(vars.id, vars.status),
    onSuccess: (res, vars) => {
      queryClient.setQueryData(["events-item", vars.id], res);
      void queryClient.invalidateQueries({ queryKey: ["events-items"] });
      if (vars.status === "ignored") {
        setSelectedId(null);
        setAnnounce("已忽略该事件");
      } else {
        setAnnounce(vars.status === "read" ? "已标为已读" : "已标为未读");
      }
    },
    onError: (err) => toast(`更新事件失败：${errorText(err)}`, "error"),
  });

  const pauseMutation = useMutation({
    mutationFn: async (vars: { source: string; paused: boolean }) =>
      vars.paused ? pauseEventSource(vars.source) : resumeEventSource(vars.source),
    onSuccess: (res) => {
      const updated: EventSourceStatus = res.source;
      queryClient.setQueryData<{ items: EventSourceStatus[] }>(["events-sources"], (old) => {
        const list = old?.items ?? [];
        return { items: list.map((s) => (s.source === updated.source ? updated : s)) };
      });
      const label = SOURCE_LABELS[updated.source] ?? updated.source;
      toast(updated.paused ? `已暂停 ${label}` : `已恢复 ${label}`, "ok");
    },
    onError: (err) => toast(`操作来源失败：${errorText(err)}`, "error"),
  });

  const pages = listQuery.data?.pages ?? [];
  const items = pages.flatMap((page) => page.items);
  const unread = pages[0]?.unread ?? 0;
  const sources = sourcesQuery.data?.items ?? [];
  const detail: EventItem | null = detailQuery.data?.item ?? items.find((it) => it.id === selectedId) ?? null;
  const loadError = listQuery.isError ? errorText(listQuery.error) : "";
  const serviceDisabled = loadError.includes("事件服务未启用");
  const needLogin = sources.some((s) => s.state === "waiting_login");
  const needDws = sources.some(
    (s) =>
      s.state === "disconnected" &&
      /启动 dws 失败|executable file not found|no such file/i.test(s.detail),
  );
  const hasFilter =
    q !== "" || sourceFilter !== "" || kindFilter !== "" || triageFilter !== "" || statusFilter !== "active";
  const filterActive =
    sourceFilter !== "" || kindFilter !== "" || triageFilter !== "" || statusFilter !== "active";

  const clearFilters = () => {
    setStatusFilter("active");
    setSourceFilter("");
    setKindFilter("");
    setTriageFilter("");
    setSearchInput("");
  };

  const selectEvent = (id: string) => {
    setSelectedId(id);
    if (window.matchMedia("(max-width: 960px)").matches) {
      window.setTimeout(() => detailRef.current?.scrollIntoView({ behavior: "smooth", block: "start" }), 0);
    }
  };

  return (
    <section className="page events-page">
      {serviceDisabled && (
        <div className="notice" role="status">
          事件服务未启用（<code>[events].enabled = false</code>）。
        </div>
      )}
      {loadError && !serviceDisabled && (
        <div className="notice" role="alert">
          加载事件失败：{loadError}
        </div>
      )}
      {sourcesQuery.isError && (
        <div className="notice" role="alert">
          加载来源状态失败：{errorText(sourcesQuery.error)}
        </div>
      )}

      <div className="events-layout">
        <header className="events-topbar">
          <div className="events-topbar-title">
            <h1 id="events-title" tabIndex={-1}>
              事件
            </h1>
            <Tooltip
              content={
                <span className="page-desc">
                  钉钉私聊、群聊（含 @我）、待我审批的 OA 与新邮件实时入账；只积累查阅，不逐条推送到钉钉。新事件会先研判，由你决定采纳、纠正或忽略；采纳后点「发送答复」才会回到原会话。
                </span>
              }
            >
              <button type="button" className="page-help" aria-label="页面用途说明">
                ?
              </button>
            </Tooltip>
          </div>

          <div className="events-status-tabs" role="group" aria-label="按状态筛选">
            {STATUS_TABS.map((tab) => (
              <button
                key={tab.value}
                type="button"
                className={"events-status-tab" + (statusFilter === tab.value ? " active" : "")}
                aria-pressed={statusFilter === tab.value}
                onClick={() => {
                  setStatusFilter(tab.value);
                  setSelectedId(null);
                }}
              >
                {tab.label}
              </button>
            ))}
          </div>

          <div className="events-topbar-search" role="search" aria-label="筛选事件">
            <select
              className="input events-select"
              value={sourceFilter}
              aria-label="按来源筛选"
              onChange={(event) => setSourceFilter(event.target.value)}
            >
              <option value="">全部来源</option>
              <option value="im">钉钉 IM</option>
              <option value="oa">OA 审批</option>
              <option value="mail">新邮件</option>
            </select>
            <select
              className="input events-select"
              value={kindFilter}
              aria-label="按类型筛选"
              onChange={(event) => setKindFilter(event.target.value)}
            >
              {KIND_OPTIONS.map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
            <select
              className="input events-select"
              value={triageFilter}
              aria-label="按研判状态筛选"
              onChange={(event) => {
                setTriageFilter(event.target.value);
                setSelectedId(null);
              }}
            >
              {TRIAGE_OPTIONS.map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
            {filterActive && (
              <button type="button" className="events-filter-clear" onClick={clearFilters}>
                清除
              </button>
            )}
            <input
              className="input events-search"
              type="search"
              value={searchInput}
              placeholder="搜索标题、正文、发送人…"
              aria-label="搜索事件"
              onChange={(event) => setSearchInput(event.target.value)}
            />
          </div>

          <div className="events-topbar-right">
            {unread > 0 && (
              <Tooltip content="未读事件数：还没标为已读或已忽略的事件">
                <span className="events-unread-count">未读 {unread}</span>
              </Tooltip>
            )}
            {sources.length > 0 && (
              <SourceStatusButton
                sources={sources}
                pendingSource={pauseMutation.isPending ? (pauseMutation.variables?.source ?? "") : ""}
                needDws={needDws}
                needLogin={needLogin}
                onToggle={(source, paused) => pauseMutation.mutate({ source, paused })}
              />
            )}
          </div>
        </header>

        <div className="events-main-col">
          <aside className="events-list-panel" aria-label="事件列表">
            <div className="access-list-head">
              <span>{statusFilter === "active" ? "全部事件" : (STATUS_TABS.find((tab) => tab.value === statusFilter)?.label ?? "事件")}</span>
              <span>{listQuery.isFetching ? "刷新中…" : `${items.length} 条`}</span>
            </div>
            {listQuery.isLoading ? (
              <div className="events-list-hint">加载中…</div>
            ) : items.length === 0 ? (
              hasFilter ? (
                <div className="empty-state events-empty">
                  <h3>没有符合条件的事件</h3>
                  <button type="button" className="btn" onClick={clearFilters}>
                    清除筛选
                  </button>
                </div>
              ) : (
                <div className="empty-state events-empty">
                  <h3>还没有事件</h3>
                  <p>钉钉私聊、群聊（含 @我）、待我审批的 OA 和新邮件接入后，会出现在这里。</p>
                </div>
              )
            ) : (
              <ol className="events-list">
                {items.map((ev) => {
                  const selected = ev.id === selectedId;
                  return (
                    <li key={ev.id}>
                      <button
                        type="button"
                        className={
                          "access-item events-item" +
                          (selected ? " active" : "") +
                          (ev.status === "unread" ? " unread" : "")
                        }
                        aria-current={selected ? "true" : undefined}
                        onClick={() => selectEvent(ev.id)}
                      >
                        <span className="access-item-head">
                          <span className="events-item-title">
                            {ev.status === "unread" && (
                              <>
                                <span className="events-unread-dot" aria-hidden="true" />
                                <span className="sr-only">未读 </span>
                              </>
                            )}
                            <span className="events-item-title-text">
                              <InlineMarkdown content={ev.title || "（无标题）"} />
                            </span>
                          </span>
                          <span className="events-item-time">{fmtDateTime(ev.occurred_at)}</span>
                        </span>
                        <span className="events-item-meta">
                          <Tooltip content={KIND_TIPS[ev.kind] ?? ev.kind} focusable={false}>
                            <span className="events-kind-badge">{KIND_LABELS[ev.kind] ?? ev.kind}</span>
                          </Tooltip>
                          <span className={"triage-badge " + triageListStateTone(ev.triage_state)}>
                            {triageListStateLabel(ev.triage_state)}
                          </span>
                          {ev.triage_has_new && <span className="triage-badge accent">有新消息</span>}
                          {ev.source !== "im" && (
                            <span className="events-item-who">
                              {ev.sender_name || "—"}
                              {ev.conversation_name && ev.conversation_name !== ev.sender_name
                                ? ` · ${ev.conversation_name}`
                                : ""}
                            </span>
                          )}
                          {ev.source === "im" && ev.message_count > 1 && (
                            <span className="events-item-count">{ev.message_count} 条</span>
                          )}
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ol>
            )}
            {listQuery.hasNextPage && (
              <button
                type="button"
                className="btn events-load-more"
                onClick={() => void listQuery.fetchNextPage()}
                disabled={listQuery.isFetchingNextPage}
              >
                {listQuery.isFetchingNextPage ? "加载中…" : "加载更多"}
              </button>
            )}
            {!listQuery.hasNextPage && items.length > 0 && <div className="events-list-end">没有更多了</div>}
          </aside>
        </div>

        <section ref={detailRef} className="events-detail-card" aria-label="事件详情">
          {detail ? (
            <>
              <div className="access-detail-head">
                <div className="access-detail-title-wrap">
                  <div className="access-detail-title">
                    <h2>
                      <InlineMarkdown content={detail.title || "（无标题）"} />
                    </h2>
                    <Tooltip content={KIND_TIPS[detail.kind] ?? detail.kind}>
                      <span className="events-kind-badge">{KIND_LABELS[detail.kind] ?? detail.kind}</span>
                    </Tooltip>
                    {detail.oa_state === "pending" && (
                      <Tooltip content="待处理：OA 审批还在等我办理">
                        <span className="badge warn">待处理</span>
                      </Tooltip>
                    )}
                    {detail.oa_state === "done" && (
                      <Tooltip content="已办：OA 审批任务已完成、终止或转交">
                        <span className="badge">已办</span>
                      </Tooltip>
                    )}
                  </div>
                  <div className="access-detail-sub">
                    <span>{SOURCE_LABELS[detail.source] ?? detail.source}</span>
                  </div>
                </div>
                <div className="access-actions">
                  {detail.status === "read" && (
                    <button
                      type="button"
                      className="btn"
                      disabled={statusMutation.isPending}
                      onClick={() => statusMutation.mutate({ id: detail.id, status: "unread" })}
                    >
                      标为未读
                    </button>
                  )}
                  {detail.status === "unread" && (
                    <button
                      type="button"
                      className="btn"
                      disabled={statusMutation.isPending}
                      onClick={() => statusMutation.mutate({ id: detail.id, status: "read" })}
                    >
                      标为已读
                    </button>
                  )}
                  {detail.status === "ignored" ? (
                    <button
                      type="button"
                      className="btn"
                      disabled={statusMutation.isPending}
                      onClick={() => statusMutation.mutate({ id: detail.id, status: "unread" })}
                    >
                      取消忽略
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn"
                      disabled={statusMutation.isPending}
                      onClick={() => statusMutation.mutate({ id: detail.id, status: "ignored" })}
                    >
                      忽略
                    </button>
                  )}
                </div>
              </div>
              <dl className="events-kv">
                <dt>发送人</dt>
                <dd>{detail.sender_name || "—"}</dd>
                <dt>会话</dt>
                <dd>{detail.conversation_name || "—"}</dd>
                <dt>事件时间</dt>
                <dd>{fmtDateTime(detail.occurred_at)}</dd>
                <dt>通知</dt>
                <dd>
                  <Tooltip content={NOTIFY_TIP}>
                    <span>{notifyLabel(detail)}</span>
                  </Tooltip>
                </dd>
                {detail.oa_state && (
                  <>
                    <dt>审批状态</dt>
                    <dd>{detail.oa_state === "done" ? "已办" : "待处理"}</dd>
                  </>
                )}
              </dl>
              {detail.source === "im" && detail.messages && detail.messages.length > 0 ? (
                <>
                  <div className="events-body-label">整段消息（共 {detail.messages.length} 条）</div>
                  <ol className="events-body events-messages md-content">
                    {detail.messages.map((m, i) => (
                      <li key={i} className="events-msg">
                        <div className="events-msg-head">
                          <span>{m.sender_name || "—"}</span>
                          <span aria-hidden="true"> · </span>
                          <span>{fmtDateTime(m.occurred_at)}</span>
                          {m.mentioned && <span className="events-msg-mention">@我</span>}
                        </div>
                        <div className="events-msg-body">
                          {m.body ? <Markdown content={m.body} /> : <span className="events-body-empty">（无正文）</span>}
                        </div>
                      </li>
                    ))}
                  </ol>
                </>
              ) : (
                <>
                  <div className="events-body-label">正文{detail.body_truncated ? "（内容过长，已截断）" : ""}</div>
                  {detail.body ? (
                    <div className="events-body md-content">
                      <Markdown content={detail.body} />
                    </div>
                  ) : (
                    <div className="events-body events-body-empty">（无正文）</div>
                  )}
                </>
              )}
              <EventTriage event={detail} announce={setAnnounce} />
            </>
          ) : (
            <div className="empty-state events-detail-empty">
              <h3>从左侧选一条事件查看详情</h3>
            </div>
          )}
        </section>
      </div>

      <div className="sr-only" aria-live="polite">
        {announce}
      </div>
    </section>
  );
}
