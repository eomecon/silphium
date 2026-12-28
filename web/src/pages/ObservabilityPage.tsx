import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { api } from "../api";
import { kbStats } from "../api/kb";
import {
  cacheRateInfo,
  fmtBytes,
  fmtInt,
  fmtTime,
  pct,
} from "../constants";
import { useLiveStatus } from "../components/LiveStatus";
import { useDocumentVisible } from "../components/Toasts";
import type { StatsSnapshot, TokenStats } from "../types";

type SortKey =
  | "vendor"
  | "model"
  | "requests"
  | "prompt_tokens"
  | "completion_tokens"
  | "cached_tokens"
  | "cache_write_tokens"
  | "cache_hit_rate";

interface SortState {
  key: SortKey;
  dir: "asc" | "desc";
}

interface VendorRow extends TokenStats {
  key: string;
  vendor: string;
  model: string;
}

const COLUMNS: { key: SortKey; label: string; optional?: boolean }[] = [
  { key: "vendor", label: "厂商" },
  { key: "model", label: "模型" },
  { key: "requests", label: "请求" },
  { key: "prompt_tokens", label: "输入" },
  { key: "completion_tokens", label: "输出" },
  { key: "cached_tokens", label: "缓存读取" },
  { key: "cache_write_tokens", label: "缓存写入", optional: true },
  { key: "cache_hit_rate", label: "缓存命中率" },
];

function vendorRows(data: Record<string, TokenStats> | undefined, sort: SortState): VendorRow[] {
  const rows: VendorRow[] = Object.entries(data || {}).map(([key, stats]) => {
    const slash = key.indexOf("/");
    return {
      key,
      ...stats,
      vendor: slash >= 0 ? key.slice(0, slash) : "—",
      model: slash >= 0 ? key.slice(slash + 1) : key,
    };
  });
  const dir = sort.dir === "asc" ? 1 : -1;
  rows.sort((a, b) => {
    if (sort.key === "vendor" || sort.key === "model") {
      return a[sort.key].localeCompare(b[sort.key]) * dir;
    }
    return ((a[sort.key] || 0) - (b[sort.key] || 0)) * dir;
  });
  return rows;
}

