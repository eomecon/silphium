export interface ModelMetadata {
  billing?: string;
  capabilities?: string[];
  context_window?: number;
  quality?: number;
  cost?: number;
  priority?: number;
}

export interface Provider {
  name: string;
  base_url: string;
  api_type: string;
  vendor: string;
  model_vendors?: Record<string, string>;
  models: string[];
  disabled: boolean;
  disabled_models?: string[];
  billing?: string;
  usage_secret_ref?: string;
  account?: string;
  default_model?: string;
  model_meta?: Record<string, ModelMetadata>;
  has_api_key: boolean;
  token_plan: boolean;
  coding_plan: boolean;
  console_url?: string;
}

export interface GatewaySettings {
  compress: boolean;
  compress_min: number;
  compress_keep: number;
  auth: string;
  token_set: boolean;
  log_file: string;
  bailian_usage_secret_ref?: string;
}

export interface ProviderData {
  default_model: string;
  auto_route: boolean;
  gateway: GatewaySettings;
  providers: Provider[];
}

export interface ProviderPayload {
  name: string;
  base_url: string;
  api_key?: string;
  api_type: string;
  vendor: string;
  model_vendors: Record<string, string>;
  models: string[];
  disabled: boolean;
  disabled_models: string[];
  billing: string;
  usage_secret_ref: string;
  account?: string;
  model_meta: Record<string, ModelMetadata>;
}

export interface ProviderModelsResponse {
  models: string[];
}

export interface UsageWindow {
  key?: string;
  count: number;
  unit: string;
  used_percent?: number | null;
  reset_at?: number;
}

export interface ProviderUsage {
  provider: string;
  has_quota_data: boolean;
  windows: UsageWindow[];
  checked_at: number;
}

export interface EndpointStats {
  requests: number;
  compressed: number;
  bytes_in: number;
  bytes_out: number;
}

export interface TokenStats {
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  cached_tokens: number;
  cache_write_tokens: number;
  cache_hit_rate: number;
}

export interface RecentRequest {
  seq: number;
  time: string;
  endpoint: string;
  status: number;
  in_bytes: number;
  out_bytes: number;
  resp_bytes: number;
  compressed: boolean;
  latency_ms: number;
  error?: string;
}

export interface StatsSnapshot {
  uptime: string;
  requests: number;
  compressed: number;
  errors: number;
  upstream_errors: number;
  bytes_in: number;
  bytes_out: number;
  resp_bytes: number;
  bytes_saved: number;
  save_rate: number;
  avg_latency_ms: number;
  prompt_tokens: number;
  completion_tokens: number;
  cached_tokens: number;
  cache_write_tokens: number;
  cache_hit_rate: number;
  by_endpoint: Record<string, EndpointStats>;
  by_vendor_model: Record<string, TokenStats>;
  recent: RecentRequest[];
}

export interface DeviceApproveResponse {
  title: string;
  message: string;
}


export interface UsageReportRow {
  account: string;
  provider: string;
  vendor: string;
  model: string;
  caller: string;
  feature: string;
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  cache_write_tokens: number;
}

export interface UsageReportTotals {
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cached_tokens: number;
}

export interface UsageAccountSummary {
  account: string;
  label: string;
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  share: number;
}

export interface UsageReport {
  month: string;
  generated_at: string;
  timezone: string;
  totals: UsageReportTotals;
  accounts: UsageAccountSummary[];
  conclusion: string;
  rows: UsageReportRow[];
}
