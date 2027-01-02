import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, jsonBody } from "../api";
import {
  BAILIAN_CODING_PLAN_CONSOLE_URL,
  BAILIAN_CONSOLE_URL,
  billingLabel,
  fmtDateTime,
  fmtInt,
  fmtTime,
  metaSummary,
  usageWindowLabel,
  vendorLabel,
} from "../constants";
import { ProviderModal } from "../components/ProviderModal";
import { useLiveStatus } from "../components/LiveStatus";
import { useToast } from "../components/Toasts";
import type { Provider, ProviderData, ProviderUsage, UsageReport, UsageWindow } from "../types";
import { PageHeader } from "../components/PageHeader";

const CODING_PLAN_WINDOW_ORDER: Record<string, number> = {
  Month: 0,
  Week: 1,
  Day: 2,
  Hour: 3,
};
const CODING_PLAN_FALLBACK_WINDOWS: UsageWindow[] = [
  { key: "per1Month", count: 1, unit: "Month" },
  { key: "per1Week", count: 1, unit: "Week" },
  { key: "per5Hour", count: 5, unit: "Hour" },
];

function codingPlanWindowLabel(win: UsageWindow): string {
  if (win.unit === "Month") return "月";
  if (win.unit === "Week") return "周";
  if (win.unit === "Day") return win.count > 1 ? `${win.count} 天` : "天";
  if (win.unit === "Hour") return win.count > 1 ? `${win.count} 小时` : "小时";
  return usageWindowLabel(win);
}

function sortUsageWindows(windows: UsageWindow[], multi: boolean): UsageWindow[] {
  if (!multi) return windows;
  return [...windows].sort((a, b) => {
    const diff =
      (CODING_PLAN_WINDOW_ORDER[a.unit] ?? 99) - (CODING_PLAN_WINDOW_ORDER[b.unit] ?? 99);
    if (diff !== 0) return diff;
    return (b.count || 0) - (a.count || 0);
  });
}

function fillEndLabelStyle(percent: number | null): CSSProperties | undefined {
  if (percent === null) return undefined;
  const clamped = Math.max(0, Math.min(100, percent));
  if (clamped >= 70) {
    return {
      left: "auto",
      right: `max(calc(${(100 - clamped).toFixed(1)}% + 6px), 30px)`,
    };
  }
  return {
    left: `calc(${clamped.toFixed(1)}% + 6px)`,
    right: "auto",
  };
}

function usageFillStyle(percent: number): CSSProperties {
  const clamped = Math.max(0, Math.min(100, percent));
  return { width: `${clamped.toFixed(1)}%` };
}

function usageLevelClass(percent: number): string {
  if (percent >= 95) return " danger";
  if (percent >= 85) return " high";
  if (percent >= 75) return " warn";
  return "";
}

