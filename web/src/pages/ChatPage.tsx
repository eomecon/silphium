import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useLiveStatus } from "../components/LiveStatus";
import { Markdown } from "../components/Markdown";
import {
  ChatTurn,
  createChatSession,
  deleteChatSession,
  listChatCLIProfiles,
  listChatSessions,
  listChatTurns,
  listDirectory,
  streamChatTurn,
  switchChatCLI,
  updateSessionPath,
  DirEntry,
} from "../api/chat";

interface StreamingTool {
  id: string;
  name: string;
  input?: Record<string, unknown>;
  status: "running" | "done" | "error";
  output?: string;
  error?: string;
}

interface StreamingTurn {
  id: string;
  content: string;
  tools: StreamingTool[];
  done: boolean;
  error?: string;
}

export function ChatPage() {
  const queryClient = useQueryClient();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [streaming, setStreaming] = useState<StreamingTurn | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [showCreateDialog, setShowCreateDialog] = useState(false);
  const [newTitle, setNewTitle] = useState("");
  const [newPath, setNewPath] = useState("");
  const [showDirPicker, setShowDirPicker] = useState(false);
  const [editingSessionPath, setEditingSessionPath] = useState(false);
  const [dirInput, setDirInput] = useState("");
  const [browsePath, setBrowsePath] = useState("");
  const [dirEntries, setDirEntries] = useState<DirEntry[]>([]);
  const [dirError, setDirError] = useState<string | null>(null);
  const cancelRef = useRef<(() => void) | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const dirLoadSeq = useRef(0);
  const live = useLiveStatus();

  const sessionsQuery = useQuery({
    queryKey: ["chat-sessions"],
    queryFn: () => listChatSessions(false, 100),
    refetchOnWindowFocus: false,
  });

  const profilesQuery = useQuery({
    queryKey: ["chat-cli-profiles"],
    queryFn: listChatCLIProfiles,
    refetchOnWindowFocus: false,
  });

  const turnsQuery = useQuery({
    queryKey: ["chat-turns", sessionId],
    queryFn: () => listChatTurns(sessionId!),
    enabled: !!sessionId,
    refetchOnWindowFocus: false,
  });

  const currentSession = useMemo(
    () => sessionsQuery.data?.find((s) => s.id === sessionId) ?? null,
    [sessionsQuery.data, sessionId],
  );

  useEffect(() => {
    if (!sessionsQuery.data || sessionsQuery.data.length === 0) return;
    if (!sessionId) {
      const sorted = [...sessionsQuery.data].sort(
        (a, b) =>
          new Date(b.last_active_at).getTime() -
          new Date(a.last_active_at).getTime(),
      );
      const first = sorted[0];
      if (first) setSessionId(first.id);
    }
  }, [sessionsQuery.data, sessionId]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
  }, [turnsQuery.data, streaming?.content, streaming?.tools]);

  const loadDirectory = async (path?: string) => {
    const seq = ++dirLoadSeq.current;
    setDirError(null);
    try {
      const res = await listDirectory(path);
      if (seq !== dirLoadSeq.current) return;
      setDirInput(res.path);
      setBrowsePath(res.path);
      setDirEntries(res.entries);
    } catch (err) {
      if (seq !== dirLoadSeq.current) return;
      setDirError(err instanceof Error ? err.message : "无法读取目录");
    }
  };

  const openDirPicker = (initialPath: string, editing: boolean) => {
    setEditingSessionPath(editing);
    setDirInput(initialPath);
    setBrowsePath("");
    setDirEntries([]);
    setDirError(null);
    setShowDirPicker(true);
    void loadDirectory(initialPath || undefined);
  };

  const closeDirPicker = () => {
    dirLoadSeq.current += 1;
    setShowDirPicker(false);
    setEditingSessionPath(false);
    setDirError(null);
  };

  const isDirFilter = (value: string) => {
    const trimmed = value.trim();
    return trimmed !== "" && trimmed !== "~" && !/[\\/]/.test(trimmed);
  };

  const navigateDirectory = () => {
    if (isDirFilter(dirInput)) return;
    void loadDirectory(dirInput.trim() || undefined);
  };

  const createSession = useMutation({
    mutationFn: ({ title, path }: { title: string; path: string }) =>
      createChatSession(
        title || "新会话",
        defaultCLI(profilesQuery.data?.profiles),
        undefined,
        path || undefined,
      ),
    onSuccess: (session) => {
      queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
      setSessionId(session.id);
      setShowCreateDialog(false);
      setNewTitle("");
      setNewPath("");
    },
    onError: (error) => {
      console.error("Failed to create session:", error);
      setError(error instanceof Error ? error.message : "创建失败");
    },
  });

  const removeSession = useMutation({
    mutationFn: (id: string) => deleteChatSession(id),
    onSuccess: (_data, id) => {
      queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
      if (sessionId === id) setSessionId(null);
    },
  });

  const switchCLI = useMutation({
    mutationFn: ({ sessionId, cli }: { sessionId: string; cli: string }) =>
      switchChatCLI(sessionId, cli),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
    },
    onError: (err) => {
      setError(err instanceof Error ? err.message : "切换 CLI 失败");
    },
  });

  const updatePath = useMutation({
    mutationFn: ({ sessionId, path }: { sessionId: string; path: string }) =>
      updateSessionPath(sessionId, path),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
      closeDirPicker();
    },
    onError: (err) => {
      setDirError(err instanceof Error ? err.message : "保存目录失败");
    },
  });

  const send = () => {
    if (!sessionId || !draft.trim() || streaming) return;
    const content = draft.trim();
    setDraft("");
    setError(null);
    const placeholderId = "pending-" + Date.now();
    const userTurnId = "pending-user-" + Date.now();
    queryClient.setQueryData<ChatTurn[]>(
      ["chat-turns", sessionId],
      (old) => [
        ...(old ?? []),
        {
          id: userTurnId,
          session_id: sessionId,
          seq: (old?.length ?? 0) + 1,
          role: "user" as const,
          content,
          interrupted: false,
          created_at: new Date().toISOString(),
        },
      ],
    );
    setStreaming({ id: placeholderId, content: "", tools: [], done: false });

    const cancel = streamChatTurn(sessionId, content, {
      onDelta: (chunk) => {
        setStreaming((prev) =>
          prev ? { ...prev, content: prev.content + chunk } : prev,
        );
      },
      onToolCall: (tool) => {
        setStreaming((prev) => {
          if (!prev) return prev;
          const nextTool: StreamingTool = {
            id: tool.id || `tool-${prev.tools.length + 1}`,
            name: tool.name,
            input: tool.input,
            status: "running",
          };
          const existing = prev.tools.findIndex((t) => t.id === nextTool.id);
          const tools =
            existing >= 0
              ? prev.tools.map((t, i) => (i === existing ? { ...t, ...nextTool } : t))
              : [...prev.tools, nextTool];
          return { ...prev, tools };
        });
      },
      onToolResult: (result) => {
        setStreaming((prev) => {
          if (!prev) return prev;
          const index = result.id
            ? prev.tools.findIndex((t) => t.id === result.id)
            : prev.tools.findIndex((t) => t.status === "running");
          const status = result.error ? "error" : "done";
          let tools: StreamingTool[];
          if (index >= 0) {
            tools = prev.tools.map((t, i) =>
              i === index
                ? {
                    ...t,
                    status,
                    output: result.output,
                    error: result.error,
                  }
                : t,
            );
          } else {
            tools = [
              ...prev.tools,
              {
                id: result.id || `tool-${prev.tools.length + 1}`,
                name: result.name || "tool",
                status,
                output: result.output,
                error: result.error,
              },
            ];
          }
          return { ...prev, tools };
        });
      },
      onTurnEnd: () => {
        setStreaming((prev) => (prev ? { ...prev, done: true } : prev));
      },
      onError: (message) => {
        setStreaming((prev) =>
          prev ? { ...prev, done: true, error: message } : prev,
        );
        setError(message);
      },
      onDone: () => {
        setStreaming(null);
        queryClient.invalidateQueries({ queryKey: ["chat-turns", sessionId] });
        queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
        cancelRef.current = null;
      },
    });
    cancelRef.current = cancel;
  };

  const cancel = () => {
    if (cancelRef.current) {
      cancelRef.current();
      cancelRef.current = null;
    }
    setStreaming(null);
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      send();
    }
  };

  return (
    <section className="chat-page">
      <aside className="chat-sidebar">
        <div className="chat-sidebar-head">
          <button
            type="button"
            className="icon-btn new-session-btn"
            aria-label="新建工作区"
            title="新建工作区"
            onClick={() => setShowCreateDialog(true)}
            disabled={createSession.isPending}
          >
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M8 3.2v9.6M3.2 8h9.6" />
            </svg>
          </button>
        </div>
        <div className="chat-session-list">
          {sessionsQuery.isLoading && <div className="chat-muted">加载中…</div>}
          {sessionsQuery.isError && (
            <div className="chat-muted chat-error">
              {sessionsQuery.error instanceof Error
                ? sessionsQuery.error.message
                : "加载失败"}
            </div>
          )}
          {sessionsQuery.data?.map((s) => (
            <button
              key={s.id}
              type="button"
              className={
                "chat-session-item" + (s.id === sessionId ? " active" : "")
              }
              onClick={() => setSessionId(s.id)}
            >
              <div className="chat-session-title">{s.title || "新工作区"}</div>
              <div className="chat-session-meta">
                <span>{s.path ? basename(s.path) : "通用 Agent"}</span>
                <span>·</span>
                <span>{s.turn_count} 轮</span>
              </div>
              <span
                role="button"
                tabIndex={0}
                className="chat-session-delete"
                onClick={(e) => {
                  e.stopPropagation();
                  if (confirm("删除这个工作区？")) removeSession.mutate(s.id);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.stopPropagation();
                    if (confirm("删除这个工作区？")) removeSession.mutate(s.id);
                  }
                }}
              >
                ×
              </span>
            </button>
          ))}
          {sessionsQuery.data?.length === 0 && (
            <div className="chat-muted">还没有工作区，新建一个吧。</div>
          )}
        </div>
      </aside>

      <div className="chat-main">
        <div className="chat-thread">
        {!sessionId ? (
          <div className="chat-empty">
            <h3>选择或新建一个工作区</h3>
            <p>左侧列出最近的工作区，也可以直接新建。</p>
          </div>
        ) : (
          <>
            <div className="chat-messages" ref={scrollRef}>
              {turnsQuery.isLoading && (
                <div className="chat-muted">加载对话…</div>
              )}
              {turnsQuery.isError && (
                <div className="chat-muted chat-error">
                  {turnsQuery.error instanceof Error
                    ? turnsQuery.error.message
                    : "加载失败"}
                </div>
              )}
              {turnsQuery.data?.length === 0 && (
                <div className="chat-empty-hint">
                  <div className="chat-empty-title">{currentSession?.title || "新工作区"}</div>
                  <div>{currentSession?.path ? `项目目录：${basename(currentSession.path)}` : "Agent 模式，未绑定项目目录"}</div>
                  <div>说点什么开始吧。Shift+Enter 换行，Enter 发送。</div>
                </div>
              )}
              {turnsQuery.data?.map((turn) => (
                <TurnBubble key={turn.id} turn={turn} />
              ))}
              {streaming && (
                <div className={"chat-bubble assistant" + (streaming.error ? " error" : "")}>
                  {streaming.tools.length > 0 && (
                    <div className="chat-tools" aria-label="工具调用">
                      {streaming.tools.map((tool) => (
                        <ToolActivity key={tool.id} tool={tool} />
                      ))}
                    </div>
                  )}
                  <div className="chat-content md-content">
                    {streaming.content ? (
                      <Markdown content={streaming.content} />
                    ) : (
                      <span className="chat-cursor">
                        {streaming.tools.length > 0 ? "执行中…" : "思考中…"}
                      </span>
                    )}
                    {!streaming.done && streaming.content && (
                      <span className="chat-cursor">▍</span>
                    )}
                  </div>
                  {streaming.error && (
                    <div className="chat-error">{streaming.error}</div>
                  )}
                </div>
              )}
            </div>

            <footer className="chat-input">
              <div className="chat-input-box">
                <textarea
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={onKeyDown}
                  placeholder="输入消息，Enter 发送，Shift+Enter 换行"
                  rows={2}
                  disabled={!!streaming && !streaming.done}
                />
                <div className="chat-input-toolbar">
                  <label className="chat-cli-select">
                    <select
                      value={
                        currentSession?.cli_profile ||
                        defaultCLI(profilesQuery.data?.profiles) ||
                        ""
                      }
                      onChange={(e) =>
                        switchCLI.mutate({
                          sessionId: sessionId,
                          cli: e.target.value,
                        })
                      }
                      disabled={
                        switchCLI.isPending || !profilesQuery.data?.profiles?.length
                      }
                    >
                      {profilesQuery.data?.profiles?.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <span
                    className="chat-dir-tag clickable"
                    title={currentSession?.path || "点击设置项目目录"}
                    onClick={() =>
                      openDirPicker(currentSession?.path || "", true)
                    }
                  >
                    {currentSession?.path ? basename(currentSession.path) : "未绑定目录"}
                  </span>
                  {error && <span className="chat-error">{error}</span>}
                  {streaming && !streaming.done ? (
                    <button type="button" className="chat-send-btn" onClick={cancel}>
                      停止
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="chat-send-btn primary"
                      onClick={send}
                      disabled={!draft.trim() || !sessionId}
                    >
                      发送
                    </button>
                  )}
                </div>
              </div>
            </footer>
          </>
        )}
        </div>
        {currentSession && (
          <aside className="chat-info" aria-label="会话信息">
            <div className="chat-info-head" role="status">
              <span
                className={
                  "dot " +
                  (live.online === true ? "ok" : live.online === false ? "bad" : "")
                }
              />
              <span>
                {live.online === true
                  ? "网关在线"
                  : live.online === false
                    ? "网关不可达"
                    : "正在连接…"}
              </span>
            </div>
            <div className="chat-info-rows">
              <div className="chat-info-row">
                <span className="chat-info-label">工作区</span>
                <span className="chat-info-value">{currentSession.title}</span>
              </div>
              <div className="chat-info-row">
                <span className="chat-info-label">CLI</span>
                <span className="chat-info-value">
                  {profilesQuery.data?.profiles?.find(
                    (p) => p.id === currentSession.cli_profile,
                  )?.name ||
                    currentSession.cli_profile ||
                    "默认 Agent"}
                </span>
              </div>
              <div className="chat-info-row">
                <span className="chat-info-label">项目目录</span>
                <span
                  className="chat-info-value"
                  title={currentSession.path || "Agent 模式（未绑定项目目录）"}
                >
                  {currentSession.path || "Agent 模式"}
                </span>
              </div>
              <div className="chat-info-row">
                <span className="chat-info-label">对话轮数</span>
                <span className="chat-info-value">
                  {(turnsQuery.data?.length ?? currentSession.turn_count) + " 轮"}
                </span>
              </div>
            </div>
          </aside>
        )}
      </div>

      {showCreateDialog && (
        <div className="modal-overlay" onClick={() => setShowCreateDialog(false)}>
          <div className="modal-content" onClick={(e) => e.stopPropagation()}>
            <h3>新建工作区</h3>
            <div className="modal-field">
              <label>工作区名称</label>
              <input
                type="text"
                value={newTitle}
                onChange={(e) => setNewTitle(e.target.value)}
                placeholder="可选，默认「新会话」"
                autoFocus
              />
            </div>
            <div className="modal-field">
              <label>项目目录</label>
              <div className="modal-path-input">
                <input
                  type="text"
                  value={newPath}
                  onChange={(e) => setNewPath(e.target.value)}
                  placeholder="可选，点击浏览选择目录"
                />
                <button
                  type="button"
                  className="btn"
                  onClick={() => openDirPicker(newPath, false)}
                >
                  浏览
                </button>
              </div>
            </div>
            <div className="modal-actions">
              <button
                type="button"
                className="btn"
                onClick={() => {
                  setShowCreateDialog(false);
                  setNewTitle("");
                  setNewPath("");
                }}
              >
                取消
              </button>
              <button
                type="button"
                className="btn primary"
                onClick={() => createSession.mutate({ title: newTitle, path: newPath })}
                disabled={createSession.isPending}
              >
                创建
              </button>
            </div>
          </div>
        </div>
      )}

      {showDirPicker && (
        <div className="modal-overlay" onClick={closeDirPicker}>
          <div className="modal-content dir-picker" onClick={(e) => e.stopPropagation()}>
            <h3>选择目录</h3>
            <div className="dir-picker-path">
              <input
                type="text"
                value={dirInput}
                onChange={(e) => setDirInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    navigateDirectory();
                  }
                }}
                placeholder="输入路径，或输入关键字过滤当前目录"
              />
              <button
                type="button"
                className="btn"
                onClick={navigateDirectory}
                disabled={isDirFilter(dirInput)}
              >
                前往
              </button>
            </div>
            {dirError && <div className="dir-picker-error">{dirError}</div>}
            <div className="dir-picker-list">
              {dirEntries
                .filter((entry) => {
                  if (!isDirFilter(dirInput)) return true;
                  return entry.name
                    .toLowerCase()
                    .includes(dirInput.trim().toLowerCase());
                })
                .map((entry) => (
                  <div
                    key={entry.path}
                    className={"dir-picker-item" + (entry.is_dir ? "" : " disabled")}
                    onClick={() => {
                      if (entry.is_dir) {
                        void loadDirectory(entry.path);
                      }
                    }}
                  >
                    <span className="dir-icon">{entry.is_dir ? "📁" : "📄"}</span>
                    <span>{entry.name}</span>
                  </div>
                ))}
            </div>
            <div className="modal-actions">
              <button type="button" className="btn" onClick={closeDirPicker}>
                取消
              </button>
              {editingSessionPath ? (
                <>
                  <button
                    type="button"
                    className="btn"
                    disabled={updatePath.isPending}
                    onClick={() => {
                      if (sessionId) {
                        updatePath.mutate({ sessionId, path: "" });
                      }
                    }}
                  >
                    清除绑定
                  </button>
                  <button
                    type="button"
                    className="btn primary"
                    disabled={!browsePath || updatePath.isPending}
                    onClick={() => {
                      if (sessionId && browsePath) {
                        updatePath.mutate({ sessionId, path: browsePath });
                      }
                    }}
                  >
                    选择此目录
                  </button>
                </>
              ) : (
                <button
                  type="button"
                  className="btn primary"
                  disabled={!browsePath}
                  onClick={() => {
                    if (!browsePath) return;
                    setNewPath(browsePath);
                    closeDirPicker();
                  }}
                >
                  选择此目录
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}

function TurnBubble({ turn }: { turn: ChatTurn }) {
  const isUser = turn.role === "user";
  return (
    <div className={"chat-bubble " + turn.role}>
      <div className="chat-role">{isUser ? "你" : "助手"}</div>
      <div className={"chat-content" + (isUser ? "" : " md-content")}>
        {isUser ? renderContent(turn.content) : <Markdown content={turn.content} />}
        {turn.interrupted && <span className="chat-interrupted">（已中断）</span>}
      </div>
    </div>
  );
}

function renderContent(content: string) {
  if (!content) return null;
  return content.split("\n").map((line, i) => (
    <span key={i}>
      {line}
      {i < content.split("\n").length - 1 && <br />}
    </span>
  ));
}

function defaultCLI(
  profiles: { id: string; name: string; available: boolean }[] | undefined,
): string | undefined {
  if (!profiles) return undefined;
  const preferred = profiles.find((p) => p.id === "qodercn" && p.available);
  if (preferred) return preferred.id;
  return profiles.find((p) => p.available)?.id;
}

function toolSummary(tool: StreamingTool): string {
  const input = tool.input;
  if (!input) return "";
  const keys = ["command", "cmd", "file_path", "path", "pattern", "query", "description"];
  for (const key of keys) {
    const value = input[key];
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  const entries = Object.entries(input);
  if (entries.length === 0) return "";
  try {
    return JSON.stringify(input);
  } catch {
    return "";
  }
}

function ToolActivity({ tool }: { tool: StreamingTool }) {
  const summary = toolSummary(tool);
  const detail = tool.error || tool.output || "";
  return (
    <div className={`chat-tool chat-tool-${tool.status}`}>
      <div className="chat-tool-head">
        <span className="chat-tool-dot" />
        <span className="chat-tool-name">{tool.name}</span>
        {summary && (
          <span className="chat-tool-summary" title={summary}>
            {summary}
          </span>
        )}
      </div>
      {detail && (
        <details className="chat-tool-detail">
          <summary>{tool.error ? "错误" : "输出"}</summary>
          <pre>{detail}</pre>
        </details>
      )}
    </div>
  );
}

function basename(path: string): string {
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || path;
}
