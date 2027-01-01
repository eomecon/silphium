import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  createSdlcMCPServer,
  deleteSdlcMCPServer,
  listSdlcBots,
  listSdlcMCPServers,
  listSdlcSkills,
  updateSdlcMCPServer,
  type SdlcBot,
  type SdlcMCPServer,
  type SdlcMCPServerInput,
  type SdlcMCPTransport,
  type SdlcSkill,
} from "../api/sdlc";
import { fmtDateTime } from "../constants";
import { PageHeader } from "../components/PageHeader";
import { Tooltip } from "../components/Tooltip";

type ToolTab = "skill" | "mcp";

const TRANSPORT_OPTIONS: Array<{ value: SdlcMCPTransport; label: string; desc: string }> = [
  { value: "stdio", label: "stdio", desc: "启动本地进程，通过标准输入输出通信" },
  { value: "http", label: "HTTP", desc: "连接远程 Streamable HTTP MCP 服务" },
  { value: "sse", label: "SSE", desc: "连接远程 Server-Sent Events MCP 服务" },
  { value: "ws", label: "WebSocket", desc: "连接远程 WebSocket MCP 服务" },
];

interface MCPFormState {
  key: string;
  name: string;
  description: string;
  transport: SdlcMCPTransport;
  command: string;
  args: string;
  url: string;
  env: string;
  headers: string;
  enabled: boolean;
}

type MCPEditor = { mode: "create" } | { mode: "edit"; server: SdlcMCPServer };

function emptyMCPForm(): MCPFormState {
  return {
    key: "",
    name: "",
    description: "",
    transport: "stdio",
    command: "",
    args: "",
    url: "",
    env: "",
    headers: "",
    enabled: true,
  };
}

function formatKV(values: Record<string, string> | undefined, delimiter: string): string {
  const entries = Object.entries(values ?? {}).sort(([a], [b]) => a.localeCompare(b));
  return entries.map(([key, value]) => `${key}${delimiter}${value}`).join("\n");
}

function formFromServer(server: SdlcMCPServer): MCPFormState {
  return {
    key: server.key,
    name: server.name,
    description: server.description,
    transport: isTransport(server.transport) ? server.transport : "stdio",
    command: server.command,
    args: (server.args ?? []).join("\n"),
    url: server.url,
    env: formatKV(server.env, "="),
    headers: formatKV(server.headers, ": "),
    enabled: server.enabled,
  };
}

function isTransport(value: string): value is SdlcMCPTransport {
  return TRANSPORT_OPTIONS.some((option) => option.value === value);
}

function parseKV(
  raw: string,
  delimiter: "=" | ":",
  label: string,
): { value: Record<string, string>; error: string } {
  const value: Record<string, string> = {};
  const lines = raw.split(/\r?\n/);
  for (let index = 0; index < lines.length; index += 1) {
    const line = (lines[index] ?? "").trim();
    if (!line) continue;
    const pos = line.indexOf(delimiter);
    if (pos <= 0) {
      const format = delimiter === "=" ? "KEY=VALUE" : "Name: Value";
      return { value: {}, error: `${label}第 ${index + 1} 行格式应为 ${format}` };
    }
    const key = line.slice(0, pos).trim();
    if (!key) {
      return { value: {}, error: `${label}第 ${index + 1} 行缺少名称` };
    }
    value[key] = line.slice(pos + delimiter.length).trim();
  }
  return { value, error: "" };
}

