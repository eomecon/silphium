import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  createSdlcBot,
  deleteSdlcBot,
  listSdlcBots,
  listSdlcDrivers,
  listSdlcSkills,
  updateSdlcBot,
  type SdlcBot,
  type SdlcBotInput,
  type SdlcSkill,
} from "../api/sdlc";
import { fmtDateTime } from "../constants";

const BUILTIN_KEYS = new Set(["coordinator", "developer", "reviewer", "tester"]);

const ROLE_OPTIONS = [
  { value: "coordinator", label: "协调者", desc: "需求澄清、方案设计与发布协调" },
  { value: "developer", label: "开发者", desc: "实现代码变更并自测" },
  { value: "reviewer", label: "审查者", desc: "审查变更与风险" },
  { value: "tester", label: "测试者", desc: "执行验证与回归" },
] as const;


interface BotFormState {
  key: string;
  name: string;
  role: string;
  description: string;
  system_prompt: string;
  driver_profile_key: string;
  allowed_tools: string;
  skill_keys: string;
  enabled: boolean;
}

type EditorState = { mode: "create" } | { mode: "edit"; key: string } | null;

function roleLabel(role: string): string {
  return ROLE_OPTIONS.find((item) => item.value === role)?.label ?? role;
}

function roleTone(role: string): string {
  switch (role) {
    case "coordinator":
      return "bots-role-coordinator";
    case "developer":
      return "bots-role-developer";
    case "reviewer":
      return "bots-role-reviewer";
    case "tester":
      return "bots-role-tester";
    default:
      return "";
  }
}

