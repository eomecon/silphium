import { useMutation, useQuery, useQueryClient, type UseMutationResult } from "@tanstack/react-query";
import { useDeferredValue, useEffect, useMemo, useState } from "react";
import { fmtDateTime } from "../constants";
import { listDirectory, type DirEntry } from "../api/chat";
import {
  classifySdlcIntent,
  createSdlcWorkItem,
  decideSdlcGate,
  getSdlcDetail,
  listSdlcDispatchEvents,
  listSdlcTemplates,
  listSdlcWorkItems,
  retrySdlcWorkItem,
  startSdlcWorkItem,
  cancelSdlcWorkItem,
  subscribeSdlcEvents,
  type SdlcArtifact,
  type SdlcDispatch,
  type SdlcDispatchEvent,
  type SdlcGate,
  type SdlcPromptVersion,
  type SdlcStageName,
  type SdlcStageRun,
  type SdlcWorkItem,
  type SdlcWorkItemDetail,
  type SdlcWorkItemType,
  type SdlcWorkflowTemplate,
} from "../api/sdlc";

const STAGE_LABELS: Record<string, string> = {
  requirement: "需求",
  design: "设计",
  implementation: "实现",
  review: "审查",
  test: "测试",
  release: "发布",
  done: "完成",
};

const FALLBACK_STAGES: Record<string, SdlcStageName[]> = {
  bugfix: ["requirement", "implementation", "review", "test", "release"],
  feature: ["requirement", "design", "implementation", "review", "test", "release"],
  maintenance: ["requirement", "implementation", "review"],
};

const ROLE_LABELS: Record<string, string> = {
  coordinator: "协调者",
  developer: "开发者",
  reviewer: "审查者",
  tester: "测试者",
};

const STATUS_LABELS: Record<string, string> = {
  open: "待开始",
  in_progress: "进行中",
  waiting_approval: "等待审批",
  blocked: "阻塞",
  done: "已完成",
  canceled: "已取消",
};

const RUN_STATUS_LABELS: Record<string, string> = {
  pending: "等待",
  running: "运行中",
  waiting_approval: "等待审批",
  completed: "已完成",
  failed: "失败",
  interrupted: "已中断",
  canceled: "已取消",
};

const DISPATCH_STATUS_LABELS: Record<string, string> = {
  running: "运行中",
  completed: "已完成",
  failed: "失败",
  canceled: "已取消",
  interrupted: "已中断",
  timeout: "超时",
};

const OUTCOME_LABELS: Record<string, string> = {
  pass: "通过",
  changes_requested: "要求修改",
  fail: "失败",
  rejected: "已拒绝",
  blocked: "阻塞",
};

function stageLabel(stage: string): string {
  return STAGE_LABELS[stage] ?? stage;
}

function roleLabel(role: string): string {
  return ROLE_LABELS[role] ?? role;
}

function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? status;
}

function dispatchStatusLabel(status: string): string {
  return DISPATCH_STATUS_LABELS[status] ?? status;
}

function typeLabel(type: SdlcWorkItemType | string): string {
  return type === "bugfix"
    ? "Bug 修复"
    : type === "feature"
      ? "新功能"
      : type === "maintenance"
        ? "知识库维护"
        : type;
}

function itemTone(status: string): string {
  switch (status) {
    case "in_progress":
      return "active";
    case "waiting_approval":
      return "warn";
    case "blocked":
      return "bad";
    case "done":
      return "good";
    default:
      return "";
  }
}

function runTone(run: SdlcStageRun): string {
  if (run.status === "running") return "active";
  if (run.status === "waiting_approval") return "warn";
  if (run.status === "failed") return "bad";
  if (run.status === "interrupted" || run.status === "canceled") return "warn";
  if (run.status === "completed") {
    if (run.outcome === "pass" || !run.outcome) return "good";
    if (run.outcome === "changes_requested" || run.outcome === "blocked") return "warn";
    return "bad";
  }
  return "";
}

function dispatchTone(status: string): string {
  switch (status) {
    case "running":
      return "active";
    case "completed":
      return "good";
    case "failed":
    case "timeout":
      return "bad";
    case "canceled":
    case "interrupted":
      return "warn";
    default:
      return "";
  }
}

function gateTone(status: string): string {
  switch (status) {
    case "pending":
      return "warn";
    case "approved":
      return "good";
    case "rejected":
      return "bad";
    default:
      return "";
  }
}

function runLabel(run: SdlcStageRun): string {
  if (run.status === "completed" && run.outcome) {
    return OUTCOME_LABELS[run.outcome] ?? run.outcome;
  }
  return RUN_STATUS_LABELS[run.status] ?? run.status;
}

