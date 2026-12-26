import { api, jsonBody } from "../api";

export interface ChatSession {
  id: string;
  title: string;
  cli_profile?: string;
  model?: string;
  path?: string;
  created_at: string;
  last_active_at: string;
  turn_count: number;
  archived: boolean;
}

export interface ChatTurn {
  id: string;
  session_id: string;
  seq: number;
  role: "user" | "assistant";
  content: string;
  interrupted: boolean;
  created_at: string;
}

export interface ChatCLIProfile {
  id: string;
  name: string;
  available: boolean;
  config_path?: string;
  reason?: string;
}

export interface ChatCLIProfilesResponse {
  profiles: ChatCLIProfile[];
  current: string;
}

export interface StreamToolCall {
  id: string;
  name: string;
  input?: Record<string, unknown>;
}

export interface StreamToolResult {
  id: string;
  name?: string;
  output?: string;
  error?: string;
}

export interface StreamEvents {
  onDelta: (content: string) => void;
  onTurnEnd?: (turn: { turn_id: string; seq: number }) => void;
  onMemory?: (memory: { id: string; content: string }) => void;
  onToolCall?: (tool: StreamToolCall) => void;
  onToolResult?: (tool: StreamToolResult) => void;
  onError: (message: string) => void;
  onDone: () => void;
}

export async function listChatSessions(
  archived = false,
  limit = 50,
): Promise<ChatSession[]> {
  const res = await api<{ sessions: ChatSession[] }>(
    `/api/chat/sessions?archived=${archived}&limit=${limit}`,
  );
  return res.sessions;
}

export async function createChatSession(
  title: string,
  cliProfile?: string,
  model?: string,
  path?: string,
): Promise<ChatSession> {
  return api<ChatSession>(
    "/api/chat/sessions",
    {
      method: "POST",
      ...jsonBody({
        title,
        cli_profile: cliProfile ?? null,
        model: model ?? null,
        path: path ?? null,
      }),
    },
  );
}

export async function getChatSession(id: string): Promise<ChatSession> {
  return api<ChatSession>(`/api/chat/sessions/${encodeURIComponent(id)}`);
}

export async function deleteChatSession(id: string): Promise<void> {
  await api<{ ok: true }>(
    `/api/chat/sessions/${encodeURIComponent(id)}`,
    { method: "DELETE" },
  );
}

export async function listChatTurns(sessionId: string): Promise<ChatTurn[]> {
  const res = await api<{ turns: ChatTurn[] }>(
    `/api/chat/sessions/${encodeURIComponent(sessionId)}/turns`,
  );
  return res.turns;
}

export async function listChatCLIProfiles(): Promise<ChatCLIProfilesResponse> {
  return api<ChatCLIProfilesResponse>("/api/chat/cli-profiles");
}

export async function switchChatCLI(
  sessionId: string,
  cliProfile: string,
): Promise<void> {
  await api<{ success: true }>(
    "/api/chat/switch-cli",
    jsonBody({ session_id: sessionId, cli_profile: cliProfile }),
  );
}

export async function updateSessionPath(
  sessionId: string,
  path: string,
): Promise<ChatSession> {
  return api<ChatSession>(
    `/api/chat/sessions/${encodeURIComponent(sessionId)}`,
    {
      method: "PATCH",
      ...jsonBody({ path }),
    },
  );
}

export interface DirEntry {
  name: string;
  path: string;
  is_dir: boolean;
}

export async function listDirectory(path?: string): Promise<{ path: string; entries: DirEntry[] }> {
  const query = path ? `?path=${encodeURIComponent(path)}` : "";
  return api<{ path: string; entries: DirEntry[] }>(`/api/chat/directories${query}`);
}