export function ObservabilityPage() {
  const live = useLiveStatus();
  const visible = useDocumentVisible();
  const [sort, setSort] = useState<SortState>({ key: "requests", dir: "desc" });

  const statsQuery = useQuery({
    queryKey: ["stats"],
    queryFn: () => api<StatsSnapshot>("/stats"),
    refetchInterval: visible ? 2000 : false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const kbQuery = useQuery({
    queryKey: ["kb", "stats", 30],
    queryFn: () => kbStats(30),
    refetchInterval: visible ? 15000 : false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const data = statsQuery.data;
  const rows = useMemo(
    () => vendorRows(data?.by_vendor_model, sort),
    [data?.by_vendor_model, sort],
  );
  const endpoints = useMemo(() => {
    const map = data?.by_endpoint || {};
    return Object.keys(map)
      .sort()
      .map((key) => ({ key, ...map[key] }));
  }, [data?.by_endpoint]);
  const recent = useMemo(
    () => (Array.isArray(data?.recent) ? [...data.recent].reverse() : []),
    [data?.recent],
  );
  const cacheInfo = data ? cacheRateInfo(data) : { text: "—", pct: 0, empty: true };

  const setSortKey = (key: SortKey) => {
    setSort((current) => {
      if (current.key === key) {
        return { key, dir: current.dir === "asc" ? "desc" : "asc" };
      }
      return { key, dir: key === "vendor" || key === "model" ? "asc" : "desc" };
    });
  };

  return (
    <section id="page-settings" className="page" aria-labelledby="settings-title">
      <header className="page-head">
        <div>
          <div className="eyebrow">Gateway 设置</div>
          <h1 id="settings-title" tabIndex={-1}>
            观测
          </h1>
          <p className="page-desc">查看 Gateway 运行概览、压缩收益、端点与模型统计。</p>
        </div>
        <div className="page-status">{live.sub}</div>
      </header>

      <div id="tab-observability" className="settings-panel" role="region" aria-label="运行观测">
        {statsQuery.isError && (
          <div id="statsError" className="notice" role="alert">
            <span>
              {`加载观测数据失败：${statsQuery.error instanceof Error ? statsQuery.error.message : String(statsQuery.error)}`}
            </span>
            <button
              id="stats-retry"
              className="btn small"
              type="button"
              onClick={() => void statsQuery.refetch()}
            >
              重试
            </button>
          </div>
        )}

        <section className="section" aria-labelledby="overview-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="overview-title">
                运行概览
              </h2>
              <p className="section-desc">请求量、压缩收益、延迟与 Token 用量；每 2 秒刷新当前页面。</p>
            </div>
            <div className="section-actions">
              <button
                id="stats-refresh"
                className="btn small"
                type="button"
                disabled={statsQuery.isFetching}
                onClick={() => void statsQuery.refetch()}
              >
                {statsQuery.isFetching ? "刷新中…" : "刷新"}
              </button>
            </div>
          </div>
          <div className="kpi-grid" aria-label="运行指标">
            <div className="kpi">
              <span className="kpi-label">请求总数</span>
              <span className="value" id="t-requests">
                {data ? fmtInt(data.requests) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">已压缩请求</span>
              <span className="value" id="t-compressed">
                {data ? fmtInt(data.compressed) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">节省字节</span>
              <span className="value" id="t-saved">
                {data ? fmtBytes(data.bytes_saved) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">节省率</span>
              <span className="value" id="t-rate">
                {data ? (data.requests > 0 ? `${((Number(data.save_rate) || 0) * 100).toFixed(1)}%` : "—") : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">平均延迟</span>
              <span className="value" id="t-latency">
                {data ? (data.requests > 0 ? `${fmtInt(data.avg_latency_ms)} ms` : "—") : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">响应字节</span>
              <span className="value" id="t-resp">
                {data ? fmtBytes(data.resp_bytes) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">错误</span>
              <span className={`value${data && data.errors > 0 ? " bad" : ""}`} id="t-errors">
                {data ? fmtInt(data.errors) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">上游错误</span>
              <span
                className={`value${data && data.upstream_errors > 0 ? " bad" : ""}`}
                id="t-upstream"
              >
                {data ? fmtInt(data.upstream_errors) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">输入 Token</span>
              <span className="value" id="t-prompt">
                {data ? fmtInt(data.prompt_tokens) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">输出 Token</span>
              <span className="value" id="t-completion">
                {data ? fmtInt(data.completion_tokens) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">缓存读取 Token</span>
              <span className="value" id="t-cached">
                {data ? fmtInt(data.cached_tokens) : "—"}
              </span>
            </div>
            <div className="kpi">
              <span className="kpi-label">缓存命中率</span>
              <span className="value" id="t-cache-rate">
                {data ? cacheInfo.text : "—"}
              </span>
            </div>
          </div>
        </section>

        {kbQuery.data ? (
          <section className="section" aria-labelledby="kb-overview-title">
            <div className="section-head">
              <div>
                <h2 className="section-title" id="kb-overview-title">
                  知识库概览
                </h2>
                <p className="section-desc">最近 30 天的知识库归因（注入 → 引用 → 反馈）与治理事件。</p>
              </div>
              <div className="section-actions">
                <Link className="btn small" to="/knowledge">
                  治理知识库
                </Link>
              </div>
            </div>
            <div className="kpi-grid" aria-label="知识库指标">
              <div className="kpi">
                <span className="kpi-label">记忆总数</span>
                <span className="value">{fmtInt(kbQuery.data.memory.total)}</span>
              </div>
              <div className="kpi">
                <span className="kpi-label">已入册</span>
                <span className="value">
                  {fmtInt(kbQuery.data.memory.by_status?.adopted ?? 0)}
                </span>
              </div>
              <div className="kpi">
                <span className="kpi-label">待确认</span>
                <span className="value">
                  {fmtInt(kbQuery.data.memory.by_status?.candidate ?? 0)}
                </span>
              </div>
              <div className="kpi">
                <span className="kpi-label">引用标注</span>
                <span className="value">{fmtInt(kbQuery.data.memory.cite_count)}</span>
              </div>
              <div className="kpi">
                <span className="kpi-label">上下文注入</span>
                <span className="value">{fmtInt(kbQuery.data.memory.inject_count)}</span>
              </div>
              <div className="kpi">
                <span className="kpi-label">治理事件（30 天）</span>
                <span className="value">{fmtInt(kbQuery.data.events.total)}</span>
              </div>
            </div>
          </section>
        ) : null}

        <details className="collapsible" id="endpoint-details">
          <summary>
            <span className="summary-left">
              <span className="summary-title">端点统计</span>
              <span className="summary-count" id="endpoint-count">
                {endpoints.length} 个端点
              </span>
            </span>
          </summary>
          <div className="collapsible-body">
            <div className="table-region" role="region" aria-label="端点统计" tabIndex={0}>
              <table className="data-table">
                <thead>
                  <tr>
                    <th scope="col">端点</th>
                    <th scope="col">请求</th>
                    <th scope="col">已压缩</th>
                    <th scope="col">输入</th>
                    <th scope="col">输出</th>
                    <th scope="col">节省率</th>
                  </tr>
                </thead>
                <tbody id="endpoints">
                  {endpoints.length ? (
                    endpoints.map((entry) => (
                      <tr key={entry.key}>
                        <td className="mono ellipsis" title={entry.key}>
                          {entry.key}
                        </td>
                        <td>{fmtInt(entry.requests)}</td>
                        <td>{fmtInt(entry.compressed)}</td>
                        <td>{fmtBytes(entry.bytes_in)}</td>
                        <td>{fmtBytes(entry.bytes_out)}</td>
                        <td>{pct(entry.bytes_in, entry.bytes_out)}</td>
                      </tr>
                    ))
                  ) : (
                    <tr>
                      <td colSpan={6} className="empty-cell">
                        暂无数据
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </details>

        <section className="section" aria-labelledby="vendor-models-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="vendor-models-title">
                按厂商 / 模型统计
              </h2>
              <p className="section-desc">
                按实际转发的 <code>厂商/模型</code> 汇总；缓存命中率 = 缓存读取 Token /
                输入 Token，无缓存数据时显示 —。
              </p>
            </div>
          </div>
          <div
            className="table-region table-scroll sticky-first"
            role="region"
            aria-label="按厂商和模型统计"
            tabIndex={0}
          >
            <table className="data-table vendor-table" id="vendor-model-table">
              <thead>
                <tr>
                  {COLUMNS.map((column) => {
                    const active = sort.key === column.key;
                    return (
                      <th
                        scope="col"
                        key={column.key}
                        data-sort-th={column.key}
                        aria-sort={
                          active ? (sort.dir === "asc" ? "ascending" : "descending") : undefined
                        }
                        className={column.optional ? "col-optional" : undefined}
                      >
                        <button
                          className="th-sort"
                          type="button"
                          data-sort={column.key}
                          onClick={() => setSortKey(column.key)}
                        >
                          {column.label}
                        </button>
                      </th>
                    );
                  })}
                </tr>
              </thead>
              <tbody id="vendor-models">
                {rows.length ? (
                  rows.map((row) => {
                    const info = cacheRateInfo(row);
                    return (
                      <tr key={row.key}>
                        <td className="mono">{row.vendor}</td>
                        <td className="mono ellipsis" title={row.key}>
                          {row.model}
                        </td>
                        <td>{fmtInt(row.requests)}</td>
                        <td>{fmtInt(row.prompt_tokens)}</td>
                        <td>{fmtInt(row.completion_tokens)}</td>
                        <td>{fmtInt(row.cached_tokens)}</td>
                        <td className="col-optional">{fmtInt(row.cache_write_tokens)}</td>
                        <td>
                          <span className="rate-cell">
                            {!info.empty && (
                              <span className="rate-bar" aria-hidden="true">
                                <span style={{ width: `${info.pct.toFixed(1)}%` }} />
                              </span>
                            )}
                            <span className="rate-num">{info.text}</span>
                          </span>
                        </td>
                      </tr>
                    );
                  })
                ) : (
                  <tr>
                    <td colSpan={8} className="empty-cell">
                      暂无数据
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>

        <section className="section" aria-labelledby="recent-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="recent-title">
                最近请求
              </h2>
              <p className="section-desc">环形缓冲区中最近 100 条代理请求，按时间倒序。</p>
            </div>
          </div>
          <div
            className="table-region table-scroll"
            role="region"
            aria-label="最近请求"
            tabIndex={0}
          >
            <table className="data-table recent-table">
              <thead>
                <tr>
                  <th scope="col" className="time-col">
                    时间
                  </th>
                  <th scope="col">端点</th>
                  <th scope="col">状态</th>
                  <th scope="col">输入</th>
                  <th scope="col" className="col-optional">
                    输出
                  </th>
                  <th scope="col" className="col-optional">
                    响应
                  </th>
                  <th scope="col">延迟</th>
                  <th scope="col" className="col-optional">
                    备注
                  </th>
                </tr>
              </thead>
              <tbody id="recent">
                {recent.length ? (
                  recent.map((request) => {
                    const ok = request.status >= 200 && request.status < 400 && !request.error;
                    return (
                      <tr key={request.seq}>
                        <td className="time-col">{fmtTime(request.time)}</td>
                        <td className="mono ellipsis" title={request.endpoint}>
                          {request.endpoint}
                        </td>
                        <td className={ok ? "status-ok" : "status-bad"}>{request.status}</td>
                        <td>{fmtBytes(request.in_bytes)}</td>
                        <td className="col-optional">{fmtBytes(request.out_bytes)}</td>
                        <td className="col-optional">{fmtBytes(request.resp_bytes)}</td>
                        <td>{fmtInt(request.latency_ms)} ms</td>
                        <td className="col-optional muted">
                          {request.error || (request.compressed ? "已压缩" : "未压缩")}
                        </td>
                      </tr>
                    );
                  })
                ) : (
                  <tr>
                    <td colSpan={8} className="empty-cell">
                      暂无数据
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>
      </div>
    </section>
  );
}