function parseArgs(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

function mcpInput(server: SdlcMCPServer): SdlcMCPServerInput {
  return {
    key: server.key,
    name: server.name,
    description: server.description,
    transport: server.transport,
    command: server.command,
    args: server.args ?? [],
    url: server.url,
    env: server.env ?? {},
    headers: server.headers ?? {},
    enabled: server.enabled,
  };
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function transportLabel(transport: string): string {
  return TRANSPORT_OPTIONS.find((option) => option.value === transport)?.label ?? transport;
}

function endpoint(server: SdlcMCPServer): string {
  if (server.transport === "stdio") {
    const args = (server.args ?? []).join(" ");
    return args ? `${server.command} ${args}` : server.command;
  }
  return server.url;
}

function transportIcon(transport: string) {
  if (transport === "stdio") {
    return (
      <svg viewBox="0 0 16 16" aria-hidden="true">
        <path d="M5.5 2.5 3 5l2.5 2.5M10.5 2.5 13 5l-2.5 2.5M9.2 2.5 6.8 7.5" />
        <path d="M3 9.5h10v4H3z" />
      </svg>
    );
  }
  return (
    <svg viewBox="0 0 16 16" aria-hidden="true">
      <circle cx="8" cy="8" r="5.6" />
      <path d="M2.4 8h11.2M8 2.4c1.7 1.6 2.5 3.5 2.5 5.6S9.7 12 8 13.6M8 2.4C6.3 4 5.5 5.9 5.5 8s.8 4 2.5 5.6" />
    </svg>
  );
}

function skillIcon() {
  return (
    <svg viewBox="0 0 16 16" aria-hidden="true">
      <path d="M8 2.3 12.8 5v6L8 13.7 3.2 11V5z" />
      <path d="M8 5.6 10.4 7v2.3L8 10.7 5.6 9.3V7z" />
    </svg>
  );
}

function SkillCard({
  skill,
  bots,
}: {
  skill: SdlcSkill;
  bots: SdlcBot[];
}) {
  return (
    <article className="tools-card">
      <div className="tools-card-head">
        <span className="tools-icon" aria-hidden="true">
          {skillIcon()}
        </span>
        <div className="tools-card-title">
          <h2>{skill.name || skill.key}</h2>
          <span className="tools-card-key">{skill.key}</span>
        </div>
        <Tooltip content="Skill 技能包：安装后在机器人配置里绑定，对话中按需加载">
          <span className="badge active">Skill</span>
        </Tooltip>
      </div>
      <p className={`tools-card-desc${skill.description ? "" : " muted"}`}>
        {skill.description || "暂无简介"}
      </p>
      <div className="tools-meta">
        <div className="tools-meta-row">
          <span className="tools-meta-label">来源</span>
          <Tooltip content={skill.source_path || skill.source || "本地"}>
            <span className="tools-meta-value">
              {skill.source || skill.source_path || "本地"}
            </span>
          </Tooltip>
        </div>
        <div className="tools-meta-row">
          <span className="tools-meta-label">路径</span>
          <Tooltip content={skill.path || "—"}>
            <code className="tools-meta-value">{skill.path || "—"}</code>
          </Tooltip>
        </div>
        <div className="tools-meta-row">
          <span className="tools-meta-label">绑定 Bot</span>
          <span className="tools-tools">
            {bots.length > 0 ? (
              bots.map((bot) => (
                <span key={bot.key} className="tools-tool">
                  {bot.name || bot.key}
                </span>
              ))
            ) : (
              <span className="tools-muted">尚未绑定</span>
            )}
          </span>
        </div>
      </div>
      <div className="tools-card-foot">
        <span className="tools-card-time">
          {skill.updated_at ? `更新于 ${fmtDateTime(skill.updated_at)}` : ""}
        </span>
        <Link to="/bots" className="tools-link">
          前往机器人绑定 →
        </Link>
      </div>
    </article>
  );
}

function MCPCard({
  server,
  toggling,
  onToggle,
  onEdit,
  onDelete,
}: {
  server: SdlcMCPServer;
  toggling: boolean;
  onToggle: (server: SdlcMCPServer) => void;
  onEdit: (server: SdlcMCPServer) => void;
  onDelete: (server: SdlcMCPServer) => void;
}) {
  const envCount = Object.keys(server.env ?? {}).length;
  const headerCount = Object.keys(server.headers ?? {}).length;
  return (
    <article className={`tools-card${server.enabled ? "" : " is-disabled"}`}>
      <div className="tools-card-head">
        <span className="tools-icon" aria-hidden="true">
          {transportIcon(server.transport)}
        </span>
        <div className="tools-card-title">
          <h2>{server.name || server.key}</h2>
          <span className="tools-card-key">{server.key}</span>
        </div>
        <div className="tools-card-badges">
          <Tooltip
            content={
              TRANSPORT_OPTIONS.find((option) => option.value === server.transport)?.desc ??
              "MCP 传输方式"
            }
          >
            <span className="badge tools-transport-badge">{transportLabel(server.transport)}</span>
          </Tooltip>
          <Tooltip
            content={
              server.enabled
                ? "已启用：Agent 可调用这个 MCP 服务"
                : "已停用：保留配置，但 Agent 不会调用"
            }
          >
            <span className={`badge ${server.enabled ? "active" : ""}`}>
              {server.enabled ? "已启用" : "已停用"}
            </span>
          </Tooltip>
        </div>
      </div>
      <p className={`tools-card-desc${server.description ? "" : " muted"}`}>
        {server.description || "暂无简介"}
      </p>
      <Tooltip content={endpoint(server) || "—"}>
        <code className="tools-endpoint">{endpoint(server) || "—"}</code>
      </Tooltip>
      <div className="tools-meta tools-meta-inline">
        <span>环境变量 {envCount}</span>
        <span>请求头 {headerCount}</span>
        {server.updated_at && <span>更新于 {fmtDateTime(server.updated_at)}</span>}
      </div>
      <div className="tools-card-foot tools-card-actions">
        <button
          type="button"
          className="btn small ghost"
          disabled={toggling}
          onClick={() => onToggle(server)}
        >
          {toggling ? "处理中…" : server.enabled ? "停用" : "启用"}
        </button>
        <button type="button" className="btn small ghost" onClick={() => onEdit(server)}>
          编辑
        </button>
        <button type="button" className="btn small danger" onClick={() => onDelete(server)}>
          删除
        </button>
      </div>
    </article>
  );
}

export function ToolsPage() {
  const queryClient = useQueryClient();
  const [tab, setTab] = useState<ToolTab>("skill");
  const [editor, setEditor] = useState<MCPEditor | null>(null);
  const [form, setForm] = useState<MCPFormState>(emptyMCPForm);
  const [formError, setFormError] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<SdlcMCPServer | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const skillsQuery = useQuery({
    queryKey: ["sdlc-skills"],
    queryFn: listSdlcSkills,
  });
  const botsQuery = useQuery({
    queryKey: ["sdlc-bots"],
    queryFn: listSdlcBots,
  });
  const mcpQuery = useQuery({
    queryKey: ["sdlc-mcp"],
    queryFn: listSdlcMCPServers,
  });

  const skills = skillsQuery.data ?? [];
  const bots = botsQuery.data ?? [];
  const servers = mcpQuery.data ?? [];

  const skillBots = useMemo(() => {
    const bySkill = new Map<string, SdlcBot[]>();
    for (const bot of bots) {
      for (const key of bot.skill_keys ?? []) {
        const list = bySkill.get(key) ?? [];
        list.push(bot);
        bySkill.set(key, list);
      }
    }
    return bySkill;
  }, [bots]);

  useEffect(() => {
    if (!editor && !deleteTarget) return;
    document.body.classList.add("modal-open");
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setEditor(null);
      setDeleteTarget(null);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.body.classList.remove("modal-open");
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [editor, deleteTarget]);

  const saveMutation = useMutation({
    mutationFn: ({ key, input }: { key?: string; input: SdlcMCPServerInput }) =>
      key ? updateSdlcMCPServer(key, input) : createSdlcMCPServer(input),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["sdlc-mcp"] });
      setEditor(null);
      setFormError(null);
    },
    onError: (error) => setFormError(errorMessage(error)),
  });

  const deleteMutation = useMutation({
    mutationFn: (key: string) => deleteSdlcMCPServer(key),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["sdlc-mcp"] });
      setDeleteTarget(null);
      setDeleteError(null);
    },
    onError: (error) => setDeleteError(errorMessage(error)),
  });

  const toggleMutation = useMutation({
    mutationFn: (server: SdlcMCPServer) =>
      updateSdlcMCPServer(server.key, { ...mcpInput(server), enabled: !server.enabled }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["sdlc-mcp"] });
    },
    onError: (error) => setActionError(errorMessage(error)),
  });

  function openCreate() {
    setEditor({ mode: "create" });
    setForm(emptyMCPForm());
    setFormError(null);
  }

  function openEdit(server: SdlcMCPServer) {
    setEditor({ mode: "edit", server });
    setForm(formFromServer(server));
    setFormError(null);
  }

  function closeEditor() {
    if (saveMutation.isPending) return;
    setEditor(null);
    setFormError(null);
  }

  function openDelete(server: SdlcMCPServer) {
    setDeleteTarget(server);
    setDeleteError(null);
  }

  function closeDelete() {
    if (deleteMutation.isPending) return;
    setDeleteTarget(null);
    setDeleteError(null);
  }

  function handleToggle(server: SdlcMCPServer) {
    setActionError(null);
    toggleMutation.mutate(server);
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editor) return;
    setFormError(null);

    const key = form.key.trim();
    if (editor.mode === "create" && !/^[a-z0-9][a-z0-9_-]{0,63}$/.test(key)) {
      setFormError("Key 需为小写字母、数字、连字符或下划线，且以字母或数字开头（最长 64 字符）");
      return;
    }
    const transport = form.transport;
    const command = form.command.trim();
    const url = form.url.trim();
    if (transport === "stdio" && !command) {
      setFormError("stdio 服务需要填写启动命令");
      return;
    }
    if (transport !== "stdio") {
      const valid = transport === "ws" ? /^wss?:\/\//.test(url) : /^https?:\/\//.test(url);
      if (!valid) {
        setFormError(
          transport === "ws"
            ? "WebSocket 服务 URL 需以 ws:// 或 wss:// 开头"
            : "HTTP / SSE 服务 URL 需以 http:// 或 https:// 开头",
        );
        return;
      }
    }
    const env = parseKV(form.env, "=", "环境变量");
    if (env.error) {
      setFormError(env.error);
      return;
    }
    const headers = parseKV(form.headers, ":", "请求头");
    if (headers.error) {
      setFormError(headers.error);
      return;
    }

    const input: SdlcMCPServerInput = {
      key,
      name: form.name.trim(),
      description: form.description.trim(),
      transport,
      command: transport === "stdio" ? command : "",
      args: transport === "stdio" ? parseArgs(form.args) : [],
      url: transport === "stdio" ? "" : url,
      env: env.value,
      headers: headers.value,
      enabled: form.enabled,
    };
    saveMutation.mutate({
      key: editor.mode === "edit" ? editor.server.key : undefined,
      input,
    });
  }

  const transportHint = TRANSPORT_OPTIONS.find((option) => option.value === form.transport)?.desc ?? "";
  const tabClass = (value: ToolTab) => `tools-tab${tab === value ? " active" : ""}`;

  return (
    <section className="page tools-page">
      <PageHeader
        title="工具"
        desc="管理 Agent 可使用的 Skill 技能包与 MCP 服务。"
        right={
          <div className="tools-tabs" role="tablist" aria-label="工具类型">
            <button
              type="button"
              role="tab"
              id="tools-tab-skill"
              aria-selected={tab === "skill"}
              aria-controls="tools-panel-skill"
              className={tabClass("skill")}
              onClick={() => setTab("skill")}
            >
              Skill
              <span className="tools-tab-count">{skills.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              id="tools-tab-mcp"
              aria-selected={tab === "mcp"}
              aria-controls="tools-panel-mcp"
              className={tabClass("mcp")}
              onClick={() => setTab("mcp")}
            >
              MCP
              <span className="tools-tab-count">{servers.length}</span>
            </button>
          </div>
        }
      />

      {tab === "skill" && (
        <div
          id="tools-panel-skill"
          role="tabpanel"
          aria-labelledby="tools-tab-skill"
          className="tools-panel"
        >
          <div className="tools-toolbar">
            <div>
              <div className="tools-toolbar-title">已安装 Skill</div>
              <div className="tools-toolbar-desc">
                通过 <code>silphium skill install &lt;source&gt;</code> 安装，随后在机器人配置中绑定。
              </div>
            </div>
            <Link to="/bots" className="btn small ghost">
              管理绑定
            </Link>
          </div>
          {skillsQuery.isLoading && <div className="tools-state">正在加载 Skill…</div>}
          {skillsQuery.isError && (
            <div className="tools-state bad">
              加载 Skill 失败：{errorMessage(skillsQuery.error)}
              <button
                type="button"
                className="btn small ghost"
                onClick={() => void skillsQuery.refetch()}
              >
                重试
              </button>
            </div>
          )}
          {!skillsQuery.isLoading && !skillsQuery.isError && skills.length === 0 && (
            <div className="tools-empty">
              <div className="tools-empty-title">还没有安装 Skill</div>
              <p>
                在终端执行 <code>silphium skill install &lt;repo-or-path&gt;</code> 安装技能包，安装后会出现在这里。
              </p>
            </div>
          )}
          {!skillsQuery.isLoading && !skillsQuery.isError && skills.length > 0 && (
            <div className="tools-grid">
              {skills.map((skill) => (
                <SkillCard key={skill.key} skill={skill} bots={skillBots.get(skill.key) ?? []} />
              ))}
            </div>
          )}
        </div>
      )}

      {tab === "mcp" && (
        <div
          id="tools-panel-mcp"
          role="tabpanel"
          aria-labelledby="tools-tab-mcp"
          className="tools-panel"
        >
          <div className="tools-toolbar">
            <div>
              <div className="tools-toolbar-title">MCP 服务</div>
              <div className="tools-toolbar-desc">
                启用的服务会写入 Agent CLI 会话配置，并随会话启动。
              </div>
            </div>
            <button type="button" className="btn small primary" onClick={openCreate}>
              新建 MCP
            </button>
          </div>
          {actionError && <div className="work-modal-error">{actionError}</div>}
          {mcpQuery.isLoading && <div className="tools-state">正在加载 MCP 服务…</div>}
          {mcpQuery.isError && (
            <div className="tools-state bad">
              加载 MCP 服务失败：{errorMessage(mcpQuery.error)}
              <button
                type="button"
                className="btn small ghost"
                onClick={() => void mcpQuery.refetch()}
              >
                重试
              </button>
            </div>
          )}
          {!mcpQuery.isLoading && !mcpQuery.isError && servers.length === 0 && (
            <div className="tools-empty">
              <div className="tools-empty-title">还没有配置 MCP 服务</div>
              <p>添加本地 stdio 服务或远程 HTTP / SSE / WebSocket 服务，启用后 Agent 即可调用其工具。</p>
              <button type="button" className="btn primary" onClick={openCreate}>
                新建 MCP
              </button>
            </div>
          )}
          {!mcpQuery.isLoading && !mcpQuery.isError && servers.length > 0 && (
            <div className="tools-grid">
              {servers.map((server) => (
                <MCPCard
                  key={server.key}
                  server={server}
                  toggling={
                    toggleMutation.isPending && toggleMutation.variables?.key === server.key
                  }
                  onToggle={handleToggle}
                  onEdit={openEdit}
                  onDelete={openDelete}
                />
              ))}
            </div>
          )}
        </div>
      )}

      {editor && (
        <div className="modal-overlay" onClick={closeEditor}>
          <div
            className="modal-content work-create-modal tools-editor-modal"
            onClick={(event) => event.stopPropagation()}
          >
            <div className="bots-modal-head">
              <h3>{editor.mode === "create" ? "新建 MCP 服务" : "编辑 MCP 服务"}</h3>
              <p className="tools-modal-desc">
                配置会按标准 mcpServers 结构写入每个 Agent CLI 会话。
              </p>
            </div>
            {formError && <div className="work-modal-error">{formError}</div>}
            <form onSubmit={handleSubmit}>
              <div className="bots-form-row">
                <div className="modal-field">
                  <label htmlFor="mcp-key">Key</label>
                  <input
                    id="mcp-key"
                    className="input"
                    value={form.key}
                    disabled={editor.mode === "edit"}
                    placeholder="例如 filesystem"
                    autoComplete="off"
                    onChange={(event) => setForm({ ...form, key: event.target.value })}
                  />
                </div>
                <div className="modal-field">
                  <label htmlFor="mcp-name">名称</label>
                  <input
                    id="mcp-name"
                    className="input"
                    value={form.name}
                    placeholder="例如 本地文件系统"
                    onChange={(event) => setForm({ ...form, name: event.target.value })}
                  />
                </div>
              </div>

              <div className="modal-field">
                <label htmlFor="mcp-description">简介</label>
                <input
                  id="mcp-description"
                  className="input"
                  value={form.description}
                  placeholder="说明这个 MCP 服务提供的能力"
                  onChange={(event) => setForm({ ...form, description: event.target.value })}
                />
              </div>

              <div className="tools-connection-row">
                <div className="modal-field">
                  <label htmlFor="mcp-transport">传输方式</label>
                  <select
                    id="mcp-transport"
                    className="work-select"
                    value={form.transport}
                    onChange={(event) =>
                      setForm({
                        ...form,
                        transport: isTransport(event.target.value) ? event.target.value : "stdio",
                      })
                    }
                  >
                    {TRANSPORT_OPTIONS.map((option) => (
                      <option key={option.value} value={option.value}>
                        {option.label}
                      </option>
                    ))}
                  </select>
                  {transportHint && <div className="bots-field-hint">{transportHint}</div>}
                </div>
                <div className="modal-field">
                  {form.transport === "stdio" ? (
                    <>
                      <label htmlFor="mcp-command">启动命令</label>
                      <input
                        id="mcp-command"
                        className="input"
                        value={form.command}
                        placeholder="例如 npx 或 /usr/local/bin/mcp-server"
                        autoComplete="off"
                        onChange={(event) => setForm({ ...form, command: event.target.value })}
                      />
                    </>
                  ) : (
                    <>
                      <label htmlFor="mcp-url">服务 URL</label>
                      <input
                        id="mcp-url"
                        className="input"
                        value={form.url}
                        placeholder={
                          form.transport === "ws"
                            ? "wss://example.com/mcp"
                            : "https://example.com/mcp"
                        }
                        autoComplete="off"
                        onChange={(event) => setForm({ ...form, url: event.target.value })}
                      />
                    </>
                  )}
                </div>
              </div>

              {form.transport === "stdio" && (
                <div className="modal-field">
                  <label htmlFor="mcp-args">启动参数</label>
                  <textarea
                    id="mcp-args"
                    className="work-textarea"
                    rows={3}
                    value={form.args}
                    placeholder={"每行一个参数，例如\n-y\n@modelcontextprotocol/server-filesystem\n/workspace"}
                    onChange={(event) => setForm({ ...form, args: event.target.value })}
                  />
                  <div className="bots-field-hint">每行一个参数，保留参数内的空格。</div>
                </div>
              )}

              <div className="bots-form-row">
                <div className="modal-field">
                  <label htmlFor="mcp-env">环境变量</label>
                  <textarea
                    id="mcp-env"
                    className="work-textarea"
                    rows={4}
                    value={form.env}
                    placeholder={"KEY=VALUE\nAPI_KEY=..."}
                    onChange={(event) => setForm({ ...form, env: event.target.value })}
                  />
                  <div className="bots-field-hint">每行一个 KEY=VALUE。</div>
                </div>
                <div className="modal-field">
                  <label htmlFor="mcp-headers">请求头</label>
                  <textarea
                    id="mcp-headers"
                    className="work-textarea"
                    rows={4}
                    value={form.headers}
                    placeholder={"Name: Value\nAuthorization: Bearer ..."}
                    onChange={(event) => setForm({ ...form, headers: event.target.value })}
                  />
                  <div className="bots-field-hint">每行一个 Name: Value。</div>
                </div>
              </div>

              <div className="modal-field">
                <label className="check bots-check">
                  <input
                    type="checkbox"
                    checked={form.enabled}
                    onChange={(event) => setForm({ ...form, enabled: event.target.checked })}
                  />
                  <span>启用这个 MCP 服务（停用后不会下发到 Agent 会话）</span>
                </label>
              </div>

              <div className="modal-actions">
                <button
                  type="button"
                  className="btn ghost"
                  disabled={saveMutation.isPending}
                  onClick={closeEditor}
                >
                  取消
                </button>
                <button type="submit" className="btn primary" disabled={saveMutation.isPending}>
                  {saveMutation.isPending
                    ? "保存中…"
                    : editor.mode === "create"
                      ? "创建 MCP"
                      : "保存修改"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {deleteTarget && (
        <div className="modal-overlay" onClick={closeDelete}>
          <div
            className="modal-content work-create-modal bots-confirm-modal"
            onClick={(event) => event.stopPropagation()}
          >
            <h3>删除 MCP 服务</h3>
            {deleteError && <div className="work-modal-error">{deleteError}</div>}
            <p className="bots-confirm-text">
              确定删除「{deleteTarget.name || deleteTarget.key}」（{deleteTarget.key}）？删除后 Agent
              会话将不再加载这个 MCP 服务。
            </p>
            <div className="modal-actions">
              <button
                type="button"
                className="btn ghost"
                disabled={deleteMutation.isPending}
                onClick={closeDelete}
              >
                取消
              </button>
              <button
                type="button"
                className="btn danger"
                disabled={deleteMutation.isPending}
                onClick={() => deleteMutation.mutate(deleteTarget.key)}
              >
                {deleteMutation.isPending ? "删除中…" : "确认删除"}
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
