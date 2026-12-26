import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  ChatTurn,
  createChatSession,
  deleteChatSession,
  listChatCLIProfiles,
  listChatSessions,
  listChatTurns,
  streamChatTurn,
  switchChatCLI,
} from "../api/chat";

interface StreamingTurn {
  id: string;
  content: string;
  done: boolean;
  error?: string;
}

export function ChatPage() {
  const queryClient = useQueryClient();
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [streaming, setStreaming] = useState<StreamingTurn | null>(null);
  const [error, setError] = useState<string | null>(null);
  const cancelRef = useRef<(() => void) | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);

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
  }, [turnsQuery.data, streaming?.content]);

  const createSession = useMutation({
    mutationFn: (title: string) =>
      createChatSession(title || "新会话", defaultCLI(profilesQuery.data?.profiles)),
    onSuccess: (session) => {
      queryClient.invalidateQueries({ queryKey: ["chat-sessions"] });
      setSessionId(session.id);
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
    setStreaming({ id: placeholderId, content: "", done: false });

    const cancel = streamChatTurn(sessionId, content, {
      onDelta: (chunk) => {
        setStreaming((prev) =>
          prev ? { ...prev, content: prev.content + chunk } : prev,
        );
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
          <h3>工作区</h3>
          <button
            type="button"
            className="btn primary"
            onClick={() => createSession.mutate("")}
            disabled={createSession.isPending}
          >
            新建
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
                <span>{s.path ? basename(s.path) : "纯聊天"}</span>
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
                  <div>{currentSession?.path ? `项目目录：${basename(currentSession.path)}` : "纯聊天模式，未绑定项目目录"}</div>
                  <div>说点什么开始吧。Shift+Enter 换行，Enter 发送。</div>
                </div>
              )}
              {turnsQuery.data?.map((turn) => (
                <TurnBubble key={turn.id} turn={turn} />
              ))}
              {streaming && (
                <div className={"chat-bubble assistant" + (streaming.error ? " error" : "")}>
                  <div className="chat-content">
                    {streaming.content || (
                      <span className="chat-cursor">思考中…</span>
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
                  rows={3}
                  disabled={!!streaming && !streaming.done}
                />
                <div className="chat-input-toolbar">
                  <label className="chat-cli-select">
                    <select
                      value={currentSession?.cli_profile ?? ""}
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
                        <option key={p.name} value={p.name}>
                          {p.name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <span className="chat-dir-tag" title={currentSession?.path || ""}>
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
    </section>
  );
}

function TurnBubble({ turn }: { turn: ChatTurn }) {
  return (
    <div className={"chat-bubble " + turn.role}>
      <div className="chat-role">{turn.role === "user" ? "你" : "助手"}</div>
      <div className="chat-content">
        {renderContent(turn.content)}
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

function basename(path: string): string {
  const parts = path.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || path;
}
