import { useEffect, useRef } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  cancelLogin,
  DINGTALK_ID,
  listIntegrations,
  startInstall,
  startLogin,
  type Integration,
  type IntegrationsResponse,
} from "../api/integrations";
import { useDocumentVisible, useToast } from "../components/Toasts";

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function applyItem(old: IntegrationsResponse | undefined, item: Integration): IntegrationsResponse {
  const items = old?.items ?? [];
  if (items.some((it) => it.id === item.id)) {
    return { items: items.map((it) => (it.id === item.id ? item : it)) };
  }
  return { items: [...items, item] };
}

function accountText(item: Integration): string {
  const parts = [item.account.name, item.account.corp].filter((part) => part.trim() !== "");
  return parts.length > 0 ? parts.join(" · ") : "已登录";
}

function loginActive(item: Integration): boolean {
  return item.login.state === "starting" || item.login.state === "waiting";
}

function runningJob(item: Integration | undefined): boolean {
  if (!item) return false;
  return item.install.state === "running" || loginActive(item);
}

export function IntegrationsPage() {
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const visible = useDocumentVisible();
  const prevRef = useRef<{ install: string; login: string }>({ install: "idle", login: "idle" });

  const query = useQuery({
    queryKey: ["integrations"],
    queryFn: listIntegrations,
    refetchInterval: (q) => {
      if (!visible) return false;
      return runningJob(q.state.data?.items[0]) ? 2000 : 10000;
    },
    refetchOnWindowFocus: false,
    retry: false,
  });

  const item = query.data?.items[0];

  useEffect(() => {
    const current = query.data?.items[0];
    if (!current) return;
    const prev = prevRef.current;
    if (prev.install === "running" && current.install.state === "succeeded") {
      toast("dws 下载完成", "ok");
    }
    if (prev.install === "running" && current.install.state === "failed") {
      toast(`下载失败：${current.install.message || "未知原因"}`, "error");
    }
    if (
      (prev.login === "starting" || prev.login === "waiting") &&
      current.login.state === "authorized"
    ) {
      toast("钉钉已登录", "ok");
    }
    prevRef.current = { install: current.install.state, login: current.login.state };
  }, [query.data, toast]);

  const installMutation = useMutation({
    mutationFn: () => startInstall(DINGTALK_ID),
    onSuccess: (res) => {
      queryClient.setQueryData<IntegrationsResponse>(["integrations"], (old) => applyItem(old, res.item));
    },
    onError: (err) => toast(`发起下载失败：${errorText(err)}`, "error"),
  });

  const loginMutation = useMutation({
    mutationFn: () => startLogin(DINGTALK_ID),
    onSuccess: (res) => {
      queryClient.setQueryData<IntegrationsResponse>(["integrations"], (old) => applyItem(old, res.item));
    },
    onError: (err) => toast(`发起登录失败：${errorText(err)}`, "error"),
  });

  const cancelMutation = useMutation({
    mutationFn: () => cancelLogin(DINGTALK_ID),
    onSuccess: (res) => {
      queryClient.setQueryData<IntegrationsResponse>(["integrations"], (old) => applyItem(old, res.item));
      toast("已取消登录", "ok");
    },
    onError: (err) => toast(`取消登录失败：${errorText(err)}`, "error"),
  });

  const loadError = query.isError ? errorText(query.error) : "";
  const serviceDisabled = loadError.includes("平台集成服务未启用");
  const items = query.data?.items ?? [];

  return (
    <section className="page integrations-page" aria-labelledby="integrations-title">
      <header className="page-head">
        <div>
          <div className="eyebrow">设置</div>
          <h1 id="integrations-title">平台集成</h1>
          <p className="page-desc">
            把 silphium 接到你在用的平台。第一个是钉钉：装好 dws 并登录后，事件收件箱就能收到钉钉消息。
          </p>
        </div>
      </header>

      <div className="integrations-body">
        {serviceDisabled && (
          <div className="notice" role="status">
            平台集成服务未启用（gateway 未挂载集成服务）
          </div>
        )}
        {loadError && !serviceDisabled && (
          <div className="notice" role="alert">
            加载平台集成失败：{loadError}
          </div>
        )}

        {!query.isLoading && !loadError && query.data && items.length === 0 && (
          <div className="empty-state">
            <h3>还没有平台集成</h3>
            <p>平台集成会出现在这里。</p>
          </div>
        )}

        {item && (
          <article className="integration-card" aria-labelledby="integration-dingtalk-title">
            <div className="integration-head">
              <div className="integration-head-text">
                <h2 id="integration-dingtalk-title" className="integration-name">
                  {item.name}
                </h2>
                <p className="integration-desc">{item.description}</p>
              </div>
              <div className="integration-badges" role="group" aria-label="集成状态">
                <span className={"badge" + (item.installed ? " good" : "")}>
                  {item.installed ? "已下载" : "未下载"}
                </span>
                <span className={"badge" + (item.logged_in ? " good" : "")}>
                  {item.logged_in ? "已登录" : "未登录"}
                </span>
                {item.install.state === "running" && <span className="badge warn">下载中</span>}
                {loginActive(item) && <span className="badge warn">等待授权</span>}
              </div>
            </div>

            {item.installed && (
              <dl className="integration-info" aria-label="集成信息">
                <dt>dws 版本</dt>
                <dd className="integration-mono">{item.version || "—"}</dd>
                <dt>dws 路径</dt>
                <dd className="integration-mono">{item.dws_path || "—"}</dd>
                <dt>登录账号</dt>
                <dd>{item.logged_in ? accountText(item) : "未登录"}</dd>
              </dl>
            )}

            <div className="integration-actions">
              {!item.installed && (
                <div className="integration-action-block">
                  {item.install.state === "running" ? (
                    <>
                      <p className="integration-status" role="status">
                        正在下载 dws，可能需要一两分钟…
                      </p>
                      <pre className="integration-log" aria-label="安装输出">
                        {item.install.output || "等待输出…"}
                      </pre>
                    </>
                  ) : (
                    <>
                      <p className="integration-hint">
                        需要先下载 dws（钉钉命令行工具，约 150 MB，通过 npm 安装到本机）。
                      </p>
                      {item.install.state === "failed" && (
                        <>
                          <div className="notice integration-error" role="alert">
                            下载失败：{item.install.message || "未知原因"}
                          </div>
                          {item.install.output && (
                            <pre className="integration-log" aria-label="安装输出">
                              {item.install.output}
                            </pre>
                          )}
                        </>
                      )}
                      <div className="integration-buttons">
                        <button
                          type="button"
                          className="btn primary"
                          onClick={() => installMutation.mutate()}
                          disabled={installMutation.isPending}
                        >
                          {item.install.state === "failed" ? "重试下载" : "下载 dws"}
                        </button>
                      </div>
                    </>
                  )}
                </div>
              )}

              {item.installed && !item.logged_in && (
                <div className="integration-action-block">
                  {loginActive(item) ? (
                    <>
                      {item.login.url ? (
                        <>
                          <p className="integration-status" role="status">
                            等待钉钉授权…
                          </p>
                          <div className="integration-buttons">
                            <a
                              className="btn primary integration-link"
                              href={item.login.url}
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              打开钉钉授权页
                            </a>
                            {item.login.code && (
                              <span className="integration-code-wrap">
                                授权码 <code className="integration-code">{item.login.code}</code>
                              </span>
                            )}
                            <button
                              type="button"
                              className="btn ghost"
                              onClick={() => cancelMutation.mutate()}
                              disabled={cancelMutation.isPending}
                            >
                              取消登录
                            </button>
                          </div>
                        </>
                      ) : (
                        <>
                          <p className="integration-status" role="status">
                            正在生成授权链接…
                          </p>
                          <div className="integration-buttons">
                            <button
                              type="button"
                              className="btn ghost"
                              onClick={() => cancelMutation.mutate()}
                              disabled={cancelMutation.isPending}
                            >
                              取消登录
                            </button>
                          </div>
                        </>
                      )}
                      <p className="integration-hint">
                        在钉钉里确认授权后，本页会自动变为「已登录」；授权链接 5 分钟内有效。
                      </p>
                    </>
                  ) : (
                    <>
                      <p className="integration-hint">
                        dws 已就绪。点击登录后，在打开的钉钉授权页确认，完成后本页自动更新。
                      </p>
                      {item.login.state === "failed" && (
                        <div className="notice integration-error" role="alert">
                          登录失败：{item.login.message || "未知原因"}
                        </div>
                      )}
                      {item.login.state === "timeout" && (
                        <div className="notice integration-note" role="status">
                          授权链接已过期，请重新发起登录
                        </div>
                      )}
                      {item.login.state === "cancelled" && (
                        <div className="notice integration-note" role="status">
                          已取消登录
                        </div>
                      )}
                      <div className="integration-buttons">
                        <button
                          type="button"
                          className="btn primary"
                          onClick={() => loginMutation.mutate()}
                          disabled={loginMutation.isPending}
                        >
                          {item.login.state === "timeout" ? "重新登录" : "登录钉钉"}
                        </button>
                      </div>
                    </>
                  )}
                </div>
              )}

              {item.installed && item.logged_in && (
                <div className="integration-action-block">
                  <p className="integration-status">事件收件箱已经可以使用。</p>
                  <div className="integration-buttons">
                    <Link to="/events" className="btn primary integration-link">
                      打开事件收件箱
                    </Link>
                  </div>
                </div>
              )}
            </div>
          </article>
        )}

        <p className="integrations-more">其他平台集成会在后续版本加入。</p>
      </div>
    </section>
  );
}
