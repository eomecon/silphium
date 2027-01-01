import { api } from "../api";

export type InstallState = "idle" | "running" | "succeeded" | "failed";
export type LoginState =
  | "idle"
  | "starting"
  | "waiting"
  | "authorized"
  | "failed"
  | "cancelled"
  | "timeout";

export interface IntegrationAccount {
  name: string;
  corp: string;
  open_dingtalk_id: string;
  user_id: string;
}

export interface InstallJob {
  state: InstallState;
  message?: string;
  output?: string;
  started_at?: string;
  finished_at?: string;
}

export interface LoginJob {
  state: LoginState;
  url?: string;
  code?: string;
  message?: string;
  started_at?: string;
  finished_at?: string;
}

export interface Integration {
  id: string;
  name: string;
  description: string;
  installed: boolean;
  dws_path?: string;
  version?: string;
  npm_path?: string;
  logged_in: boolean;
  account: IntegrationAccount;
  auth_message?: string;
  reauth_required?: boolean;
  install: InstallJob;
  login: LoginJob;
  checked_at: string;
}

export interface IntegrationsResponse {
  items: Integration[];
}

export interface IntegrationResponse {
  item: Integration;
}

export const DINGTALK_ID = "dingtalk";

export function listIntegrations(): Promise<IntegrationsResponse> {
  return api<IntegrationsResponse>("/api/integrations");
}

export function startInstall(id: string): Promise<IntegrationResponse> {
  return api<IntegrationResponse>(`/api/integrations/${encodeURIComponent(id)}/install`, {
    method: "POST",
  });
}

export function startLogin(id: string): Promise<IntegrationResponse> {
  return api<IntegrationResponse>(`/api/integrations/${encodeURIComponent(id)}/login`, {
    method: "POST",
  });
}

export function cancelLogin(id: string): Promise<IntegrationResponse> {
  return api<IntegrationResponse>(`/api/integrations/${encodeURIComponent(id)}/login/cancel`, {
    method: "POST",
  });
}

export function logoutIntegration(id: string): Promise<IntegrationResponse> {
  return api<IntegrationResponse>(`/api/integrations/${encodeURIComponent(id)}/logout`, {
    method: "POST",
  });
}
