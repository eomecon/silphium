import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { fmtDateTime, fmtInt } from "../constants";
import { useDocumentVisible } from "../components/Toasts";
import {
  getDebugCall,
  listDebugCalls,
  saveDebugFeedback,
  type DebugCallDetail,
  type DebugCallItem,
  type DebugFeedback,
  type DebugSummary,
} from "../api/debug";

const EXECUTOR_OPTIONS = [
  { value: "", label: "全部来源" },
  { value: "silphium-chat-web", label: "Silphium Chat · Web" },
  { value: "silphium-chat-cli", label: "Silphium Chat · CLI" },
  { value: "qodercn", label: "QoderCN" },
];

const FEEDBACK_TAGS = [
  "答非所问",
  "不准确",
  "太啰嗦",
  "格式不符",
  "遗漏上下文",
  "工具调用错误",
  "响应慢",
  "提示词需优化",
];

function statusLabel(status: string): string {
  switch (status) {
    case "ok":
    case "completed":
      return "成功";
    case "running":
      return "运行中";
    case "canceled":
    case "interrupted":
      return "已中断";
    case "timeout":
      return "超时";
    case "error":
    case "failed":
      return "失败";
    default:
      return status || "—";
  }
}

function isErrorStatus(status: string): boolean {
  return status === "error" || status === "failed" || status === "timeout";
}

function rateText(prompt: number, cached: number): string {
  if (prompt <= 0) return "—";
  const rate = Math.max(0, Math.min(1, cached / prompt));
  return (rate * 100).toFixed(1) + "%";
}

function ratePercent(prompt: number, cached: number): number {
  if (prompt <= 0) return 0;
  return Math.max(0, Math.min(100, (cached / prompt) * 100));
}

function formatEvents(detail: DebugCallDetail): string {
  if (!detail.events?.length) return "";
  return detail.events
    .map((ev) =>
      JSON.stringify({
        seq: ev.seq,
        type: ev.type,
        ...(ev.payload && Object.keys(ev.payload).length ? { payload: ev.payload } : {}),
      }),
    )
    .join("\n");
}

function sourceClass(source: string): string {
  if (source === "qodercn") return "debug-source qodercn";
  if (source === "silphium-chat-cli") return "debug-source cli";
  return "debug-source";
}

function fmtMS(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "—";
  return `${fmtInt(Math.round(ms))} ms`;
}

function fmtRate(rate: number, hasSamples: boolean): string {
  if (!hasSamples || !Number.isFinite(rate)) return "—";
  return `${(rate * 100).toFixed(rate >= 0.1 ? 0 : 1)}%`;
}

function fmtChars(chars: number): string {
  if (!Number.isFinite(chars) || chars <= 0) return "—";
  if (chars >= 10000) return `${(chars / 1000).toFixed(1)}k`;
  return fmtInt(Math.round(chars));
}

function finishReasonLabel(reason: string): string {
  switch (reason) {
    case "stop":
      return "正常结束（stop）";
    case "length":
      return "长度截断（length）";
    case "tool_calls":
      return "工具调用（tool_calls）";
    case "content_filter":
      return "内容过滤（content_filter）";
    default:
      return reason;
  }
}

function feedbackVotes(summary: DebugSummary | undefined): number {
  return summary ? summary.positive_feedback + summary.negative_feedback : 0;
}