function UsageDivider({ provider }: { provider: Provider }) {
  const isCodingPlan = Boolean(provider.coding_plan);
  const planLabel = isCodingPlan ? "Coding Plan" : "Token Plan";
  const consoleURL =
    provider.console_url ||
    (isCodingPlan ? BAILIAN_CODING_PLAN_CONSOLE_URL : BAILIAN_CONSOLE_URL);
  const usage = useQuery({
    queryKey: ["usage", provider.name],
    queryFn: () => api<ProviderUsage>(`/api/providers/${encodeURIComponent(provider.name)}/usage`),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const data = usage.data;
  const sourceWindows: UsageWindow[] = data?.windows?.length
    ? data.windows
    : isCodingPlan
      ? CODING_PLAN_FALLBACK_WINDOWS
      : [{ key: "per1Month", count: 1, unit: "Month" }];
  const windows = sortUsageWindows(sourceWindows, isCodingPlan);
  const items = windows.map((win, index) => {
    const raw = win.used_percent;
    const hasValue = raw !== null && raw !== undefined && !Number.isNaN(Number(raw));
    return {
      key: win.key || String(index),
      label: isCodingPlan ? codingPlanWindowLabel(win) : usageWindowLabel(win),
      used: hasValue ? Math.max(0, Math.min(100, Number(raw) || 0)) : null,
      reset: win.reset_at ? fmtDateTime(win.reset_at) : "",
    };
  });
  const numeric = items.filter((item) => item.used !== null);
  const peak = numeric.length
    ? Math.max(...numeric.map((item) => item.used ?? 0))
    : null;
  const showLines = isCodingPlan && Boolean(data) && items.length > 0;

  const tooltipLines = [`${planLabel} 用量`];
  let labelText = `${planLabel} 用量读取中…`;
  let stateClass = " is-loading";
  if (usage.isError && !data) {
    stateClass = " is-error";
    labelText = `${planLabel} 用量获取失败`;
    tooltipLines.push(
      usage.error instanceof Error ? usage.error.message : "获取用量失败",
      "配置步骤：点该厂商的「编辑」，查看弹窗里的「百炼用量查询配置」",
      `打开百炼后台：${consoleURL}`,
    );
  } else if (data) {
    stateClass = "";
    labelText =
      items.length === 0 || items.every((item) => item.used === null)
        ? `${planLabel} 用量 不限量`
        : items
            .map((item) =>
              item.used === null
                ? `${item.label} 不限量`
                : item.label
                  ? `${item.label} ${item.used.toFixed(1)}%`
                  : `${item.used.toFixed(1)}%`,
            )
            .join(" · ");
    for (const item of items) {
      tooltipLines.push(
        `${item.label || "窗口"}：${
          item.used === null
            ? "该窗口可能不限量，请到百炼后台确认"
            : `已用 ${item.used.toFixed(1)}%`
        }${item.reset ? `，重置 ${item.reset}` : ""}`,
      );
    }
    if (data.checked_at) tooltipLines.push(`更新于 ${fmtTime(data.checked_at)}`);
  } else {
    tooltipLines.push("正在获取用量…");
  }
  const tooltip = tooltipLines.join("\n");

  return (
    <div
      className={`usage-divider${showLines ? " usage-divider-multi" : ""}${stateClass}`}
      title={tooltip}
    >
      {showLines ? (
        items.map((item) => {
          const itemLabel =
            item.used === null
              ? `${item.label} 不限量`
              : `${item.label} ${item.used.toFixed(1)}%`;
          return (
            <div className="usage-divider-line" key={item.key}>
              <div
                className="usage-divider-track"
                role={item.used === null ? undefined : "progressbar"}
                aria-label={item.used === null ? undefined : `${planLabel} 用量 ${item.label}`}
                aria-valuemin={item.used === null ? undefined : 0}
                aria-valuemax={item.used === null ? undefined : 100}
                aria-valuenow={item.used === null ? undefined : Number(item.used.toFixed(1))}
              >
                {item.used !== null && (
                  <div
                    className={`usage-divider-fill${usageLevelClass(item.used)}`}
                    style={usageFillStyle(item.used)}
                  />
                )}
              </div>
              <span className="usage-divider-label" style={fillEndLabelStyle(item.used)}>
                {itemLabel}
              </span>
            </div>
          );
        })
      ) : (
        <>
          <div
            className="usage-divider-track"
            role={peak === null ? undefined : "progressbar"}
            aria-label={peak === null ? undefined : `${planLabel} 用量最高占用`}
            aria-valuemin={peak === null ? undefined : 0}
            aria-valuemax={peak === null ? undefined : 100}
            aria-valuenow={peak === null ? undefined : Number(peak.toFixed(1))}
          >
            {peak !== null && (
              <div
                className={`usage-divider-fill${usageLevelClass(peak)}`}
                style={usageFillStyle(peak)}
              />
            )}
          </div>
          <span className="usage-divider-label" style={fillEndLabelStyle(peak)}>
            {labelText}
          </span>
        </>
      )}
      <button
        className="usage-divider-refresh"
        type="button"
        title={`刷新 ${planLabel} 用量`}
        aria-label={`刷新 ${planLabel} 用量`}
        disabled={usage.isFetching}
        onClick={() => void usage.refetch()}
      >
        {usage.isFetching ? "…" : "↻"}
      </button>
    </div>
  );
}

const USAGE_FEATURE_LABELS: Record<string, string> = {
  chat: "对话",
  triage: "研判",
  report: "周报",
  auto: "自动任务",
};
const USAGE_CALLER_LABELS: Record<string, string> = {
  local: "本机",
  token: "静态 token",
  remote: "远程",
};
const USAGE_ACCOUNT_LABELS: Record<string, string> = {
  personal: "个人账号",
  company: "公司账号",
  "": "未标注",
};

function usageFeatureLabel(feature: string): string {
  return USAGE_FEATURE_LABELS[feature] ?? (feature || "未标注");
}

function usageCallerLabel(caller: string): string {
  return USAGE_CALLER_LABELS[caller] ?? (caller || "未标注");
}

function usageAccountLabel(account: string): string {
  return USAGE_ACCOUNT_LABELS[account] ?? account;
}

function usagePercent(share: number): string {
  return (share * 100).toFixed(1) + "%";
}

function usageMonthOptions(): { value: string; label: string }[] {
  const out: { value: string; label: string }[] = [];
  const now = new Date();
  for (let i = 0; i < 6; i++) {
    const d = new Date(now.getFullYear(), now.getMonth() - i, 1);
    const value = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
    out.push({ value, label: `${d.getFullYear()} 年 ${d.getMonth() + 1} 月` });
  }
  return out;
}

interface UsageFeatureRow {
  account: string;
  caller: string;
  feature: string;
  requests: number;
  prompt: number;
  completion: number;
  total: number;
}

function UsageAttributionSection() {
  const months = useMemo(() => usageMonthOptions(), []);
  const [month, setMonth] = useState(() => months[0]?.value ?? "");
  const reportQuery = useQuery({
    queryKey: ["usage-report", month],
    queryFn: () => api<UsageReport>(`/api/usage/report?month=${encodeURIComponent(month)}`),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const report = reportQuery.data;
  const featureRows = useMemo(() => {
    if (!report) return [];
    const groups = new Map<string, UsageFeatureRow>();
    for (const row of report.rows) {
      const key = `${row.account}\u0000${row.caller}\u0000${row.feature}`;
      const cur = groups.get(key);
      if (cur) {
        cur.requests += row.requests;
        cur.prompt += row.prompt_tokens;
        cur.completion += row.completion_tokens;
        cur.total += row.total_tokens;
      } else {
        groups.set(key, {
          account: row.account,
          caller: row.caller,
          feature: row.feature,
          requests: row.requests,
          prompt: row.prompt_tokens,
          completion: row.completion_tokens,
          total: row.total_tokens,
        });
      }
    }
    return [...groups.values()].sort((a, b) => b.total - a.total);
  }, [report]);

  return (
    <section className="section" aria-labelledby="usage-title">
      <div className="section-head">
        <div>
          <h2 className="section-title" id="usage-title">
            用量归属
          </h2>
          <p className="section-desc">
            每条网关用量按 来源（调用方 / 功能）× 账号归属（个人 / 公司）汇总，并可导出月度用量证明。
          </p>
        </div>
        <div className="section-actions usage-actions">
          <select
            className="input usage-month-select"
            aria-label="用量月份"
            value={month}
            onChange={(event) => setMonth(event.target.value)}
          >
            {months.map((item) => (
              <option key={item.value} value={item.value}>
                {item.label}
              </option>
            ))}
          </select>
          <a className="btn" href={`/api/usage/export?month=${encodeURIComponent(month)}&format=csv`} download>
            导出 CSV
          </a>
          <a className="btn" href={`/api/usage/export?month=${encodeURIComponent(month)}&format=md`} download>
            导出 Markdown
          </a>
        </div>
      </div>
      <div className="usage-panel">
        {reportQuery.isError && (
          <div className="notice" role="alert">
            {`加载用量归属失败：${reportQuery.error instanceof Error ? reportQuery.error.message : String(reportQuery.error)}`}
            <button type="button" className="btn small" onClick={() => void reportQuery.refetch()}>
              {reportQuery.isFetching ? "…" : "重试"}
            </button>
          </div>
        )}
        {reportQuery.isLoading && <p className="usage-empty">用量归属读取中…</p>}
        {report && (
          <>
            <div className="usage-account-grid">
              {report.accounts.map((acc) => (
                <div className="usage-account-card" key={acc.account || "unlabeled"}>
                  <p className="usage-account-label">{acc.label}</p>
                  <p className="usage-account-value">{fmtInt(acc.total_tokens)}</p>
                  <p className="usage-account-meta">
                    {`${fmtInt(acc.requests)} 次请求 · 占 ${usagePercent(acc.share)}`}
                  </p>
                </div>
              ))}
            </div>
            <p className="usage-conclusion">{report.conclusion}</p>
            {report.rows.length === 0 ? (
              <p className="usage-empty">本月暂无用量记录</p>
            ) : (
              <>
                <h3 className="usage-subtitle">按功能拆分</h3>
                <table className="usage-table">
                  <thead>
                    <tr>
                      <th>账号</th>
                      <th>来源</th>
                      <th>功能</th>
                      <th className="usage-num">请求数</th>
                      <th className="usage-num">Prompt tokens</th>
                      <th className="usage-num">Completion tokens</th>
                      <th className="usage-num">Total tokens</th>
                    </tr>
                  </thead>
                  <tbody>
                    {featureRows.map((row) => (
                      <tr key={`${row.account}-${row.caller}-${row.feature}`}>
                        <td>{usageAccountLabel(row.account)}</td>
                        <td>{usageCallerLabel(row.caller)}</td>
                        <td>{usageFeatureLabel(row.feature)}</td>
                        <td className="usage-num">{fmtInt(row.requests)}</td>
                        <td className="usage-num">{fmtInt(row.prompt)}</td>
                        <td className="usage-num">{fmtInt(row.completion)}</td>
                        <td className="usage-num">{fmtInt(row.total)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                <h3 className="usage-subtitle">按 账号 × 来源 × 功能 × 厂商 × 模型 明细</h3>
                <table className="usage-table">
                  <thead>
                    <tr>
                      <th>账号</th>
                      <th>来源</th>
                      <th>功能</th>
                      <th>厂商</th>
                      <th>模型</th>
                      <th className="usage-num">请求数</th>
                      <th className="usage-num">Prompt tokens</th>
                      <th className="usage-num">Completion tokens</th>
                      <th className="usage-num">Total tokens</th>
                      <th className="usage-num">缓存命中</th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.rows.map((row) => (
                      <tr key={`${row.account}-${row.caller}-${row.feature}-${row.provider}-${row.model}`}>
                        <td>{usageAccountLabel(row.account)}</td>
                        <td>{usageCallerLabel(row.caller)}</td>
                        <td>{usageFeatureLabel(row.feature)}</td>
                        <td>{row.provider || "—"}</td>
                        <td>{row.model || "—"}</td>
                        <td className="usage-num">{fmtInt(row.requests)}</td>
                        <td className="usage-num">{fmtInt(row.prompt_tokens)}</td>
                        <td className="usage-num">{fmtInt(row.completion_tokens)}</td>
                        <td className="usage-num">{fmtInt(row.total_tokens)}</td>
                        <td className="usage-num">{fmtInt(row.cached_tokens)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </>
            )}
          </>
        )}
      </div>
    </section>
  );
}

export function ModelsPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const live = useLiveStatus();
  const [modalProvider, setModalProvider] = useState<Provider | null | undefined>(undefined);
  const [defaultModelDraft, setDefaultModelDraft] = useState("");
  const [savingDefault, setSavingDefault] = useState(false);
  const [savingRoute, setSavingRoute] = useState(false);
  const [pendingProvider, setPendingProvider] = useState<string | null>(null);
  const [pendingModel, setPendingModel] = useState<string | null>(null);

  const providersQuery = useQuery({
    queryKey: ["providers"],
    queryFn: () => api<ProviderData>("/api/providers"),
    retry: false,
    refetchOnWindowFocus: false,
  });
  const data = providersQuery.data;
  const providers = useMemo(() => data?.providers ?? [], [data]);
  const targetModelOptions = useMemo(() => {
    const options: string[] = [];
    const seen = new Set<string>();
    const add = (value: string) => {
      if (!value || seen.has(value)) return;
      seen.add(value);
      options.push(value);
    };
    for (const provider of providers) {
      if (provider.disabled) continue;
      const disabledModels = new Set(provider.disabled_models ?? []);
      for (const model of provider.models) {
        if (disabledModels.has(model)) continue;
        add(`${provider.name}/${model}`);
      }
    }
    add((data?.default_model ?? "").trim());
    return options;
  }, [providers, data?.default_model]);

  useEffect(() => {
    if (data && typeof data.default_model === "string") {
      setDefaultModelDraft(data.default_model);
    }
  }, [data?.default_model]);

  const applyData = useCallback(
    (next: ProviderData) => {
      queryClient.setQueryData(["providers"], next);
    },
    [queryClient],
  );

  const openCreate = useCallback(() => setModalProvider(null), []);
  const openEdit = useCallback((provider: Provider) => setModalProvider(provider), []);
  const closeModal = useCallback(() => setModalProvider(undefined), []);

  const onSaved = useCallback(
    (next: ProviderData, savedName: string, created: boolean) => {
      applyData(next);
      queryClient.removeQueries({ queryKey: ["usage", savedName] });
      toast(created ? `已添加厂商 ${savedName}` : `已更新厂商 ${savedName}`, "ok");
      setModalProvider(undefined);
    },
    [applyData, queryClient, toast],
  );

  const onModalError = useCallback(
    (message: string) => toast(message, "error"),
    [toast],
  );

  const saveDefaultModel = async (rawValue: string) => {
    if (savingDefault) return;
    const value = rawValue.trim();
    const previous = data?.default_model ?? "";
    setDefaultModelDraft(value);
    setSavingDefault(true);
    try {
      const next = await api<ProviderData>("/api/default-model", {
        method: "PUT",
        ...jsonBody({ default_model: value }),
      });
      applyData(next);
      setDefaultModelDraft(next.default_model ?? value);
      toast("虚拟模型目标已保存", "ok");
    } catch (err) {
      setDefaultModelDraft(previous);
      toast(err instanceof Error ? err.message : String(err), "error");
    } finally {
      setSavingDefault(false);
    }
  };

  const toggleAutoRoute = async (next: boolean) => {
    if (savingRoute) return;
    setSavingRoute(true);
    try {
      const updated = await api<ProviderData>("/api/auto-route", {
        method: "PUT",
        ...jsonBody({ auto_route: next }),
      });
      applyData(updated);
      toast(next ? "已开启智能路由" : "已关闭智能路由", "ok");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), "error");
    } finally {
      setSavingRoute(false);
    }
  };

  const toggleProvider = async (provider: Provider) => {
    const nextDisabled = !provider.disabled;
    setPendingProvider(provider.name);
    try {
      const updated = await api<ProviderData>(
        `/api/providers/${encodeURIComponent(provider.name)}/status`,
        { method: "PUT", ...jsonBody({ disabled: nextDisabled }) },
      );
      applyData(updated);
      toast(
        nextDisabled
          ? `已禁用厂商 ${provider.name} 及其全部模型`
          : `已启用厂商 ${provider.name}`,
        "ok",
      );
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), "error");
    } finally {
      setPendingProvider(null);
    }
  };

  const toggleProviderModel = async (provider: Provider, model: string) => {
    const disabledModels = provider.disabled_models || [];
    const nextDisabled = !disabledModels.includes(model);
    setPendingModel(`${provider.name}\u0000${model}`);
    try {
      const updated = await api<ProviderData>(
        `/api/providers/${encodeURIComponent(provider.name)}/model-status`,
        { method: "PUT", ...jsonBody({ model, disabled: nextDisabled }) },
      );
      applyData(updated);
      toast(nextDisabled ? `已禁用模型 ${model}` : `已启用模型 ${model}`, "ok");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), "error");
    } finally {
      setPendingModel(null);
    }
  };

  const deleteProvider = async (provider: Provider) => {
    if (
      !window.confirm(
        `删除厂商 "${provider.name}"？\n删除后使用该厂商的模型将无法转发。`,
      )
    ) {
      return;
    }
    try {
      const updated = await api<ProviderData>(
        `/api/providers/${encodeURIComponent(provider.name)}`,
        { method: "DELETE" },
      );
      applyData(updated);
      queryClient.removeQueries({ queryKey: ["usage", provider.name] });
      toast(`已删除厂商 ${provider.name}`, "ok");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), "error");
    }
  };

  const gateway = data?.gateway;

  return (
    <section id="page-settings" className="page" aria-labelledby="settings-title">
      <PageHeader
        title="模型"
        titleId="settings-title"
        desc="配置虚拟模型映射、智能路由与上游厂商。"
        right={<>{live.sub}</>}
      />

      {providersQuery.isError && (
        <div id="providersError" className="notice" role="alert">
          {`加载厂商配置失败：${providersQuery.error instanceof Error ? providersQuery.error.message : String(providersQuery.error)}`}
          <button
            className="btn small"
            type="button"
            onClick={() => void providersQuery.refetch()}
          >
            重试
          </button>
        </div>
      )}

      <div id="tab-providers" className="settings-panel" role="region" aria-label="模型设置">
        <section className="section" aria-labelledby="routing-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="routing-title">
                虚拟模型映射
              </h2>
              <p className="section-desc">
                客户端固定使用 <code>silphium</code>，可转发到指定目标或启用智能路由。
              </p>
            </div>
          </div>
          <div className="routing-grid">
            <div className="field">
              <label htmlFor="default-model">目标模型</label>
              <select
                id="default-model"
                className="input mono"
                value={defaultModelDraft}
                disabled={!data || savingDefault}
                aria-busy={savingDefault}
                onChange={(event) => void saveDefaultModel(event.target.value)}
              >
                <option value="" disabled>
                  {targetModelOptions.length ? "请选择目标模型" : "暂无可用模型"}
                </option>
                {targetModelOptions.map((value) => (
                  <option key={value} value={value}>
                    {value}
                  </option>
                ))}
              </select>
            </div>
            <label className="auto-route-row" htmlFor="auto-route">
              <input
                type="checkbox"
                id="auto-route"
                checked={Boolean(data?.auto_route)}
                disabled={!data || savingRoute}
                onChange={(event) => void toggleAutoRoute(event.target.checked)}
              />
              <span>
                <span className="route-title">智能路由</span>
                <span className="hint">
                  仅对模型 <code>silphium</code> 生效；优先保持 Coding Plan。
                </span>
              </span>
            </label>
          </div>
          <details className="routing-help">
            <summary>路由规则</summary>
            <p>
              未开启智能路由时，请求转发到目标模型。开启后按意图、可用性、延迟与计价类型自动选择：
              <code>coding_plan</code> 稳定可用时不会切换到后付费，只有其完全不可用时才使用{" "}
              <code>postpaid</code>（Token Plan 与按量计费均属后付费），且不会回退到目标模型。显式模型名与{" "}
              <code>厂商/模型</code> 始终按原规则转发。
            </p>
          </details>
        </section>

        <section className="section" aria-labelledby="providers-title">
          <div className="section-head">
            <div>
              <h2 className="section-title" id="providers-title">
                厂商与后端
              </h2>
              <p className="section-desc">
                管理显式转发的上游后端；API Key 只保存在本机配置文件中，不会在页面回显。
              </p>
            </div>
            <div className="section-actions">
              <span className="summary-count">{providers.length} 个厂商</span>
              <button className="btn primary add-provider-btn" type="button" onClick={openCreate}>
                + 添加厂商
              </button>
            </div>
          </div>
          <div
            className="table-region"
            id="providers-table-region"
            role="region"
            aria-label="厂商配置表"
            tabIndex={0}
            hidden={!providers.length}
          >
            <table className="data-table providers-table">
              <thead>
                <tr>
                  <th scope="col">厂商 / 地址</th>
                  <th scope="col">状态</th>
                  <th scope="col" className="col-optional">
                    接入
                  </th>
                  <th scope="col">模型</th>
                  <th scope="col">计价</th>
                  <th scope="col">Key</th>
                  <th scope="col" className="actions-col">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody id="providers">
                {providers.map((p) => {
                  const disabledModels = p.disabled_models || [];
                  const modelVendors = p.model_vendors || {};
                  const modelMeta = p.model_meta || {};
                  const providerDisabled = Boolean(p.disabled);
                  const providerKey = pendingProvider === p.name;
                  const toggleLabel = `${providerDisabled ? "启用厂商 " : "禁用厂商 "}${p.name}`;
                  const toggleTitle = providerDisabled ? "启用厂商" : "禁用厂商及其全部模型";
                  const typeLabel = p.api_type === "anthropic" ? "Anthropic" : "OpenAI 兼容";
                  const vendorBadge =
                    p.vendor && p.vendor !== "auto" ? (
                      <span className="badge">{vendorLabel(p.vendor)}</span>
                    ) : (
                      <span className="badge">自动识别厂商</span>
                    );
                  const hasUsagePlan = p.token_plan || p.coding_plan;
                  const consoleURL =
                    p.console_url ||
                    (p.coding_plan ? BAILIAN_CODING_PLAN_CONSOLE_URL : BAILIAN_CONSOLE_URL);
                  const pricing =
                    p.billing || hasUsagePlan ? (
                      <div className="badges">
                        {p.token_plan && <span className="badge good">百炼 Token Plan</span>}
                        {p.coding_plan && <span className="badge good">百炼 Coding Plan</span>}
                        {p.billing && <span className="badge">{billingLabel(p.billing)}</span>}
                      </div>
                    ) : (
                      <span className="muted">—</span>
                    );
                  let modelsCell: ReactNode;
                  if (p.models.length) {
                    modelsCell = (
                      <div className="chips">
                        {p.models.map((model) => {
                          const individualDisabled = disabledModels.includes(model);
                          const effectiveDisabled = providerDisabled || individualDisabled;
                          const override =
                            modelVendors[model] && modelVendors[model] !== (p.vendor || "auto");
                          const summary = metaSummary(modelMeta[model]);
                          const suffix: string[] = [];
                          if (override) suffix.push(vendorLabel(modelVendors[model] ?? ""));
                          if (summary) suffix.push(summary);
                          const label = `${effectiveDisabled ? "启用模型 " : "禁用模型 "}${model}`;
                          const title = providerDisabled
                            ? "厂商已禁用，启用厂商后可单独控制模型"
                            : effectiveDisabled
                              ? "启用模型"
                              : "禁用模型";
                          const modelKey = `${p.name}\u0000${model}`;
                          return (
                            <span
                              className={`chip mono${effectiveDisabled ? " is-disabled" : ""}`}
                              key={model}
                            >
                              <button
                                className="switch small"
                                type="button"
                                role="switch"
                                aria-checked={!effectiveDisabled}
                                aria-label={label}
                                title={title}
                                disabled={providerDisabled || pendingModel === modelKey}
                                onClick={() => void toggleProviderModel(p, model)}
                              />
                              <span>{model}</span>
                              {suffix.length > 0 && (
                                <span className="muted"> · {suffix.join(" · ")}</span>
                              )}
                            </span>
                          );
                        })}
                      </div>
                    );
                  } else {
                    modelsCell = (
                      <span className="muted small">
                        {providers.length === 1
                          ? "接受任意模型（唯一厂商）"
                          : `仅支持 ${p.name}/模型 显式路由`}
                      </span>
                    );
                  }
                  return (
                    <Fragment key={p.name}>
                      <tr
                        className={`provider-row${providerDisabled ? " is-disabled" : ""}${hasUsagePlan ? " has-usage" : ""}`}
                      >
                        <td>
                          <div className="provider-name mono">
                            {p.name}
                            {providerDisabled && <span className="badge warn">已禁用</span>}
                          </div>
                          <div className="provider-url mono" title={p.base_url}>
                            {p.base_url}
                          </div>
                        </td>
                        <td>
                          <button
                            className="switch"
                            type="button"
                            role="switch"
                            aria-checked={!providerDisabled}
                            aria-label={toggleLabel}
                            title={toggleTitle}
                            disabled={providerKey}
                            onClick={() => void toggleProvider(p)}
                          />
                        </td>
                        <td className="col-optional">
                          <div className="badges">
                            <span className="badge">{typeLabel}</span>
                            {vendorBadge}
                          </div>
                        </td>
                        <td className="cell-models">{modelsCell}</td>
                        <td>{pricing}</td>
                        <td>
                          {p.has_api_key ? (
                            <span className="badge good">Key 已设置</span>
                          ) : (
                            <span className="badge warn">未设置 Key</span>
                          )}
                        </td>
                        <td className="actions-col">
                          <div className="card-actions">
                            <button
                              className="btn small"
                              type="button"
                              onClick={() => openEdit(p)}
                            >
                              编辑
                            </button>
                            {hasUsagePlan && (
                              <a
                                className="btn small"
                                href={consoleURL}
                                target="_blank"
                                rel="noopener noreferrer"
                              >
                                百炼后台 ↗
                              </a>
                            )}
                            <button
                              className="btn small danger"
                              type="button"
                              onClick={() => void deleteProvider(p)}
                            >
                              删除
                            </button>
                          </div>
                        </td>
                      </tr>
                      {hasUsagePlan && (
                        <tr className="usage-row">
                          <td colSpan={7}>
                            <UsageDivider provider={p} />
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
          {!providersQuery.isLoading && !providers.length && (
            <div id="empty-providers" className="empty-state">
              <div className="empty-icon" aria-hidden="true">
                +
              </div>
              <h3>还没有配置厂商</h3>
              <p>
                添加一个模型后端后，Gateway 就会按显式规则把请求转发过去。API Key
                只保存在本机配置文件中。
              </p>
              <button className="btn primary add-provider-btn" type="button" onClick={openCreate}>
                + 添加第一个厂商
              </button>
            </div>
          )}
        </section>

        <UsageAttributionSection />

        <section className="section" aria-labelledby="advanced-title">
          <details className="advanced" id="advanced-settings">
            <summary>
              <span className="summary-left">
                <span className="summary-title" id="advanced-title">
                  网关通用 / 高级设置
                </span>
                <span className="summary-count">只读</span>
              </span>
            </summary>
            <div className="collapsible-body">
              <dl className="kv-grid" aria-label="网关通用设置">
                <dt>请求压缩</dt>
                <dd id="gs-compress">
                  {!gateway
                    ? "—"
                    : gateway.compress
                      ? `开启 · 最小 ${fmtInt(gateway.compress_min)} 字节 · 保留 ${fmtInt(gateway.compress_keep)} 条`
                      : "关闭"}
                </dd>
                <dt>访问鉴权</dt>
                <dd id="gs-auth">
                  {!gateway
                    ? "—"
                    : (gateway.auth === "device"
                        ? "device_code（远程请求需要访问令牌）"
                        : "未指定模式（旧版兼容）") +
                      (gateway.token_set ? " · 已配置共享 Token" : "")}
                </dd>
                <dt>日志文件</dt>
                <dd id="gs-log">{gateway?.log_file || "默认"}</dd>
                <dt>当前地址</dt>
                <dd id="gs-host">{`${location.host} · /ui`}</dd>
              </dl>
              <p className="settings-note">
                以上配置来自本机 <code>~/.silphium/config.toml</code>，修改后需重启
                Gateway 生效。访问令牌不会在此处显示。
              </p>
            </div>
          </details>
        </section>
      </div>

      {modalProvider !== undefined && (
        <ProviderModal
          provider={modalProvider}
          gatewayUsageSecretRef={data?.gateway?.bailian_usage_secret_ref ?? ""}
          onClose={closeModal}
          onSaved={onSaved}
          onError={onModalError}
        />
      )}
    </section>
  );
}