function artifactKindLabel(kind: string): string {
  switch (kind) {
    case "git_diff":
      return "代码变更";
    case "stage_output":
      return "阶段输出";
    case "output_raw":
      return "原始输出";
    default:
      return kind;
  }
}

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}

function str(value: unknown): string {
  if (value === null || value === undefined) return "";
  return typeof value === "string" ? value : String(value);
}

export function WorkPage() {
  const queryClient = useQueryClient();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [selectedDispatchId, setSelectedDispatchId] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [newTitle, setNewTitle] = useState("");
  const [newDescription, setNewDescription] = useState("");
  const [newWorkspace, setNewWorkspace] = useState("");
  const [newType, setNewType] = useState<"" | SdlcWorkItemType>("");
  const [modalError, setModalError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [gateNote, setGateNote] = useState("");
  const [sseConnected, setSseConnected] = useState(true);

  const [showDirPicker, setShowDirPicker] = useState(false);
  const [dirInput, setDirInput] = useState("");
  const [browsePath, setBrowsePath] = useState("");
  const [dirEntries, setDirEntries] = useState<DirEntry[]>([]);
  const [dirError, setDirError] = useState<string | null>(null);
  const [dirLoading, setDirLoading] = useState(false);

  const itemsQuery = useQuery({
    queryKey: ["sdlc-work-items"],
    queryFn: listSdlcWorkItems,
    refetchOnWindowFocus: false,
    refetchInterval: 4000,
  });

  const templatesQuery = useQuery({
    queryKey: ["sdlc-templates"],
    queryFn: listSdlcTemplates,
    staleTime: 60000,
  });

  useEffect(() => {
    const items = itemsQuery.data;
    if (!items || items.length === 0) return;
    if (!selectedId || !items.some((item) => item.id === selectedId)) {
      setSelectedId(items[0]?.id ?? null);
    }
  }, [itemsQuery.data, selectedId]);

  useEffect(() => {
    setSelectedDispatchId(null);
    setGateNote("");
    setActionError(null);
    setSseConnected(true);
  }, [selectedId]);

  const detailQuery = useQuery({
    queryKey: ["sdlc-detail", selectedId],
    queryFn: () => getSdlcDetail(selectedId ?? ""),
    enabled: !!selectedId,
    refetchOnWindowFocus: false,
    refetchInterval: (query) => {
      const status = query.state.data?.work_item.status;
      return status === "in_progress" || status === "waiting_approval" || status === "open"
        ? 2500
        : false;
    },
  });

  const detail = detailQuery.data;

  useEffect(() => {
    if (!selectedId) return;
    return subscribeSdlcEvents(
      selectedId,
      (event) => {
        if (event.type === "dispatch_event") {
          const incoming = event.data as SdlcDispatchEvent | null;
          if (!incoming?.dispatch_id) return;
          queryClient.setQueryData<SdlcDispatchEvent[]>(
            ["sdlc-dispatch-events", incoming.dispatch_id],
            (old) => {
              const list = old ? [...old] : [];
              if (!list.some((item) => item.id === incoming.id)) {
                list.push(incoming);
              }
              list.sort((a, b) => a.seq - b.seq);
              return list;
            },
          );
          return;
        }
        void queryClient.invalidateQueries({ queryKey: ["sdlc-detail", selectedId] });
        void queryClient.invalidateQueries({ queryKey: ["sdlc-work-items"] });
      },
      setSseConnected,
    );
  }, [selectedId, queryClient]);

  useEffect(() => {
    const dispatches = detail?.dispatches;
    if (!dispatches || dispatches.length === 0) {
      setSelectedDispatchId(null);
      return;
    }
    if (!selectedDispatchId || !dispatches.some((item) => item.id === selectedDispatchId)) {
      setSelectedDispatchId(dispatches[dispatches.length - 1]?.id ?? null);
    }
  }, [detail?.dispatches, selectedDispatchId]);

  const selectedDispatch =
    detail?.dispatches.find((item) => item.id === selectedDispatchId) ?? null;

  const eventsQuery = useQuery({
    queryKey: ["sdlc-dispatch-events", selectedDispatchId],
    queryFn: () => listSdlcDispatchEvents(selectedDispatchId ?? ""),
    enabled: !!selectedDispatchId,
    refetchOnWindowFocus: false,
    refetchInterval: selectedDispatch?.status === "running" ? 2000 : false,
  });

  const intentText = `${newTitle.trim()}\n${newDescription.trim()}`.trim();
  const deferredIntentText = useDeferredValue(intentText);
  const intentQuery = useQuery({
    queryKey: ["sdlc-intent", deferredIntentText],
    queryFn: () => classifySdlcIntent(deferredIntentText),
    enabled: showCreate && deferredIntentText.length > 0,
    staleTime: 60000,
    retry: false,
  });

  const createMutation = useMutation({
    mutationFn: createSdlcWorkItem,
    onSuccess: async (item) => {
      setShowCreate(false);
      setNewTitle("");
      setNewDescription("");
      setNewWorkspace("");
      setNewType("");
      setModalError(null);
      setSelectedId(item.id);
      void queryClient.invalidateQueries({ queryKey: ["sdlc-work-items"] });
      try {
        await startSdlcWorkItem(item.id);
      } catch (err) {
        setActionError(errorMessage(err));
      }
      void queryClient.invalidateQueries({ queryKey: ["sdlc-work-items"] });
      void queryClient.invalidateQueries({ queryKey: ["sdlc-detail", item.id] });
    },
    onError: (err) => setModalError(errorMessage(err)),
  });

  const actionMutation = useMutation({
    mutationFn: async ({
      id,
      action,
    }: {
      id: string;
      action: "start" | "retry" | "cancel";
    }) => {
      if (action === "start") return startSdlcWorkItem(id);
      if (action === "retry") return retrySdlcWorkItem(id);
      return cancelSdlcWorkItem(id);
    },
    onSuccess: (item) => {
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: ["sdlc-detail", item.id] });
      void queryClient.invalidateQueries({ queryKey: ["sdlc-work-items"] });
    },
    onError: (err) => setActionError(errorMessage(err)),
  });

  const gateMutation = useMutation({
    mutationFn: ({
      gateId,
      approve,
      note,
    }: {
      gateId: string;
      approve: boolean;
      note: string;
    }) => decideSdlcGate(gateId, approve, note),
    onSuccess: () => {
      setGateNote("");
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: ["sdlc-detail", selectedId] });
      void queryClient.invalidateQueries({ queryKey: ["sdlc-work-items"] });
    },
    onError: (err) => setActionError(errorMessage(err)),
  });

  async function loadDirectory(path?: string) {
    setDirLoading(true);
    setDirError(null);
    try {
      const res = await listDirectory(path);
      setBrowsePath(res.path);
      setDirInput(res.path);
      setDirEntries(res.entries);
    } catch (err) {
      setDirError(errorMessage(err));
    } finally {
      setDirLoading(false);
    }
  }

  function openDirPicker(initial?: string) {
    setShowDirPicker(true);
    void loadDirectory(initial?.trim() || undefined);
  }

  function closeCreateModal() {
    if (createMutation.isPending) return;
    setShowCreate(false);
    setModalError(null);
  }

  function submitCreate() {
    if (!newTitle.trim() || !newWorkspace.trim() || createMutation.isPending) return;
    setModalError(null);
    createMutation.mutate({
      title: newTitle.trim(),
      description: newDescription.trim(),
      workspace: newWorkspace.trim(),
      type: newType || undefined,
    });
  }

  const directoryEntries = useMemo(
    () => dirEntries.filter((entry) => entry.is_dir),
    [dirEntries],
  );
  const pendingGates = detail?.gates.filter((gate) => gate.status === "pending") ?? [];
  const pendingGate = pendingGates[pendingGates.length - 1] ?? null;
  const promptVersion = useMemo(() => {
    if (!detail || !selectedDispatch?.prompt_version_id) return null;
    return (
      detail.prompt_versions.find((pv) => pv.id === selectedDispatch.prompt_version_id) ?? null
    );
  }, [detail, selectedDispatch?.prompt_version_id]);

  return (
    <section className="chat-page work-page">
      <aside className="chat-sidebar work-sidebar">
        <div className="chat-sidebar-head">
          <button
            type="button"
            className="icon-btn new-session-btn"
            aria-label="新建任务"
            title="新建任务"
            onClick={() => {
              setModalError(null);
              setShowCreate(true);
            }}
          >
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M8 3.2v9.6M3.2 8h9.6" />
            </svg>
          </button>
          {selectedId && (
            <span
              className={`work-sse ${sseConnected ? "ok" : "off"}`}
              title={sseConnected ? "实时事件已连接" : "实时事件重连中"}
            />
          )}
        </div>
        <div className="chat-session-list">
          {itemsQuery.isLoading && <div className="work-list-empty">加载中…</div>}
          {itemsQuery.isError && (
            <div className="work-list-empty bad">加载失败：{errorMessage(itemsQuery.error)}</div>
          )}
          {itemsQuery.data?.map((item) => (
            <button
              key={item.id}
              type="button"
              className={`chat-session-item work-list-item${item.id === selectedId ? " active" : ""}`}
              onClick={() => setSelectedId(item.id)}
            >
              <div className="chat-session-title">{item.title}</div>
              <div className="chat-session-meta">
                <span className={`work-dot ${itemTone(item.status)}`} />
                <span>{statusLabel(item.status)}</span>
                {item.status !== "done" && (
                  <>
                    <span>·</span>
                    <span>{stageLabel(item.current_stage)}</span>
                  </>
                )}
              </div>
            </button>
          ))}
          {!itemsQuery.isLoading && !itemsQuery.isError && itemsQuery.data?.length === 0 && (
            <div className="work-list-empty">还没有任务</div>
          )}
        </div>
      </aside>

      <div className="work-main">
        {!selectedId && (
          <div className="work-empty-page">
            <div className="work-empty-title">SDLC 任务</div>
            <div className="work-empty-desc">点击左上角 + 新建任务，由 qodercn 按阶段执行。</div>
          </div>
        )}
        {selectedId && detailQuery.isLoading && (
          <div className="work-empty-page">
            <div className="work-empty-desc">加载任务详情…</div>
          </div>
        )}
        {selectedId && detailQuery.isError && (
          <div className="work-empty-page">
            <div className="work-empty-desc bad">加载失败：{errorMessage(detailQuery.error)}</div>
          </div>
        )}
        {detail && (
          <WorkItemView
            detail={detail}
            template={templatesQuery.data?.find((t) => t.key === detail.work_item.workflow_key) ?? null}
            actionError={actionError}
            pendingGate={pendingGate}
            gateNote={gateNote}
            setGateNote={setGateNote}
            gateMutation={gateMutation}
            actionMutation={actionMutation}
            selectedDispatch={selectedDispatch}
            setSelectedDispatchId={setSelectedDispatchId}
            events={eventsQuery.data ?? []}
            eventsLoading={eventsQuery.isLoading}
            promptVersion={promptVersion}
          />
        )}
      </div>

      {showCreate && (
        <div className="modal-overlay" onClick={closeCreateModal}>
          <div
            className="modal-content work-create-modal"
            onClick={(event) => event.stopPropagation()}
          >
            <h3>新建任务</h3>
            {modalError && <div className="work-modal-error">{modalError}</div>}
            <div className="modal-field">
              <label htmlFor="work-new-title">标题</label>
              <input
                id="work-new-title"
                value={newTitle}
                autoFocus
                placeholder="例如：修复登录崩溃"
                onChange={(event) => setNewTitle(event.target.value)}
              />
            </div>
            <div className="modal-field">
              <label htmlFor="work-new-desc">描述</label>
              <textarea
                id="work-new-desc"
                className="work-textarea"
                rows={4}
                placeholder="说明问题、目标或验收要点"
                value={newDescription}
                onChange={(event) => setNewDescription(event.target.value)}
              />
            </div>
            <div className="modal-field">
              <label htmlFor="work-new-workspace">工作区目录</label>
              <div className="modal-path-input">
                <input
                  id="work-new-workspace"
                  value={newWorkspace}
                  placeholder="选择或输入代码目录"
                  onChange={(event) => setNewWorkspace(event.target.value)}
                />
                <button
                  type="button"
                  className="btn"
                  onClick={() => openDirPicker(newWorkspace)}
                >
                  浏览
                </button>
              </div>
            </div>
            <div className="modal-field">
              <label htmlFor="work-new-type">类型</label>
              <div className="work-intent-row">
                <select
                  id="work-new-type"
                  className="work-select"
                  value={newType}
                  onChange={(event) =>
                    setNewType(event.target.value as "" | SdlcWorkItemType)
                  }
                >
                  <option value="">
                    自动识别
                    {intentQuery.data ? `（${typeLabel(intentQuery.data.type)}）` : ""}
                  </option>
                  <option value="bugfix">Bug 修复</option>
                  <option value="feature">新功能</option>
                  <option value="maintenance">知识库维护</option>
                </select>
                {intentQuery.isFetching && <span className="muted small">识别中…</span>}
                {!intentQuery.isFetching && intentQuery.data && newType === "" && (
                  <span className="muted small">
                    置信度 {Math.round(intentQuery.data.confidence * 100)}%
                  </span>
                )}
              </div>
              <div className="hint">
                创建后立即开始，由 qodercn 按阶段执行；发布前会等待人工确认。
              </div>
            </div>
            <div className="modal-actions">
              <button type="button" className="btn" onClick={closeCreateModal}>
                取消
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={
                  createMutation.isPending || !newTitle.trim() || !newWorkspace.trim()
                }
                onClick={submitCreate}
              >
                {createMutation.isPending ? "创建中…" : "创建并开始"}
              </button>
            </div>
          </div>
        </div>
      )}

      {showDirPicker && (
        <div className="modal-overlay" onClick={() => setShowDirPicker(false)}>
          <div
            className="modal-content dir-picker"
            onClick={(event) => event.stopPropagation()}
          >
            <h3>选择工作区目录</h3>
            <div className="dir-picker-path">
              <input
                value={dirInput}
                placeholder="输入路径"
                onChange={(event) => setDirInput(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Enter") {
                    event.preventDefault();
                    void loadDirectory(dirInput.trim() || undefined);
                  }
                }}
              />
              <button
                type="button"
                className="btn small"
                onClick={() => void loadDirectory(dirInput.trim() || undefined)}
              >
                前往
              </button>
            </div>
            {dirError && <div className="work-modal-error">{dirError}</div>}
            <div className="dir-picker-list">
              {dirLoading && <div className="work-dir-empty">加载中…</div>}
              {!dirLoading && directoryEntries.length === 0 && (
                <div className="work-dir-empty">此目录没有子目录</div>
              )}
              {!dirLoading &&
                directoryEntries.map((entry) => (
                  <button
                    key={entry.path}
                    type="button"
                    className="dir-picker-item work-dir-entry"
                    onClick={() => {
                      if (entry.is_dir) void loadDirectory(entry.path);
                    }}
                  >
                    <svg viewBox="0 0 16 16" aria-hidden="true">
                      <path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h2.7l1.3 1.5h5A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5z" />
                    </svg>
                    <span>{entry.name}</span>
                  </button>
                ))}
            </div>
            <div className="modal-actions">
              <button type="button" className="btn" onClick={() => setShowDirPicker(false)}>
                取消
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={!browsePath}
                onClick={() => {
                  if (!browsePath) return;
                  setNewWorkspace(browsePath);
                  setShowDirPicker(false);
                }}
              >
                使用此目录
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}

interface WorkItemViewProps {
  detail: SdlcWorkItemDetail;
  template: SdlcWorkflowTemplate | null;
  actionError: string | null;
  pendingGate: SdlcGate | null;
  gateNote: string;
  setGateNote: (value: string) => void;
  gateMutation: UseMutationResult<SdlcGate, Error, { gateId: string; approve: boolean; note: string }>;
  actionMutation: UseMutationResult<
    SdlcWorkItem,
    Error,
    { id: string; action: "start" | "retry" | "cancel" }
  >;
  selectedDispatch: SdlcDispatch | null;
  setSelectedDispatchId: (id: string | null) => void;
  events: SdlcDispatchEvent[];
  eventsLoading: boolean;
  promptVersion: SdlcPromptVersion | null;
}

function WorkItemView({
  detail,
  template,
  actionError,
  pendingGate,
  gateNote,
  setGateNote,
  gateMutation,
  actionMutation,
  selectedDispatch,
  setSelectedDispatchId,
  events,
  eventsLoading,
  promptVersion,
}: WorkItemViewProps) {
  const item = detail.work_item;
  const stages = useMemo(() => {
    if (template?.workflow.stages?.length) {
      return template.workflow.stages.map((stage) => ({
        stage: stage.stage,
        name: stage.name,
      }));
    }
    const fallback = FALLBACK_STAGES[item.workflow_key] ?? FALLBACK_STAGES.bugfix ?? [];
    return fallback.map((stage) => ({ stage, name: stageLabel(stage) }));
  }, [template, item.workflow_key]);

  const latestByStage = useMemo(() => {
    const map = new Map<string, SdlcStageRun>();
    for (const run of detail.stage_runs) {
      map.set(run.stage, run);
    }
    return map;
  }, [detail.stage_runs]);

  const lastGate = detail.gates[detail.gates.length - 1] ?? null;
  const releaseRun = [...detail.stage_runs].reverse().find((run) => run.stage === "release") ?? null;

  return (
    <div className="work-detail">
      <div className="work-head">
        <div className="work-head-main">
          <div className="work-badges">
            <span className={`badge ${itemTone(item.status)}`}>{statusLabel(item.status)}</span>
            <span className="badge">{typeLabel(item.type)}</span>
            {item.intent_confidence ? (
              <span className="badge">
                意图 {Math.round(item.intent_confidence * 100)}%
              </span>
            ) : null}
            {item.workspace && (
              <span className="work-workspace" title={item.workspace}>
                {item.workspace}
              </span>
            )}
          </div>
          <h1 className="work-title">{item.title}</h1>
          {item.description && <p className="work-desc">{item.description}</p>}
        </div>
        <div className="work-actions">
          {item.status === "open" && (
            <button
              type="button"
              className="btn primary"
              disabled={actionMutation.isPending}
              onClick={() => actionMutation.mutate({ id: item.id, action: "start" })}
            >
              开始
            </button>
          )}
          {item.status === "blocked" && (
            <button
              type="button"
              className="btn primary"
              disabled={actionMutation.isPending}
              onClick={() => actionMutation.mutate({ id: item.id, action: "retry" })}
            >
              重试
            </button>
          )}
          {(item.status === "in_progress" ||
            item.status === "blocked" ||
            item.status === "waiting_approval") && (
            <button
              type="button"
              className="btn danger"
              disabled={actionMutation.isPending}
              onClick={() => actionMutation.mutate({ id: item.id, action: "cancel" })}
            >
              取消
            </button>
          )}
        </div>
      </div>

      {actionError && <div className="work-error-banner">{actionError}</div>}
      {item.error && <div className="work-error-banner">阻塞原因：{item.error}</div>}
      {item.summary && <div className="work-summary">{item.summary}</div>}

      <div className="work-pipeline" aria-label="阶段进度">
        {stages.map((stage) => {
          const run = latestByStage.get(stage.stage);
          const isCurrent = item.current_stage === stage.stage && item.status !== "done";
          let tone = "";
          if (isCurrent && item.status === "in_progress") tone = "active";
          else if (isCurrent && item.status === "waiting_approval") tone = "warn";
          else if (run) tone = runTone(run);
          if (item.status === "done") tone = "good";
          return (
            <div
              key={stage.stage}
              className={`work-stage ${tone}${isCurrent ? " current" : ""}`}
              title={run?.summary || stageLabel(stage.stage)}
            >
              <span className="work-stage-index">
                {item.status === "done" || tone === "good" ? "✓" : stageLabel(stage.stage)}
              </span>
              <span className="work-stage-label">{stageLabel(stage.stage)}</span>
              {run && run.attempt > 1 && (
                <span className="work-stage-attempt">#{run.attempt}</span>
              )}
            </div>
          );
        })}
      </div>

      {pendingGate && (
        <div className="work-card work-gate">
          <div className="work-card-head">
            <div>
              <h2>{pendingGate.title || "确认发布"}</h2>
              {pendingGate.description && (
                <p className="work-card-desc">{pendingGate.description}</p>
              )}
            </div>
            <span className="badge warn">等待审批</span>
          </div>
          {releaseRun?.summary && <div className="work-gate-summary">{releaseRun.summary}</div>}
          <textarea
            className="work-textarea work-gate-note"
            rows={2}
            placeholder="审批备注（拒绝时建议填写原因）"
            value={gateNote}
            onChange={(event) => setGateNote(event.target.value)}
          />
          <div className="work-gate-actions">
            <button
              type="button"
              className="btn danger"
              disabled={gateMutation.isPending}
              onClick={() =>
                gateMutation.mutate({ gateId: pendingGate.id, approve: false, note: gateNote })
              }
            >
              拒绝
            </button>
            <button
              type="button"
              className="btn primary"
              disabled={gateMutation.isPending}
              onClick={() =>
                gateMutation.mutate({ gateId: pendingGate.id, approve: true, note: gateNote })
              }
            >
              批准发布
            </button>
          </div>
        </div>
      )}

      {lastGate && lastGate.status !== "pending" && (
        <div className="work-card work-gate-history">
          <div className="work-card-head">
            <h2>审批记录</h2>
            <span className={`badge ${gateTone(lastGate.status)}`}>
              {lastGate.status === "approved" ? "已批准" : "已拒绝"}
            </span>
          </div>
          <div className="work-gate-history-row">
            <span>{fmtDateTime(lastGate.decided_at || lastGate.created_at)}</span>
            <span>{lastGate.decided_by || "user"}</span>
            {lastGate.decision_note && <span>{lastGate.decision_note}</span>}
          </div>
        </div>
      )}

      <div className="work-card">
        <div className="work-card-head">
          <h2>阶段执行</h2>
          <span className="work-count">{detail.stage_runs.length} 次运行</span>
        </div>
        {detail.stage_runs.length === 0 ? (
          <div className="work-empty">尚未开始</div>
        ) : (
          <div className="work-runs">
            {detail.stage_runs.map((run) => (
              <div key={run.id} className="work-run">
                <div className="work-run-head">
                  <span className={`badge ${runTone(run)}`}>{runLabel(run)}</span>
                  <strong>{stageLabel(run.stage)}</strong>
                  <span className="work-run-meta">
                    #{run.attempt} · {roleLabel(run.role)}
                  </span>
                  <span className="work-run-time">{fmtDateTime(run.created_at)}</span>
                </div>
                {run.summary && <div className="work-run-summary">{run.summary}</div>}
                {run.error && <div className="work-run-error">{run.error}</div>}
                {run.output && (
                  <details className="work-details">
                    <summary>阶段输出 JSON</summary>
                    <pre className="work-pre">{JSON.stringify(run.output, null, 2)}</pre>
                  </details>
                )}
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="work-card">
        <div className="work-card-head">
          <h2>派发追踪</h2>
          <span className="work-count">{detail.dispatches.length} 次派发</span>
        </div>
        {detail.dispatches.length === 0 ? (
          <div className="work-empty">暂无派发</div>
        ) : (
          <div className="work-dispatch-layout">
            <div className="work-dispatch-list">
              {detail.dispatches.map((dispatch) => {
                const run = detail.stage_runs.find((r) => r.id === dispatch.stage_run_id);
                return (
                  <button
                    key={dispatch.id}
                    type="button"
                    className={`work-dispatch-item${dispatch.id === selectedDispatch?.id ? " active" : ""}`}
                    onClick={() => setSelectedDispatchId(dispatch.id)}
                  >
                    <div className="work-dispatch-top">
                      <span className={`badge ${dispatchTone(dispatch.status)}`}>
                        {dispatchStatusLabel(dispatch.status)}
                      </span>
                      <span>{stageLabel(dispatch.stage)}</span>
                      {run && <span className="work-run-meta">#{run.attempt}</span>}
                    </div>
                    <div className="work-dispatch-meta">
                      {roleLabel(dispatch.bot_role)} · {dispatch.driver_key} ·{" "}
                      {fmtDateTime(dispatch.created_at)}
                    </div>
                    {dispatch.error && (
                      <div className="work-dispatch-error">{dispatch.error}</div>
                    )}
                  </button>
                );
              })}
            </div>
            <div className="work-dispatch-detail">
              {selectedDispatch ? (
                <>
                  <div className="work-dispatch-summary">
                    <div className="work-kv">
                      <span>会话</span>
                      <code>{selectedDispatch.session_id || "—"}</code>
                    </div>
                    <div className="work-kv">
                      <span>权限</span>
                      <code>{selectedDispatch.permission_mode || "—"}</code>
                    </div>
                    <div className="work-kv">
                      <span>模型</span>
                      <code>{selectedDispatch.model || "默认"}</code>
                    </div>
                    <div className="work-kv">
                      <span>提示词</span>
                      {selectedDispatch.prompt_version_id ? (
                        <code>
                          {promptVersion
                            ? `${promptVersion.template_key} v${promptVersion.version}`
                            : selectedDispatch.prompt_version_id}
                        </code>
                      ) : (
                        <span className="muted">—</span>
                      )}
                      {selectedDispatch.prompt_hash && (
                        <code title={selectedDispatch.prompt_hash}>
                          {selectedDispatch.prompt_hash.slice(0, 12)}
                        </code>
                      )}
                    </div>
                  </div>
                  <div className="work-trace">
                    {eventsLoading && events.length === 0 && (
                      <div className="work-empty">加载事件…</div>
                    )}
                    {events.map((event) => (
                      <TraceEvent key={event.id} event={event} />
                    ))}
                    {!eventsLoading && events.length === 0 && (
                      <div className="work-empty">暂无事件</div>
                    )}
                  </div>
                  {promptVersion && (
                    <details className="work-details">
                      <summary>
                        查看提示词快照（{promptVersion.template_key} v{promptVersion.version}）
                      </summary>
                      <pre className="work-pre work-prompt">{promptVersion.text}</pre>
                    </details>
                  )}
                </>
              ) : (
                <div className="work-empty">选择一个派发查看追踪</div>
              )}
            </div>
          </div>
        )}
      </div>

      <div className="work-card">
        <div className="work-card-head">
          <h2>产物与变更</h2>
          <span className="work-count">{detail.artifacts.length} 项</span>
        </div>
        {detail.artifacts.length === 0 ? (
          <div className="work-empty">暂无产物</div>
        ) : (
          <div className="work-artifacts">
            {detail.artifacts.map((artifact) => (
              <ArtifactItem key={artifact.id} artifact={artifact} />
            ))}
          </div>
        )}
      </div>

      {detail.inbox.length > 0 && (
        <div className="work-card">
          <div className="work-card-head">
            <h2>消息</h2>
            <span className="work-count">{detail.inbox.length} 条</span>
          </div>
          <div className="work-inbox">
            {detail.inbox.map((message) => (
              <div key={message.id} className="work-inbox-row">
                <div className="work-inbox-meta">
                  <span>
                    {message.from} → {message.to}
                  </span>
                  <span>{message.kind}</span>
                  <span>{fmtDateTime(message.created_at)}</span>
                </div>
                <div className="work-inbox-content">{message.content}</div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

function ArtifactItem({ artifact }: { artifact: SdlcArtifact }) {
  return (
    <details className="work-artifact">
      <summary>
        <span className="badge">{artifactKindLabel(artifact.kind)}</span>
        <span className="work-artifact-name">{artifact.name}</span>
        <span className="work-artifact-time">{fmtDateTime(artifact.created_at)}</span>
      </summary>
      {artifact.kind === "stage_output" && artifact.data ? (
        <div className="work-artifact-body">
          <OutputSummary data={artifact.data} />
          <details className="work-details">
            <summary>完整 JSON</summary>
            <pre className="work-pre">{JSON.stringify(artifact.data, null, 2)}</pre>
          </details>
        </div>
      ) : (
        <pre className="work-pre">{artifact.content || "(空)"}</pre>
      )}
    </details>
  );
}

function TraceEvent({ event }: { event: SdlcDispatchEvent }) {
  const payload = event.payload ?? {};
  const status = str(payload.status);
  switch (event.type) {
    case "run_started":
      return <div className="work-event muted">运行开始</div>;
    case "session":
      return (
        <div className="work-event muted">
          会话：<code>{str(payload.session_id)}</code>
        </div>
      );
    case "thinking":
      return <div className="work-event work-event-thinking">{str(payload.text)}</div>;
    case "text":
    case "text_delta":
      return <div className="work-event work-event-text">{str(payload.text)}</div>;
    case "tool_call":
      return (
        <div className="work-event work-event-tool">
          <div className="work-event-label">
            工具调用 · {str(payload.tool_name) || "tool"}
          </div>
          {payload.input ? (
            <pre className="work-pre work-pre-compact">
              {JSON.stringify(payload.input, null, 2)}
            </pre>
          ) : null}
        </div>
      );
    case "tool_result":
      return (
        <div className="work-event work-event-tool">
          <div className="work-event-label">
            工具结果{payload.tool_name ? ` · ${str(payload.tool_name)}` : ""}
          </div>
          <pre className="work-pre work-pre-compact">{str(payload.output)}</pre>
        </div>
      );
    case "error":
      return (
        <div className="work-event work-event-error">{str(payload.error) || "发生错误"}</div>
      );
    case "result":
    case "run_finished":
      return (
        <div className="work-event work-event-result">
          <span className={`badge ${dispatchTone(status)}`}>{status || event.type}</span>
          {str(payload.error) && (
            <span className="work-run-error">{str(payload.error)}</span>
          )}
        </div>
      );
    default:
      return (
        <div className="work-event">
          <div className="work-event-label">{event.type}</div>
          <pre className="work-pre work-pre-compact">{JSON.stringify(payload, null, 2)}</pre>
        </div>
      );
  }
}

function OutputSummary({ data }: { data: Record<string, unknown> }) {
  const stringLists: Array<[string, string]> = [
    ["acceptance_criteria", "验收标准"],
    ["scope", "范围"],
    ["plan", "计划"],
    ["files", "涉及文件"],
    ["risks", "风险"],
    ["changes", "变更"],
    ["verification", "验证"],
    ["notes", "发布说明"],
    ["checklist", "核对清单"],
  ];
  return (
    <div className="work-output-summary">
      {stringLists.map(([key, label]) => {
        const value = data[key];
        if (!Array.isArray(value) || value.length === 0) return null;
        return (
          <div key={key} className="work-output-row">
            <div className="work-output-label">{label}</div>
            <ul>
              {value.map((entry, index) => (
                <li key={index}>{str(entry)}</li>
              ))}
            </ul>
          </div>
        );
      })}
      {Array.isArray(data.findings) && data.findings.length > 0 && (
        <div className="work-output-row">
          <div className="work-output-label">审查发现</div>
          <ul>
            {(data.findings as Array<Record<string, unknown>>).map((finding, index) => (
              <li key={index}>
                [{str(finding.severity)}] {str(finding.file)}
                {finding.line ? `:${str(finding.line)}` : ""} — {str(finding.message)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {Array.isArray(data.checks) && data.checks.length > 0 && (
        <div className="work-output-row">
          <div className="work-output-label">测试检查</div>
          <ul>
            {(data.checks as Array<Record<string, unknown>>).map((check, index) => (
              <li key={index}>
                {check.passed ? "✓" : "✗"} {str(check.name)}
                {check.command ? ` · ${str(check.command)}` : ""}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