export function DebugPage() {
  const visible = useDocumentVisible();
  const [executor, setExecutor] = useState("");
  const [selectedId, setSelectedId] = useState("");

  const callsQuery = useQuery({
    queryKey: ["debug-calls", executor],
    queryFn: () => listDebugCalls(executor),
    refetchInterval: visible ? 5000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const detailQuery = useQuery({
    queryKey: ["debug-call", selectedId],
    queryFn: () => getDebugCall(selectedId),
    enabled: selectedId !== "",
    refetchOnWindowFocus: false,
    retry: false,
  });

  const data = callsQuery.data;
  const calls = data?.calls ?? [];
  const summary = data?.summary;
  const detail = detailQuery.data;

  useEffect(() => {
    if (!selectedId) return;
    const frame = requestAnimationFrame(() => {
      document.getElementById("debug-detail")?.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(frame);
  }, [selectedId]);

  const summaryCards = useMemo(() => {
    const votes = feedbackVotes(summary);
    return [
      { label: "调用总数", value: summary ? fmtInt(summary.total) : "—" },
      {
        label: "缓存命中率",
        value:
          summary && summary.prompt_tokens > 0
            ? fmtRate(summary.cache_hit_rate, true)
            : "—",
      },
      {
        label: "失败 / 中断",
        value: summary ? fmtInt(summary.errors) : "—",
        bad: Boolean(summary && summary.errors > 0),
      },
      {
        label: "首字延迟（均值）",
        value: summary ? fmtMS(summary.avg_ttft_ms) : "—",
      },
      {
        label: "输出速度",
        value: summary && summary.output_tps > 0 ? `${summary.output_tps.toFixed(1)} tok/s` : "—",
      },
      {
        label: "好评率",
        value: summary ? fmtRate(summary.positive_rate, votes > 0) : "—",
        bad: Boolean(summary && summary.negative_feedback > summary.positive_feedback),
      },
    ];
  }, [summary]);

  const selectCall = (item: DebugCallItem) => {
    setSelectedId(item.id);
  };

  return (
    <section id="page-settings" className="page" aria-labelledby="settings-title">
      <header className="page-head">
        <div>
          <div className="eyebrow">Gateway 设置</div>
          <h1 id="settings-title" tabIndex={-1}>
            调试
          </h1>
          <p className="page-desc">
            查看每次模型调用的原始提示词、响应与用量，区分 Silphium Chat 与 QoderCN，用于评估缓存命中和优化提示词。
          </p>
        </div>
        <div className="page-status">
          保留 {data?.retention_days ?? 7} 天 · reasoning 已脱敏
        </div>
      </header>

      <div id="tab-debug" className="settings-panel" role="region" aria-label="调用调试">
        {callsQuery.isError && (
          <div className="notice" role="alert">
            <span>
              {`加载调试数据失败：${callsQuery.error instanceof Error ? callsQuery.error.message : String(callsQuery.error)}`}
            </span>
            <button className="btn small" type="button" onClick={() => void callsQuery.refetch()}>
              重试
            </button>
          </div>
        )}

        <section className="section" aria-labelledby="debug-overview-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="debug-overview-title">
                调用概览
              </h2>
              <p className="section-desc">
                汇总最近 {data?.retention_days ?? 7} 天内的模型调用。来源按实际执行路径标记：聊天输入由 Silphium Chat 处理，SDLC 调度由 QoderCN 执行，不依赖会话的 CLI 配置。
              </p>
            </div>
            <div className="section-actions debug-toolbar">
              <select
                className="input debug-filter"
                aria-label="按执行来源筛选"
                value={executor}
                onChange={(event) => {
                  setExecutor(event.target.value);
                  setSelectedId("");
                }}
              >
                {EXECUTOR_OPTIONS.map((option) => (
                  <option key={option.value} value={option.value}>
                    {option.label}
                  </option>
                ))}
              </select>
              <button
                className="btn small"
                type="button"
                disabled={callsQuery.isFetching}
                onClick={() => void callsQuery.refetch()}
              >
                {callsQuery.isFetching ? "刷新中…" : "刷新"}
              </button>
            </div>
          </div>

          <div className="kpi-grid" aria-label="调试汇总指标">
            {summaryCards.map((card) => (
              <div className="kpi" key={card.label}>
                <span className="kpi-label">{card.label}</span>
                <span className={"value" + (card.bad ? " bad" : "")}>{card.value}</span>
              </div>
            ))}
          </div>

          {summary && Object.keys(summary.by_source).length > 0 && (
            <div className="debug-source-counts" aria-label="来源分布">
              {Object.entries(summary.by_source)
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([source, count]) => (
                  <button
                    key={source}
                    type="button"
                    className={"debug-source-chip" + (executor === source ? " active" : "")}
                    onClick={() => {
                      setExecutor(source);
                      setSelectedId("");
                    }}
                  >
                    <span className={sourceClass(source)}>{source}</span>
                    <span>{fmtInt(count)}</span>
                  </button>
                ))}
            </div>
          )}

          {summary && summary.total > 0 && (
            <div className="debug-metrics" aria-label="细节指标">
              <div className="debug-metric-group">
                <span className="debug-metric-title">性能与 Token</span>
                <div className="debug-metric-list">
                  <span>
                    平均延迟 <b>{fmtMS(summary.avg_latency_ms)}</b>
                  </span>
                  <span>
                    P50 <b>{fmtMS(summary.p50_latency_ms)}</b>
                  </span>
                  <span>
                    P95 <b>{fmtMS(summary.p95_latency_ms)}</b>
                  </span>
                  <span>
                    首字 P95 <b>{fmtMS(summary.p95_ttft_ms)}</b>
                  </span>
                  <span>
                    Token 均值{" "}
                    <b>
                      {fmtInt(Math.round(summary.avg_prompt_tokens))} 入 /{" "}
                      {fmtInt(Math.round(summary.avg_completion_tokens))} 出
                    </b>
                  </span>
                  <span>
                    Token 总量{" "}
                    <b>
                      {fmtInt(summary.prompt_tokens)} 入 · {fmtInt(summary.cached_tokens)} 缓存 ·{" "}
                      {fmtInt(summary.completion_tokens)} 出
                    </b>
                  </span>
                </div>
              </div>
              <div className="debug-metric-group">
                <span className="debug-metric-title">提示词结构与质量</span>
                <div className="debug-metric-list">
                  <span>
                    平均输入 <b>{fmtChars(summary.avg_prompt_chars)} 字符</b>
                  </span>
                  <span>
                    System <b>{fmtChars(summary.avg_system_chars)} 字符</b>
                  </span>
                  <span>
                    消息 <b>{summary.avg_messages > 0 ? summary.avg_messages.toFixed(1) : "—"}</b>
                  </span>
                  <span>
                    工具 <b>{summary.avg_tools_count > 0 ? summary.avg_tools_count.toFixed(1) : "—"}</b>
                  </span>
                  <span>
                    工具调用 <b>{fmtInt(summary.tool_calls)}</b>
                  </span>
                  <span className={summary.truncated > 0 ? "debug-metric-bad" : undefined}>
                    截断 <b>{fmtInt(summary.truncated)}</b>
                  </span>
                  <span className={summary.empty_outputs > 0 ? "debug-metric-bad" : undefined}>
                    空响应 <b>{fmtInt(summary.empty_outputs)}</b>
                  </span>
                </div>
              </div>
              <div className="debug-metric-group">
                <span className="debug-metric-title">反馈覆盖</span>
                <div className="debug-metric-list">
                  <span>
                    已反馈 <b>{fmtInt(summary.feedback_total)}</b>
                  </span>
                  <span>
                    覆盖率 <b>{fmtRate(summary.feedback_rate, summary.total > 0)}</b>
                  </span>
                  <span>
                    好评 <b>{fmtInt(summary.positive_feedback)}</b>
                  </span>
                  <span className={summary.negative_feedback > 0 ? "debug-metric-bad" : undefined}>
                    差评 <b>{fmtInt(summary.negative_feedback)}</b>
                  </span>
                </div>
              </div>
            </div>
          )}

          {summary && summary.feedback_tags.length > 0 && (
            <div className="debug-tag-row" aria-label="问题标签聚合">
              <span className="debug-metric-title">问题标签 Top</span>
              <div className="debug-feedback-tags">
                {summary.feedback_tags.map((tag) => (
                  <span className="debug-tag-chip" key={tag.tag}>
                    {tag.tag}
                    <b>{tag.count}</b>
                  </span>
                ))}
              </div>
            </div>
          )}

          {summary && summary.signals.length > 0 && (
            <div className="debug-signals" aria-label="迭代信号">
              {summary.signals.map((signal, index) => (
                <div
                  key={`${signal.title}-${index}`}
                  className={"debug-signal" + (signal.level === "warn" ? " warn" : "")}
                >
                  <strong>{signal.title}</strong>
                  <span>{signal.detail}</span>
                </div>
              ))}
            </div>
          )}
        </section>

        <section className="section" aria-labelledby="debug-calls-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="debug-calls-title">
                调用记录
              </h2>
              <p className="section-desc">
                点击任意一条查看未解析原文、解析输出、工具调用与事件；QoderCN 的 thinking 内容不会展示。
              </p>
            </div>
          </div>
          <div className="table-region table-scroll debug-table-region" role="region" aria-label="调用记录" tabIndex={0}>
            <table className="data-table debug-table">
              <thead>
                <tr>
                  <th scope="col">时间</th>
                  <th scope="col">发送来源</th>
                  <th scope="col">模型</th>
                  <th scope="col">状态</th>
                  <th scope="col">延迟 / 首字</th>
                  <th scope="col">输入 / 输出</th>
                  <th scope="col">缓存命中</th>
                  <th scope="col">反馈</th>
                  <th scope="col" className="actions-col">
                    原文
                  </th>
                </tr>
              </thead>
              <tbody>
                {calls.length ? (
                  calls.map((item) => (
                    <tr key={item.id} className={selectedId === item.id ? "is-selected" : undefined}>
                      <td className="time-col">{fmtDateTime(item.created_at)}</td>
                      <td>
                        <span className={sourceClass(item.source)}>{item.source_label}</span>
                      </td>
                      <td className="mono ellipsis" title={item.model || "—"}>
                        {item.model || "—"}
                      </td>
                      <td
                        className={isErrorStatus(item.status) ? "status-bad" : "status-ok"}
                        title={item.error || statusLabel(item.status)}
                      >
                        {statusLabel(item.status)}
                        {item.finish_reason === "length" && (
                          <span className="debug-trunc-badge">截断</span>
                        )}
                      </td>
                      <td>
                        <div>{item.latency_ms > 0 ? `${fmtInt(item.latency_ms)} ms` : "—"}</div>
                        {item.ttft_ms > 0 && (
                          <div className="debug-sub">首字 {fmtInt(item.ttft_ms)} ms</div>
                        )}
                      </td>
                      <td>
                        {fmtInt(item.prompt_tokens)} / {fmtInt(item.completion_tokens)}
                      </td>
                      <td>
                        <span className="rate-cell">
                          <span className="rate-bar" aria-hidden="true">
                            <span
                              style={{
                                width: `${ratePercent(item.prompt_tokens, item.cached_tokens).toFixed(1)}%`,
                              }}
                            />
                          </span>
                          <span className="rate-num">
                            {rateText(item.prompt_tokens, item.cached_tokens)}
                          </span>
                        </span>
                      </td>
                      <td>
                        {item.feedback?.rating ? (
                          <span
                            className={"debug-feedback-badge " + item.feedback.rating}
                            title={item.feedback.note || item.feedback.tags.join("、")}
                          >
                            {item.feedback.rating === "good" ? "好评" : "差评"}
                            {item.feedback.tags.length > 0 && (
                              <span>{item.feedback.tags[0]}</span>
                            )}
                          </span>
                        ) : (
                          <span className="debug-sub">—</span>
                        )}
                      </td>
                      <td className="actions-col">
                        <button
                          type="button"
                          className="btn small"
                          aria-label={`查看 ${item.source_label} 调用原文`}
                          onClick={() => selectCall(item)}
                        >
                          查看
                        </button>
                      </td>
                    </tr>
                  ))
                ) : (
                  <tr>
                    <td colSpan={9} className="empty-cell">
                      {callsQuery.isLoading ? "加载中…" : "暂无调用记录"}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>

        {selectedId && (
          <section
            id="debug-detail"
            className="section debug-detail"
            aria-labelledby="debug-detail-title"
            tabIndex={-1}
          >
            <div className="section-head">
              <div>
                <h2 className="section-title" id="debug-detail-title">
                  调用详情
                </h2>
                <p className="section-desc mono">{selectedId}</p>
              </div>
              <div className="section-actions">
                <button
                  className="btn small"
                  type="button"
                  onClick={() => setSelectedId("")}
                >
                  关闭
                </button>
              </div>
            </div>

            {detailQuery.isError && (
              <div className="notice" role="alert">
                <span>
                  {`加载调用详情失败：${detailQuery.error instanceof Error ? detailQuery.error.message : String(detailQuery.error)}`}
                </span>
                <button className="btn small" type="button" onClick={() => void detailQuery.refetch()}>
                  重试
                </button>
              </div>
            )}
            {detailQuery.isLoading && <div className="debug-loading">加载中…</div>}
            {detail && <DebugDetail detail={detail} />}
          </section>
        )}
      </div>
    </section>
  );
}

function DebugDetail({ detail }: { detail: DebugCallDetail }) {
  const eventText = formatEvents(detail);
  const toolText = detail.tool_calls ? JSON.stringify(detail.tool_calls, null, 2) : "";
  const metaRows: Array<[string, string]> = [
    ["发送来源", detail.source_label],
    ["类型", detail.kind === "agent" ? "Agent 调度（QoderCN 等）" : "LLM 调用（Silphium Chat）"],
    ["模型", detail.model || "—"],
    ["状态", `${statusLabel(detail.status)}${detail.error ? ` · ${detail.error}` : ""}`],
    ["延迟", detail.latency_ms > 0 ? `${fmtInt(detail.latency_ms)} ms` : "—"],
    ["首字延迟", fmtMS(detail.ttft_ms)],
  ];
  if (detail.finish_reason) {
    metaRows.push(["结束原因", finishReasonLabel(detail.finish_reason)]);
  }
  if (detail.messages_count > 0) {
    metaRows.push([
      "提示词结构",
      `${fmtInt(detail.prompt_chars)} 字符 · system ${fmtInt(detail.system_chars)} 字符 · ${fmtInt(detail.messages_count)} 条消息 · ${fmtInt(detail.tools_count)} 个工具`,
    ]);
  } else if (detail.prompt_chars > 0) {
    metaRows.push(["提示词长度", `${fmtInt(detail.prompt_chars)} 字符`]);
  }
  if (detail.kind === "llm" || detail.output_chars > 0 || detail.tool_call_count > 0) {
    metaRows.push([
      "输出结构",
      `${fmtInt(detail.output_chars)} 字符 · ${fmtInt(detail.tool_call_count)} 次工具调用`,
    ]);
  }
  metaRows.push(
    [
      "Token",
      `输入 ${fmtInt(detail.prompt_tokens)} · 输出 ${fmtInt(detail.completion_tokens)} · 命中缓存 ${fmtInt(detail.cached_tokens)}（${rateText(detail.prompt_tokens, detail.cached_tokens)}）`,
    ],
    ["时间", fmtDateTime(detail.created_at)],
  );
  if (detail.session_id) metaRows.push(["会话", detail.session_id]);
  if (detail.turn_id) metaRows.push(["用户消息", detail.turn_id]);
  if (detail.work_item_id) metaRows.push(["工作项", detail.work_item_id]);
  if (detail.stage) metaRows.push(["阶段", detail.stage]);
  if (detail.cwd) metaRows.push(["工作目录", detail.cwd]);
  if (detail.prompt_hash) metaRows.push(["提示词哈希", detail.prompt_hash]);
  if (detail.endpoint) metaRows.push(["上游地址", detail.endpoint]);

  return (
    <div className="debug-detail-body">
      {detail.reasoning_redacted && (
        <div className="debug-notice">
          模型 reasoning / thinking 内容已脱敏，不会写入数据库或展示。
        </div>
      )}
      {(detail.request_truncated || detail.response_truncated) && (
        <div className="debug-notice">
          {detail.request_truncated ? "请求原文" : "响应原文"}超过 1 MiB，已截断保存。
        </div>
      )}

      <DebugFeedbackEditor callId={detail.id} feedback={detail.feedback} />

      <dl className="kv-grid debug-kv">
        {metaRows.map(([label, value]) => (
          <div key={label} style={{ display: "contents" }}>
            <dt>{label}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>

      <DebugBlock
        title={detail.kind === "agent" ? "发送给 Agent 的原始提示词" : "请求原文（JSON）"}
        content={detail.raw_request}
        empty="（空）"
      />
      {detail.kind !== "agent" && (
        <DebugBlock
          title="响应原文（SSE / 错误）"
          content={detail.raw_response}
          empty="（未捕获到响应体）"
        />
      )}
      <DebugBlock
        title="解析输出"
        content={detail.output_text}
        empty="（无文本输出）"
      />
      {toolText && <DebugBlock title="工具调用" content={toolText} empty="" />}
      {eventText && <DebugBlock title="调度事件（thinking 已过滤）" content={eventText} empty="" />}
    </div>
  );
}

function DebugFeedbackEditor({
  callId,
  feedback,
}: {
  callId: string;
  feedback?: DebugFeedback;
}) {
  const queryClient = useQueryClient();
  const [rating, setRating] = useState(feedback?.rating || "");
  const [tags, setTags] = useState<string[]>(feedback?.tags || []);
  const [note, setNote] = useState(feedback?.note || "");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    setRating(feedback?.rating || "");
    setTags(feedback?.tags || []);
    setNote(feedback?.note || "");
  }, [callId, feedback?.updated_at]);

  useEffect(() => {
    setNotice("");
    setError("");
  }, [callId]);

  const mutation = useMutation({
    mutationFn: (payload: { rating: string; tags: string[]; note: string }) =>
      saveDebugFeedback(callId, payload),
    onSuccess: (_data, payload) => {
      setError("");
      setNotice(payload.rating ? "反馈已保存" : "反馈已清除");
      if (!payload.rating) {
        setRating("");
        setTags([]);
        setNote("");
      }
      void queryClient.invalidateQueries({ queryKey: ["debug-calls"] });
      void queryClient.invalidateQueries({ queryKey: ["debug-call", callId] });
    },
    onError: (err) => {
      setNotice("");
      setError(err instanceof Error ? err.message : String(err));
    },
  });

  const toggleTag = (tag: string) => {
    setTags((current) =>
      current.includes(tag) ? current.filter((item) => item !== tag) : [...current, tag],
    );
  };

  const submit = () => {
    if (!rating) return;
    setError("");
    setNotice("");
    mutation.mutate({ rating, tags, note: note.trim() });
  };

  const clear = () => {
    setError("");
    setNotice("");
    mutation.mutate({ rating: "", tags: [], note: "" });
  };

  const allTags = [...FEEDBACK_TAGS, ...tags.filter((tag) => !FEEDBACK_TAGS.includes(tag))];
  const hasFeedback = Boolean(feedback?.rating || rating || tags.length > 0 || note);

  return (
    <form
      className="debug-feedback"
      onSubmit={(event) => {
        event.preventDefault();
        submit();
      }}
    >
      <div className="debug-feedback-head">
        <div>
          <h3>人工反馈</h3>
          <p>标记回答质量与问题标签，汇总后用于发现提示词与调用配置的改进方向。</p>
        </div>
        {feedback?.updated_at && (
          <span className="debug-sub">更新于 {fmtDateTime(feedback.updated_at)}</span>
        )}
      </div>
      <div className="debug-feedback-row">
        <div className="debug-feedback-rating" role="group" aria-label="回答评价">
          <button
            type="button"
            className={"debug-rate-btn good" + (rating === "good" ? " active" : "")}
            aria-pressed={rating === "good"}
            onClick={() => setRating(rating === "good" ? "" : "good")}
          >
            好评
          </button>
          <button
            type="button"
            className={"debug-rate-btn bad" + (rating === "bad" ? " active" : "")}
            aria-pressed={rating === "bad"}
            onClick={() => setRating(rating === "bad" ? "" : "bad")}
          >
            差评
          </button>
        </div>
        <div className="debug-feedback-tags" role="group" aria-label="问题标签">
          {allTags.map((tag) => {
            const active = tags.includes(tag);
            return (
              <button
                key={tag}
                type="button"
                className={"debug-tag-toggle" + (active ? " active" : "")}
                aria-pressed={active}
                onClick={() => toggleTag(tag)}
              >
                {tag}
              </button>
            );
          })}
        </div>
      </div>
      <textarea
        className="input debug-feedback-note"
        rows={3}
        maxLength={2000}
        placeholder="备注：哪里答偏了、期望输出是什么、对应哪段提示词或工具。"
        value={note}
        onChange={(event) => setNote(event.target.value)}
      />
      <div className="debug-feedback-actions">
        <button
          type="submit"
          className="btn primary small"
          disabled={!rating || mutation.isPending}
        >
          {mutation.isPending ? "保存中…" : "保存反馈"}
        </button>
        {hasFeedback && (
          <button
            type="button"
            className="btn small"
            disabled={mutation.isPending}
            onClick={clear}
          >
            清除
          </button>
        )}
        {notice && <span className="debug-feedback-msg">{notice}</span>}
        {error && (
          <span className="debug-feedback-msg bad" role="alert">
            {error}
          </span>
        )}
      </div>
    </form>
  );
}

function DebugBlock({
  title,
  content,
  empty,
}: {
  title: string;
  content: string;
  empty: string;
}) {
  const text = content || "";
  return (
    <div className="debug-block">
      <div className="debug-block-head">
        <h3>{title}</h3>
        <span>{text ? `${fmtInt(text.length)} 字符` : ""}</span>
      </div>
      <pre className="debug-pre">{text || empty}</pre>
    </div>
  );
}
