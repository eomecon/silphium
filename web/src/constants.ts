import type { ModelMetadata, Provider, UsageWindow } from "./types";

export const BAILIAN_TOKEN_PLAN_URL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1";
export const BAILIAN_CONSOLE_URL =
  "https://bailian.console.aliyun.com/cn-beijing/subscription/token-plan/personal";
export const BAILIAN_CODING_PLAN_URL = "https://coding.dashscope.aliyuncs.com/v1";
export const BAILIAN_CODING_PLAN_CONSOLE_URL =
  "https://bailian.console.aliyun.com/cn-beijing/subscription/coding-plan";

export const VENDORS = [
  { value: "auto", label: "自动识别" },
  { value: "bailian", label: "阿里云百炼" },
  { value: "deepseek", label: "DeepSeek" },
  { value: "volcengine", label: "火山引擎" },
  { value: "minimax", label: "MiniMax" },
  { value: "moonshot", label: "Moonshot / Kimi" },
  { value: "gemini", label: "Google Gemini" },
  { value: "zhipu", label: "智谱 GLM" },
  { value: "openai", label: "OpenAI" },
  { value: "anthropic", label: "Anthropic" },
  { value: "generic", label: "其他 / 通用" },
];

export const BILLINGS = [
  { value: "", label: "未标记" },
  { value: "coding_plan", label: "Coding Plan" },
  { value: "postpaid", label: "后付费（Token Plan / 按量）" },
];

export const CAPABILITIES = [
  { value: "chat", label: "通用对话" },
  { value: "code", label: "代码" },
  { value: "reasoning", label: "推理" },
  { value: "long_context", label: "长上下文" },
  { value: "vision", label: "视觉" },
  { value: "tools", label: "工具调用" },
];

export function normalizeBilling(value: string | undefined): string {
  const normalized = String(value || "").trim().toLowerCase().replace(/-/g, "_");
  if (normalized === "coding_plan" || normalized === "token_plan" || normalized === "postpaid" || normalized === "payg") {
    if (normalized === "token_plan" || normalized === "payg") return "postpaid";
    return normalized;
  }
  return "";
}

export function billingLabel(value: string | undefined): string {
  const normalized = normalizeBilling(value);
  const found = BILLINGS.find((item) => item.value === normalized);
  return found && normalized ? found.label : value || "";
}

export function capabilityLabel(value: string): string {
  return CAPABILITIES.find((item) => item.value === value)?.label ?? value;
}

export function formatContextWindow(value: number | undefined): string {
  const n = Number(value) || 0;
  if (!n) return "";
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(n % 1_000_000 === 0 ? 0 : 1) + "M";
  if (n >= 1000) return (n / 1000).toFixed(n % 1000 === 0 ? 0 : 1) + "k";
  return String(n);
}

export function metaSummary(meta: ModelMetadata | undefined): string {
  if (!meta) return "";
  const parts: string[] = [];
  if (meta.billing) parts.push(billingLabel(meta.billing));
  if (Array.isArray(meta.capabilities) && meta.capabilities.length) {
    parts.push(meta.capabilities.map(capabilityLabel).join("/"));
  }
  if (meta.context_window) parts.push(formatContextWindow(meta.context_window) + " ctx");
  if (meta.quality) parts.push("Q" + meta.quality);
  if (meta.cost) parts.push("C" + meta.cost);
  if (meta.priority) parts.push("P" + meta.priority);
  return parts.join(" · ");
}

export function vendorLabel(value: string | undefined): string {
  const found = VENDORS.find((item) => item.value === value);
  return found ? found.label : value || "自动识别";
}

export function fmtInt(value: number | undefined): string {
  return new Intl.NumberFormat("en-US").format(Number(value) || 0);
}

export function fmtBytes(value: number | undefined): string {
  const n = Number(value) || 0;
  const sign = n < 0 ? "-" : "";
  const abs = Math.abs(n);
  if (abs < 1024) return sign + abs + " B";
  if (abs < 1024 * 1024) return sign + (abs / 1024).toFixed(1) + " KB";
  if (abs < 1024 * 1024 * 1024) return sign + (abs / 1024 / 1024).toFixed(2) + " MB";
  return sign + (abs / 1024 / 1024 / 1024).toFixed(2) + " GB";
}

export function fmtTime(value: number | string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleTimeString("zh-CN", { hour12: false });
}

export function fmtDateTime(value: number | string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function pct(input: number | undefined, output: number | undefined): string {
  const inBytes = Number(input) || 0;
  const outBytes = Number(output) || 0;
  if (inBytes <= 0) return "0.0%";
  const saved = Math.max(0, inBytes - outBytes);
  return ((saved / inBytes) * 100).toFixed(1) + "%";
}

export function isBailianTokenPlanKey(key: string): boolean {
  return key.trim().startsWith("sk-sp-");
}

export function isBailianCodingPlanURL(baseURL: string): boolean {
  const raw = baseURL.trim();
  if (!raw) return false;
  try {
    return new URL(raw).hostname.toLowerCase() === "coding.dashscope.aliyuncs.com";
  } catch {
    return false;
  }
}

export function isBailianTokenPlanURL(baseURL: string): boolean {
  try {
    const host = new URL(baseURL.trim()).hostname.toLowerCase();
    return host === "token-plan.cn-beijing.maas.aliyuncs.com" || /^token-plan\.[a-z0-9-]+\.maas\.aliyuncs\.com$/.test(host);
  } catch {
    return false;
  }
}

export function usageWindowLabel(window: UsageWindow): string {
  const unitNames: Record<string, string> = { Hour: "小时", Day: "天", Week: "周", Month: "个月" };
  const unit = unitNames[window.unit] || window.unit || "";
  if (window.count === 1) {
    if (window.unit === "Hour") return "每小时";
    if (window.unit === "Day") return "每天";
    if (window.unit === "Week") return "每周";
    if (window.unit === "Month") return "每月";
  }
  if (window.unit === "Hour") return window.count + " 小时";
  return window.count + " " + unit;
}

export function cacheRateInfo(stats: { prompt_tokens?: number; cached_tokens?: number; cache_hit_rate?: number } | undefined) {
  const prompt = Number(stats?.prompt_tokens) || 0;
  const cached = Number(stats?.cached_tokens) || 0;
  if (prompt <= 0 || cached <= 0) return { empty: true, pct: 0, text: "—" };
  let rate = Number(stats?.cache_hit_rate);
  if (!Number.isFinite(rate) || rate <= 0) rate = cached / prompt;
  rate = Math.max(0, Math.min(1, rate));
  return { empty: false, pct: rate * 100, text: (rate * 100).toFixed(1) + "%" };
}

export function modelEffectiveDisabled(provider: Provider, model: string): boolean {
  return Boolean(provider.disabled) || (provider.disabled_models || []).includes(model);
}