export function streamChatTurn(
  sessionId: string,
  content: string,
  events: StreamEvents,
): () => void {
  const controller = new AbortController();
  (async () => {
    let res: Response;
    try {
      res = await fetch(
        `/api/chat/sessions/${encodeURIComponent(sessionId)}/turns`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ content, stream: true }),
          signal: controller.signal,
        },
      );
    } catch (err) {
      if ((err as { name?: string })?.name === "AbortError") return;
      events.onError(err instanceof Error ? err.message : "无法连接 Gateway");
      return;
    }
    if (!res.ok || !res.body) {
      const text = await res.text().catch(() => "");
      let message = "请求失败（HTTP " + res.status + "）";
      try {
        const data = JSON.parse(text);
        if (data && typeof data.error === "string") message = data.error;
      } catch {
        // ignore
      }
      events.onError(message);
      return;
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let currentEvent = "message";
    let doneFired = false;

    const fireDone = () => {
      if (doneFired) return;
      doneFired = true;
      events.onDone();
    };

    while (true) {
      const { value, done } = await reader.read();
      if (value) buffer += decoder.decode(value, { stream: !done });

      let sep: number;
      while ((sep = buffer.indexOf("\n\n")) >= 0) {
        const raw = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        const { event, data } = parseSSEBlock(raw, currentEvent);
        currentEvent = event;
        if (!data) continue;
        dispatchSSE(event, data, events, fireDone);
      }
      // Also accept single-newline termination (matches writeSSEEvent output).
      while ((sep = buffer.indexOf("\n")) >= 0) {
        const line = buffer.slice(0, sep).trim();
        buffer = buffer.slice(sep + 1);
        if (!line) continue;
        if (line.startsWith("event:")) {
          currentEvent = line.slice(6).trim();
          continue;
        }
        if (line.startsWith("data:")) {
          const data = line.slice(5).trim();
          dispatchSSE(currentEvent, data, events, fireDone);
          currentEvent = "message";
        }
      }
      if (done) {
        fireDone();
        return;
      }
    }
  })();
  return () => controller.abort();
}

function parseSSEBlock(
  raw: string,
  fallbackEvent: string,
): { event: string; data: string } {
  let event = fallbackEvent;
  let data = "";
  for (const rawLine of raw.split("\n")) {
    const line = rawLine.trimEnd();
    if (!line) continue;
    if (line.startsWith("event:")) {
      event = line.slice(6).trim();
    } else if (line.startsWith("data:")) {
      const chunk = line.slice(5).trim();
      data = data ? data + "\n" + chunk : chunk;
    }
  }
  return { event, data };
}

function dispatchSSE(
  event: string,
  data: string,
  events: StreamEvents,
  fireDone: () => void,
): void {
  if (event === "done" || data === "[DONE]") {
    fireDone();
    return;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(data);
  } catch {
    return;
  }
  switch (event) {
    case "delta": {
      const obj = parsed as { content?: unknown };
      if (obj && typeof obj.content === "string") events.onDelta(obj.content);
      return;
    }
    case "turn_end": {
      const obj = parsed as { turn_id?: unknown; seq?: unknown };
      if (
        events.onTurnEnd &&
        obj &&
        typeof obj.turn_id === "string" &&
        typeof obj.seq === "number"
      ) {
        events.onTurnEnd({ turn_id: obj.turn_id, seq: obj.seq });
      }
      return;
    }
    case "memory": {
      const obj = parsed as { id?: unknown; content?: unknown };
      if (
        events.onMemory &&
        obj &&
        typeof obj.id === "string" &&
        typeof obj.content === "string"
      ) {
        events.onMemory({ id: obj.id, content: obj.content });
      }
      return;
    }
    case "tool_call": {
      const obj = parsed as { id?: unknown; name?: unknown; input?: unknown };
      if (events.onToolCall && obj && typeof obj.name === "string") {
        events.onToolCall({
          id: typeof obj.id === "string" ? obj.id : "",
          name: obj.name,
          input:
            obj.input && typeof obj.input === "object"
              ? (obj.input as Record<string, unknown>)
              : undefined,
        });
      }
      return;
    }
    case "tool_result": {
      const obj = parsed as {
        id?: unknown;
        name?: unknown;
        output?: unknown;
        error?: unknown;
      };
      if (events.onToolResult && obj) {
        events.onToolResult({
          id: typeof obj.id === "string" ? obj.id : "",
          name: typeof obj.name === "string" ? obj.name : undefined,
          output: typeof obj.output === "string" ? obj.output : undefined,
          error: typeof obj.error === "string" ? obj.error : undefined,
        });
      }
      return;
    }
    case "error": {
      const obj = parsed as { message?: unknown };
      if (obj && typeof obj.message === "string") events.onError(obj.message);
      return;
    }
  }
}
