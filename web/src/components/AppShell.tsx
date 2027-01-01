import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api";
import type { StatsSnapshot } from "../types";
import { LiveStatusProvider, type LiveStatus } from "./LiveStatus";
import { useDocumentVisible } from "./Toasts";
import { Tooltip } from "./Tooltip";

const SIDEBAR_KEY = "silphium.gateway.sidebar";
const THEME_KEY = "silphium.theme";
type Theme = "dark" | "light";

function readTheme(): Theme {
  return document.documentElement.dataset.theme === "light" ? "light" : "dark";
}

function readSidebarExpanded(): boolean {
  try {
    return localStorage.getItem(SIDEBAR_KEY) === "1";
  } catch {
    return false;
  }
}

export function AppShell() {
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const [expanded, setExpanded] = useState(readSidebarExpanded);
  const [theme, setTheme] = useState<Theme>(readTheme);
  const toggleTheme = () => {
    const next: Theme = theme === "dark" ? "light" : "dark";
    setTheme(next);
    document.documentElement.dataset.theme = next;
    try {
      localStorage.setItem(THEME_KEY, next);
    } catch {
      // ignore storage failures
    }
  };
  const visible = useDocumentVisible();
  const scrollPositions = useRef<Record<string, number>>({});
  const previousPath = useRef<string | null>(null);

  const isSettings = pathname.includes("/settings");
  const isIntegrations = pathname.endsWith("/settings/integrations");
  const isObservability = pathname.endsWith("/settings/observability");
  const isDebug = pathname.endsWith("/settings/debug");
  const isChat = pathname === "/ui/chat" || pathname === "/chat";
  const isWork = pathname === "/ui/work" || pathname === "/work";
  const isBots = pathname === "/ui/bots" || pathname === "/bots";
  const isTools = pathname === "/ui/tools" || pathname === "/tools";
  const isKnowledge = pathname === "/ui/knowledge" || pathname === "/knowledge";
  const isAccess = pathname === "/ui/access" || pathname === "/access";
  const isCMDB = pathname === "/ui/cmdb" || pathname === "/cmdb";
  const isProjects = pathname === "/ui/projects" || pathname === "/projects";
  const isEvents = pathname === "/ui/events" || pathname === "/events";

  const statsQuery = useQuery({
    queryKey: ["stats"],
    queryFn: () => api<StatsSnapshot>("/stats"),
    refetchInterval: isObservability && visible ? 2000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_KEY, expanded ? "1" : "0");
    } catch {
      // Storage can be unavailable in hardened browser contexts.
    }
  }, [expanded]);

  useEffect(() => {
    document.title = isEvents
      ? "事件 · Silphium Gateway"
      : isProjects
      ? "项目 · Silphium Gateway"
      : isIntegrations
      ? "集成 · Silphium Gateway"
      : isObservability
      ? "观测 · Silphium Gateway"
      : isDebug
        ? "调试 · Silphium Gateway"
        : isBots
          ? "机器人 · Silphium Gateway"
          : isTools
            ? "工具 · Silphium Gateway"
            : isKnowledge
              ? "知识库 · Silphium Gateway"
              : isAccess
                ? "访问 · Silphium Gateway"
                : isWork
                  ? "任务 · Silphium Gateway"
                  : isChat
                    ? "工作区 · Silphium Gateway"
                    : isSettings
                      ? "模型 · Silphium Gateway"
                      : "Silphium Gateway";
  }, [isEvents, isProjects, isIntegrations, isObservability, isDebug, isBots, isTools, isKnowledge, isAccess, isChat, isWork, isSettings]);

  useEffect(() => {
    const previous = previousPath.current;
    if (previous !== null && previous !== pathname) {
      scrollPositions.current[previous] = window.scrollY;
    }
    previousPath.current = pathname;
    const frame = requestAnimationFrame(() => {
      window.scrollTo(0, isSettings ? scrollPositions.current[pathname] ?? 0 : 0);
      if (previous !== null && previous !== pathname) {
        const target = isSettings
          ? document.getElementById("settings-title") ?? document.getElementById("main")
          : document.getElementById("main");
        target?.focus({ preventScroll: true });
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [pathname, isSettings]);

  const liveStatus = useMemo<LiveStatus>(() => {
    if (statsQuery.isError) {
      const message = statsQuery.error instanceof Error ? statsQuery.error.message : String(statsQuery.error);
      return { online: false, sub: "无法连接 Gateway：" + message };
    }
    if (statsQuery.data) {
      return {
        online: true,
        sub: "运行时间 " + statsQuery.data.uptime + " · " + window.location.host + " · 每 2 秒刷新",
      };
    }
    return { online: null, sub: "连接中…" };
  }, [statsQuery.data, statsQuery.error, statsQuery.isError]);

  const liveClass = liveStatus.online === true ? "ok" : liveStatus.online === false ? "bad" : "";
  const liveText = liveStatus.online === true ? "在线" : liveStatus.online === false ? "不可达" : "Gateway";

  return (
    <LiveStatusProvider value={liveStatus}>
      <div className={"app" + (expanded ? " sidebar-expanded" : "")}>
        <div className="sky" aria-hidden="true">
          <span className="sky-stars s1" />
          <span className="sky-stars s2" />
          <span className="sky-stars s3" />
          <span className="meteor" />
        </div>
        <aside className="sidebar" id="sidebar" aria-label="全局导航">
          <div className="sidebar-head">
            <div className="brand-mark" aria-hidden="true">
              S
            </div>
            <div className="brand-text" aria-hidden="true">
              <div className="brand-name">Silphium</div>
              <div className="brand-sub">Gateway</div>
            </div>
            <Tooltip content={expanded ? "收起侧边栏" : "展开侧边栏"} side="bottom">
              <button
                className="icon-btn side-toggle"
                type="button"
                aria-expanded={expanded}
                aria-controls="sidebar"
                aria-label={expanded ? "收起侧边栏" : "展开侧边栏"}
                onClick={() => setExpanded((value) => !value)}
              >
                <svg viewBox="0 0 16 16" aria-hidden="true">
                  <path d="M6 4l4 4-4 4" />
                </svg>
              </button>
            </Tooltip>
          </div>

          {isSettings && (
            <nav className="sidebar-nav" aria-label="设置菜单">
                          <Tooltip content="集成：钉钉 dws 下载、登录与平台接入" side="right">
  <Link
                  to="/settings/integrations"
                  className="side-nav-item"
                  aria-current={isIntegrations ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M6 2.5v3M10 2.5v3M4.5 5.5h7v2.5a3.5 3.5 0 0 1-7 0zM8 11.5v2" />
                  </svg>
                  <span className="side-nav-label">集成</span>
                </Link>
            </Tooltip>
                          <Tooltip content="模型：虚拟模型映射、智能路由与上游厂商" side="right">
  <Link
                  to="/settings/models"
                  className="side-nav-item"
                  aria-current={pathname.endsWith("/settings/models") ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <rect x="2.5" y="2.5" width="11" height="11" rx="2" />
                    <path d="M5 6h6M5 9h4" />
                  </svg>
                  <span className="side-nav-label">模型</span>
                </Link>
            </Tooltip>
                          <Tooltip content="观测：实时用量与运行指标" side="right">
  <Link
                  to="/settings/observability"
                  className="side-nav-item"
                  aria-current={isObservability ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M2.5 13V3M2.5 13h11M5 10l2.5-3 2 2 3-3.5" />
                  </svg>
                  <span className="side-nav-label">观测</span>
                </Link>
            </Tooltip>
                          <Tooltip content="调试：模型调用原文、用量与缓存命中" side="right">
  <Link
                  to="/settings/debug"
                  className="side-nav-item"
                  aria-current={isDebug ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M3 4.5L6.5 8 3 11.5M8 11.5h5" />
                  </svg>
                  <span className="side-nav-label">调试</span>
                </Link>
            </Tooltip>
            </nav>
          )}

          {!isSettings && (
            <nav className="sidebar-nav" aria-label="主菜单">
                          <Tooltip content="工作区：和 Silphium 对话" side="right">
  <Link
                  to="/chat"
                  className="side-nav-item"
                  aria-current={isChat ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M2 3h12v2H2zM2 7h8v2H2zM2 11h10v2H2z" />
                  </svg>
                  <span className="side-nav-label">工作区</span>
                </Link>
            </Tooltip>
                          <Tooltip content="任务：正在跑的工作与待办" side="right">
  <Link
                  to="/work"
                  className="side-nav-item"
                  aria-current={isWork ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <rect x="2.5" y="2.5" width="11" height="11" rx="2" />
                    <path d="M5 8l2 2 4-4" />
                  </svg>
                  <span className="side-nav-label">任务</span>
                </Link>
            </Tooltip>
                          <Tooltip content="机器人：机器人配置与技能绑定" side="right">
  <Link
                  to="/bots"
                  className="side-nav-item"
                  aria-current={isBots ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <rect x="2.5" y="5" width="11" height="8" rx="2" />
                    <path d="M8 2.5V5M5.5 9h.01M10.5 9h.01M4.5 13l-1 1.2M11.5 13l1 1.2" />
                  </svg>
                  <span className="side-nav-label">机器人</span>
                </Link>
            </Tooltip>
                          <Tooltip content="工具：Agent 可用的 Skill 技能包与 MCP 服务" side="right">
  <Link
                  to="/tools"
                  className="side-nav-item"
                  aria-current={isTools ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M9.8 2.4a3.2 3.2 0 0 0-3.1 4.1L2.6 10.6a1.5 1.5 0 0 0 2.1 2.1l4.1-4.1a3.2 3.2 0 0 0 4.1-3.1l-2 2-1.6-.4-.4-1.6z" />
                  </svg>
                  <span className="side-nav-label">工具</span>
                </Link>
            </Tooltip>
                          <Tooltip content="知识库：记忆、文档、附件、项目与指标" side="right">
  <Link
                  to="/knowledge"
                  className="side-nav-item"
                  aria-current={isKnowledge ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M3 2.5h7.5a1.5 1.5 0 0 1 1.5 1.5v9.5H4.5A1.5 1.5 0 0 1 3 12z" />
                    <path d="M3 12a1.5 1.5 0 0 1 1.5-1.5H12M6 6h3.5M6 8.5h2.5" />
                  </svg>
                  <span className="side-nav-label">知识库</span>
                </Link>
            </Tooltip>
                          <Tooltip content="访问：SSH / 数据库 / K8s 会话、审批与录像" side="right">
  <Link
                  to="/access"
                  className="side-nav-item"
                  aria-current={isAccess ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M6.2 9.8a3 3 0 0 0 4.2 0l2.2-2.2a3 3 0 0 0-4.2-4.2l-1 1" />
                    <path d="M9.8 6.2a3 3 0 0 0-4.2 0L3.4 8.4a3 3 0 0 0 4.2 4.2l1-1" />
                  </svg>
                  <span className="side-nav-label">访问</span>
                </Link>
            </Tooltip>
                          <Tooltip content="CMDB：配置项台账、关系与变更事件" side="right">
  <Link
                  to="/cmdb"
                  className="side-nav-item"
                  aria-current={isCMDB ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <rect x="2" y="2.5" width="4.5" height="3.5" rx="1" />
                    <rect x="9.5" y="2.5" width="4.5" height="3.5" rx="1" />
                    <rect x="5.75" y="10" width="4.5" height="3.5" rx="1" />
                    <path d="M6.5 4.25h3M4.25 6v1.5h7.5V6M8 7.5V10" />
                  </svg>
                  <span className="side-nav-label">CMDB</span>
                </Link>
            </Tooltip>
                          <Tooltip content="项目：本机项目与 repo-map 覆盖情况" side="right">
  <Link
                  to="/projects"
                  className="side-nav-item"
                  aria-current={isProjects ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h2.8l1.4 1.5h4.8A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5z" />
                    <path d="M5 8h6" />
                  </svg>
                  <span className="side-nav-label">项目</span>
                </Link>
            </Tooltip>
                          <Tooltip content="事件：钉钉私聊、群聊、OA 审批与新邮件收件箱" side="right">
  <Link
                  to="/events"
                  className="side-nav-item"
                  aria-current={isEvents ? "page" : undefined}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M2 3.5A1.5 1.5 0 0 1 3.5 2h9A1.5 1.5 0 0 1 14 3.5v6.2a1.5 1.5 0 0 1-1.5 1.5H7.6L4.5 14v-2.8h-1A1.5 1.5 0 0 1 2 9.7z" />
                    <path d="M5 5.6h6M5 8h4" />
                  </svg>
                  <span className="side-nav-label">事件</span>
                </Link>
            </Tooltip>
            </nav>
          )}

          <div className="sidebar-foot">
            {isSettings && (
                          <Tooltip content="主页：平台状态与接入引导" side="right">
  <Link to="/" className="side-nav-item">
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M2.5 7.5L8 2.5l5.5 5M4 6.5V13h8V6.5" />
                  </svg>
                  <span className="side-nav-label">主页</span>
                </Link>
            </Tooltip>
            )}
                        <Tooltip content="设置：模型、集成、观测与调试" side="right">
  <Link
                to="/settings/models"
                className={"side-nav-item" + (isSettings ? " active" : "")}
                aria-label="打开设置"
              >
                <svg viewBox="0 0 16 16" aria-hidden="true">
                  <circle cx="8" cy="8" r="2.3" />
                  <path d="M8 1.7v1.8M8 12.5v1.8M1.7 8h1.8M12.5 8h1.8M3.5 3.5l1.3 1.3M11.2 11.2l1.3 1.3M12.5 3.5l-1.3 1.3M4.8 11.2l-1.3 1.3" />
                </svg>
                <span className="side-nav-label">设置</span>
              </Link>
            </Tooltip>
            <Tooltip content={theme === "dark" ? "切换到亮色主题" : "切换到暗色主题"} side="right">
              <button
                type="button"
                className="side-nav-item theme-toggle"
                aria-label={theme === "dark" ? "切换到亮色主题" : "切换到暗色主题"}
                onClick={toggleTheme}
              >
                {theme === "dark" ? (
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <circle cx="8" cy="8" r="3" />
                    <path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M12.6 3.4l-1.1 1.1M4.5 11.5l-1.1 1.1" />
                  </svg>
                ) : (
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M13.2 9.8A5.4 5.4 0 0 1 6.2 2.8a5.6 5.6 0 1 0 7 7z" />
                  </svg>
                )}
                <span className="side-nav-label">{theme === "dark" ? "亮色" : "暗色"}</span>
              </button>
            </Tooltip>
            <div className="live" aria-live="polite">
              <span className={"dot " + liveClass}></span>
              <span className="live-text">{liveText}</span>
            </div>
          </div>
        </aside>

        <main className="main" id="main" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
    </LiveStatusProvider>
  );
}