function isBuiltin(key: string): boolean {
  return BUILTIN_KEYS.has(key);
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function parseTools(raw: string): string[] {
  const seen = new Set<string>();
  const tools: string[] = [];
  for (const part of raw.split(/[\s,，、;；\n]+/)) {
    const tool = part.trim();
    if (tool && !seen.has(tool)) {
      seen.add(tool);
      tools.push(tool);
    }
  }
  return tools;
}

function formFromBot(bot: SdlcBot | null, defaultProfile: string): BotFormState {
  if (!bot) {
    return {
      key: "",
      name: "",
      role: "developer",
      description: "",
      system_prompt: "",
      driver_profile_key: defaultProfile,
      allowed_tools: "",
      skill_keys: "",
      enabled: true,
    };
  }
  return {
    key: bot.key,
    name: bot.name,
    role: bot.role,
    description: bot.description ?? "",
    system_prompt: bot.system_prompt ?? "",
    driver_profile_key: bot.driver_profile_key || defaultProfile,
    allowed_tools: (bot.allowed_tools ?? []).join(", "),
    skill_keys: (bot.skill_keys ?? []).join(", "),
    enabled: bot.enabled,
  };
}

function botToInput(bot: SdlcBot): SdlcBotInput {
  return {
    key: bot.key,
    name: bot.name,
    role: bot.role,
    description: bot.description ?? "",
    system_prompt: bot.system_prompt ?? "",
    driver_profile_key: bot.driver_profile_key,
    allowed_tools: bot.allowed_tools ?? [],
    skill_keys: bot.skill_keys ?? [],
    enabled: bot.enabled,
  };
}

export function BotsPage() {
  const queryClient = useQueryClient();
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [editor, setEditor] = useState<EditorState>(null);
  const [form, setForm] = useState<BotFormState>(() => formFromBot(null, "qodercn"));
  const [modalError, setModalError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<SdlcBot | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  const botsQuery = useQuery({
    queryKey: ["sdlc-bots"],
    queryFn: listSdlcBots,
  });
  const driversQuery = useQuery({
    queryKey: ["sdlc-drivers"],
    queryFn: listSdlcDrivers,
    staleTime: 60_000,
  });
  const skillsQuery = useQuery({
    queryKey: ["sdlc-skills"],
    queryFn: listSdlcSkills,
    staleTime: 60_000,
  });

  const bots = useMemo(() => botsQuery.data ?? [], [botsQuery.data]);
  const profiles = useMemo(() => driversQuery.data?.profiles ?? [], [driversQuery.data]);
  const skills = useMemo(() => skillsQuery.data ?? [], [skillsQuery.data]);
  const skillByKey = useMemo(
    () => new Map(skills.map((skill) => [skill.key, skill])),
    [skills],
  );
  const defaultProfile = useMemo(() => {
    const qoder = profiles.find((profile) => profile.key === "qodercn");
    return qoder?.key ?? profiles[0]?.key ?? "qodercn";
  }, [profiles]);

  useEffect(() => {
    if (botsQuery.isLoading) return;
    if (bots.length === 0) {
      setSelectedKey(null);
      return;
    }
    if (!selectedKey || !bots.some((bot) => bot.key === selectedKey)) {
      const first = bots[0];
      if (first) setSelectedKey(first.key);
    }
  }, [bots, botsQuery.isLoading, selectedKey]);

  const selectedBot = useMemo(
    () => bots.find((bot) => bot.key === selectedKey) ?? null,
    [bots, selectedKey],
  );
  const selectedProfile = useMemo(
    () => profiles.find((profile) => profile.key === selectedBot?.driver_profile_key) ?? null,
    [profiles, selectedBot],
  );

  const saveMutation = useMutation({
    mutationFn: (payload: { mode: "create" | "edit"; key: string; input: SdlcBotInput }) =>
      payload.mode === "create"
        ? createSdlcBot(payload.input)
        : updateSdlcBot(payload.key, payload.input),
    onSuccess: (saved) => {
      queryClient.setQueryData<SdlcBot[]>(["sdlc-bots"], (old) => {
        const next = (old ?? []).filter((bot) => bot.key !== saved.key);
        next.push(saved);
        return next.sort((a, b) => a.key.localeCompare(b.key));
      });
      void queryClient.invalidateQueries({ queryKey: ["sdlc-bots"] });
      setSelectedKey(saved.key);
      setEditor(null);
      setModalError(null);
      setActionError(null);
    },
    onError: (error) => setModalError(errorMessage(error)),
  });

  const toggleMutation = useMutation({
    mutationFn: (bot: SdlcBot) =>
      updateSdlcBot(bot.key, { ...botToInput(bot), enabled: !bot.enabled }),
    onSuccess: (saved) => {
      queryClient.setQueryData<SdlcBot[]>(["sdlc-bots"], (old) =>
        (old ?? []).map((bot) => (bot.key === saved.key ? saved : bot)),
      );
      void queryClient.invalidateQueries({ queryKey: ["sdlc-bots"] });
      setActionError(null);
    },
    onError: (error) => setActionError(errorMessage(error)),
  });

  const deleteMutation = useMutation({
    mutationFn: (key: string) => deleteSdlcBot(key),
    onSuccess: (_data, key) => {
      queryClient.setQueryData<SdlcBot[]>(["sdlc-bots"], (old) =>
        (old ?? []).filter((bot) => bot.key !== key),
      );
      void queryClient.invalidateQueries({ queryKey: ["sdlc-bots"] });
      setDeleteTarget(null);
      setDeleteError(null);
      setActionError(null);
      if (selectedKey === key) setSelectedKey(null);
    },
    onError: (error) => setDeleteError(errorMessage(error)),
  });

  function openCreate() {
    setModalError(null);
    setForm(formFromBot(null, defaultProfile));
    setEditor({ mode: "create" });
  }

  function openEdit(bot: SdlcBot) {
    setModalError(null);
    setForm(formFromBot(bot, defaultProfile));
    setEditor({ mode: "edit", key: bot.key });
  }

  function closeEditor() {
    if (saveMutation.isPending) return;
    setEditor(null);
    setModalError(null);
  }

  function submitForm(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editor) return;
    const key = editor.mode === "edit" ? editor.key : form.key.trim();
    const name = form.name.trim();
    const profileKey = form.driver_profile_key.trim();
    if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(key)) {
      setModalError("Key 需以小写字母或数字开头，最长 64 位，仅含小写字母、数字、- 和 _");
      return;
    }
    if (!name) {
      setModalError("名称不能为空");
      return;
    }
    if (!ROLE_OPTIONS.some((item) => item.value === form.role)) {
      setModalError("请选择有效的角色");
      return;
    }
    if (!profileKey) {
      setModalError("请选择驱动配置");
      return;
    }
    setModalError(null);
    saveMutation.mutate({
      mode: editor.mode,
      key,
      input: {
        key,
        name,
        role: form.role,
        description: form.description.trim(),
        system_prompt: form.system_prompt,
        driver_profile_key: profileKey,
        allowed_tools: parseTools(form.allowed_tools),
        skill_keys: parseTools(form.skill_keys),
        enabled: form.enabled,
      },
    });
  }

  function toggleBot(bot: SdlcBot) {
    setActionError(null);
    toggleMutation.mutate(bot);
  }

  function askDelete(bot: SdlcBot) {
    setDeleteError(null);
    setDeleteTarget(bot);
  }

  function closeDelete() {
    if (deleteMutation.isPending) return;
    setDeleteTarget(null);
    setDeleteError(null);
  }

  const formProfileMissing =
    form.driver_profile_key !== "" &&
    !profiles.some((profile) => profile.key === form.driver_profile_key);
  const roleHint = ROLE_OPTIONS.find((item) => item.value === form.role)?.desc ?? "";

  function skillSummary(skill: SdlcSkill): string {
    return `${skill.name || skill.key}（${skill.key}）`;
  }

  return (
    <section className="chat-page work-page bots-page">
      <aside className="chat-sidebar work-sidebar bots-sidebar">
        <div className="chat-sidebar-head">
          <button
            type="button"
            className="icon-btn new-session-btn"
            aria-label="新建 Bot"
            title="新建 Bot"
            onClick={openCreate}
          >
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M8 3.2v9.6M3.2 8h9.6" />
            </svg>
          </button>
          <span className="bots-sidebar-count">{bots.length} 个 Bot</span>
        </div>
        <div className="chat-session-list">
          {botsQuery.isLoading && <div className="work-list-empty">加载中…</div>}
          {botsQuery.isError && (
            <div className="work-list-empty bad">加载失败：{errorMessage(botsQuery.error)}</div>
          )}
          {bots.map((bot) => (
            <button
              key={bot.key}
              type="button"
              className={`chat-session-item work-list-item bots-list-item${bot.key === selectedKey ? " active" : ""}${bot.enabled ? "" : " is-disabled"}`}
              onClick={() => {
                setSelectedKey(bot.key);
                setActionError(null);
              }}
            >
              <div className="chat-session-title">{bot.name}</div>
              <div className="chat-session-meta">
                <span className={`work-dot ${bot.enabled ? "active" : ""}`} />
                <span>{roleLabel(bot.role)}</span>
                <span>·</span>
                <span>{bot.enabled ? "启用" : "停用"}</span>
              </div>
            </button>
          ))}
          {!botsQuery.isLoading && !botsQuery.isError && bots.length === 0 && (
            <div className="work-list-empty">还没有 Bot</div>
          )}
        </div>
      </aside>

      <div className="work-main">
        {!selectedBot && botsQuery.isLoading && (
          <div className="work-empty-page">
            <div className="work-empty-desc">加载 Bot 列表…</div>
          </div>
        )}
        {!selectedBot && botsQuery.isError && (
          <div className="work-empty-page">
            <div className="work-empty-title">加载失败</div>
            <div className="work-empty-desc bad">{errorMessage(botsQuery.error)}</div>
            <button type="button" className="btn" onClick={() => void botsQuery.refetch()}>
              重试
            </button>
          </div>
        )}
        {!selectedBot && !botsQuery.isLoading && !botsQuery.isError && (
          <div className="work-empty-page">
            <div className="work-empty-title">Bot 管理</div>
            <div className="work-empty-desc">还没有 Bot，创建一个来配置 SDLC 编排中的角色。</div>
            <button type="button" className="btn primary" onClick={openCreate}>
              新建 Bot
            </button>
          </div>
        )}
        {selectedBot && (
          <div className="work-detail bots-detail">
            <div className="work-head">
              <div className="work-head-main">
                <div className="work-badges">
                  <span className={`badge bots-role-badge ${roleTone(selectedBot.role)}`}>
                    {roleLabel(selectedBot.role)}
                  </span>
                  <span className={`badge ${selectedBot.enabled ? "active" : ""}`}>
                    {selectedBot.enabled ? "已启用" : "已停用"}
                  </span>
                  {isBuiltin(selectedBot.key) && <span className="badge">内置</span>}
                </div>
                <h1 className="work-title">{selectedBot.name}</h1>
                <div className="bots-subline">
                  <span className="bots-key">{selectedBot.key}</span>
                  <span>·</span>
                  <span>{selectedBot.driver_profile_key}</span>
                  {selectedBot.updated_at && (
                    <>
                      <span>·</span>
                      <span>更新于 {fmtDateTime(selectedBot.updated_at)}</span>
                    </>
                  )}
                </div>
                {selectedBot.description && (
                  <p className="work-desc">{selectedBot.description}</p>
                )}
              </div>
              <div className="work-actions">
                <button type="button" className="btn" onClick={() => openEdit(selectedBot)}>
                  编辑
                </button>
                <button
                  type="button"
                  className="btn"
                  disabled={toggleMutation.isPending}
                  onClick={() => toggleBot(selectedBot)}
                >
                  {toggleMutation.isPending
                    ? "处理中…"
                    : selectedBot.enabled
                      ? "停用"
                      : "启用"}
                </button>
                {!isBuiltin(selectedBot.key) && (
                  <button
                    type="button"
                    className="btn danger"
                    onClick={() => askDelete(selectedBot)}
                  >
                    删除
                  </button>
                )}
              </div>
            </div>

            {actionError && <div className="work-error-banner">{actionError}</div>}
            {isBuiltin(selectedBot.key) && (
              <div className="bots-note">内置 Bot 可编辑或停用，不能删除。</div>
            )}

            <div className="work-card">
              <div className="work-card-head">
                <div>
                  <h2>运行配置</h2>
                  <p className="work-card-desc">编排器按角色选用启用中的 Bot 派发任务。</p>
                </div>
              </div>
              <div className="bots-config-list">
                <div className="bots-config-row">
                  <span className="bots-config-label">角色</span>
                  <span className="bots-config-value">{roleLabel(selectedBot.role)}</span>
                </div>
                <div className="bots-config-row">
                  <span className="bots-config-label">驱动配置</span>
                  <span className="bots-config-value">
                    {selectedProfile
                      ? `${selectedProfile.name} · ${selectedProfile.driver}${selectedProfile.model ? ` / ${selectedProfile.model}` : ""}`
                      : selectedBot.driver_profile_key}
                  </span>
                </div>
                <div className="bots-config-row">
                  <span className="bots-config-label">可用工具</span>
                  <div className="bots-tools">
                    {(selectedBot.allowed_tools ?? []).length === 0 ? (
                      <span className="bots-muted">未配置</span>
                    ) : (
                      (selectedBot.allowed_tools ?? []).map((tool) => (
                        <span className="bots-tool" key={tool}>
                          {tool}
                        </span>
                      ))
                    )}
                  </div>
                </div>
                <div className="bots-config-row">
                  <span className="bots-config-label">绑定技能</span>
                  <div className="bots-tools">
                    {(selectedBot.skill_keys ?? []).length === 0 ? (
                      <span className="bots-muted">未绑定</span>
                    ) : (
                      (selectedBot.skill_keys ?? []).map((skillKey) => {
                        const skill = skillByKey.get(skillKey);
                        return (
                          <span
                            className="bots-tool"
                            key={skillKey}
                            title={skill?.description || skillKey}
                          >
                            {skill ? `${skill.name}（${skillKey}）` : skillKey}
                          </span>
                        );
                      })
                    )}
                  </div>
                </div>
                <div className="bots-config-row">
                  <span className="bots-config-label">调度状态</span>
                  <span className="bots-config-value">
                    {selectedBot.enabled
                      ? "已启用，可参与该角色的任务派发"
                      : "已停用，不会参与该角色的任务派发"}
                  </span>
                </div>
              </div>
            </div>

            <div className="work-card">
              <div className="work-card-head">
                <div>
                  <h2>系统提示词</h2>
                  <p className="work-card-desc">派发任务时与该 Bot 的角色上下文一起使用。</p>
                </div>
              </div>
              {selectedBot.system_prompt?.trim() ? (
                <pre className="work-pre bots-prompt">{selectedBot.system_prompt}</pre>
              ) : (
                <p className="work-card-desc">未配置系统提示词。</p>
              )}
            </div>
          </div>
        )}
      </div>

      {editor && (
        <div className="modal-overlay" onClick={closeEditor}>
          <form
            className="modal-content work-create-modal bots-editor-modal"
            onClick={(event) => event.stopPropagation()}
            onSubmit={submitForm}
          >
            <div className="bots-modal-head">
              <div>
                <h3>{editor.mode === "create" ? "新建 Bot" : "编辑 Bot"}</h3>
                <p className="work-card-desc">
                  {editor.mode === "create"
                    ? "创建后即可在角色调度中使用，Key 创建后不可修改。"
                    : `修改 ${form.key} 的角色配置，Key 不可修改。`}
                </p>
              </div>
            </div>
            {modalError && <div className="work-modal-error">{modalError}</div>}

            <div className="bots-form-row">
              <div className="modal-field">
                <label htmlFor="bot-key">Key</label>
                <input
                  id="bot-key"
                  className="input"
                  value={form.key}
                  disabled={editor.mode === "edit"}
                  placeholder="例如 security-reviewer"
                  autoComplete="off"
                  onChange={(event) => setForm({ ...form, key: event.target.value })}
                />
              </div>
              <div className="modal-field">
                <label htmlFor="bot-name">名称</label>
                <input
                  id="bot-name"
                  className="input"
                  value={form.name}
                  placeholder="例如 安全审查者"
                  onChange={(event) => setForm({ ...form, name: event.target.value })}
                />
              </div>
            </div>

            <div className="bots-form-row">
              <div className="modal-field">
                <label htmlFor="bot-role">角色</label>
                <select
                  id="bot-role"
                  className="work-select"
                  value={form.role}
                  onChange={(event) => setForm({ ...form, role: event.target.value })}
                >
                  {ROLE_OPTIONS.map((option) => (
                    <option key={option.value} value={option.value}>
                      {option.label}
                    </option>
                  ))}
                  {!ROLE_OPTIONS.some((option) => option.value === form.role) && (
                    <option value={form.role}>{form.role || "请选择"}</option>
                  )}
                </select>
                {roleHint && <div className="bots-field-hint">{roleHint}</div>}
              </div>
              <div className="modal-field">
                <label htmlFor="bot-profile">驱动配置</label>
                <select
                  id="bot-profile"
                  className="work-select"
                  value={form.driver_profile_key}
                  onChange={(event) =>
                    setForm({ ...form, driver_profile_key: event.target.value })
                  }
                >
                  {profiles.map((profile) => (
                    <option key={profile.key} value={profile.key}>
                      {profile.name}（{profile.driver}
                      {profile.model ? ` / ${profile.model}` : ""}）
                    </option>
                  ))}
                  {formProfileMissing && (
                    <option value={form.driver_profile_key}>
                      {form.driver_profile_key}（当前）
                    </option>
                  )}
                </select>
                {driversQuery.isError && (
                  <div className="bots-field-hint bad">
                    驱动配置加载失败：{errorMessage(driversQuery.error)}
                  </div>
                )}
              </div>
            </div>

            <div className="modal-field">
              <label htmlFor="bot-description">简介</label>
              <input
                id="bot-description"
                className="input"
                value={form.description}
                placeholder="说明这个 Bot 的职责边界"
                onChange={(event) => setForm({ ...form, description: event.target.value })}
              />
            </div>

            <div className="modal-field">
              <label htmlFor="bot-tools">可用工具</label>
              <input
                id="bot-tools"
                className="input"
                value={form.allowed_tools}
                placeholder="Read, Grep, Glob（逗号或空格分隔）"
                onChange={(event) => setForm({ ...form, allowed_tools: event.target.value })}
              />
              <div className="bots-field-hint">留空表示不声明工具范围。</div>
            </div>

            <div className="modal-field">
              <label htmlFor="bot-skills">绑定技能</label>
              <input
                id="bot-skills"
                className="input"
                value={form.skill_keys}
                placeholder="security-audit, code-review（技能 Key，逗号或空格分隔）"
                onChange={(event) => setForm({ ...form, skill_keys: event.target.value })}
              />
              <div className="bots-field-hint">
                留空表示不绑定技能。用 <code>silphium skill install</code> 安装后可在此绑定
                {skills.length > 0 ? `：${skills.map(skillSummary).join("、")}` : "。"}
              </div>
            </div>

            <div className="modal-field">
              <label htmlFor="bot-prompt">系统提示词</label>
              <textarea
                id="bot-prompt"
                className="work-textarea"
                rows={9}
                value={form.system_prompt}
                placeholder="约束该 Bot 的职责、输出格式与行为边界"
                onChange={(event) => setForm({ ...form, system_prompt: event.target.value })}
              />
            </div>

            <div className="modal-field">
              <label className="check bots-check">
                <input
                  type="checkbox"
                  checked={form.enabled}
                  onChange={(event) => setForm({ ...form, enabled: event.target.checked })}
                />
                <span>启用这个 Bot（停用后不会参与角色调度）</span>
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
                    ? "创建 Bot"
                    : "保存修改"}
              </button>
            </div>
          </form>
        </div>
      )}

      {deleteTarget && (
        <div className="modal-overlay" onClick={closeDelete}>
          <div
            className="modal-content work-create-modal bots-confirm-modal"
            onClick={(event) => event.stopPropagation()}
          >
            <h3>删除 Bot</h3>
            {deleteError && <div className="work-modal-error">{deleteError}</div>}
            <p className="bots-confirm-text">
              确定删除「{deleteTarget.name}」（{deleteTarget.key}）？删除后无法恢复，后续任务将无法再选择这个 Bot。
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
