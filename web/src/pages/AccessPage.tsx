import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useDeferredValue, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  approveAccessSession,
  cancelAccessSession,
  getAccessSession,
  getAccessSessionRecording,
  listAccessSessions,
  listAccessSessionEvents,
  listAccessTargets,
  rejectAccessSession,
  trustAccessSessionHostKey,
  type AccessEvent,
  type AccessHostKey,
  type AccessRecordingView,
  type AccessSession,
  type AccessTarget,
} from "../api/access";
import { useDocumentVisible } from "../components/Toasts";
import { fmtBytes, fmtDateTime } from "../constants";
import { PageHeader } from "../components/PageHeader";
import { Tooltip } from "../components/Tooltip";

type Tone = "" | "good" | "warn" | "bad" | "active";

interface LabelMeta {
  label: string;
  tone: Tone;
}

const EMPTY_SESSIONS: AccessSession[] = [];
const EMPTY_EVENTS: AccessEvent[] = [];
const EMPTY_TARGETS: AccessTarget[] = [];

const STATUS_OPTIONS = [
  { value: "", label: "全部" },
  { value: "waiting_approval", label: "待审批" },
  { value: "active", label: "活跃" },
  { value: "pending", label: "待处理" },
  { value: "failed", label: "失败" },
  { value: "denied", label: "已拒绝" },
  { value: "cancelled", label: "已取消" },
  { value: "interrupted", label: "已中断" },
  { value: "closed", label: "已结束" },
] as const;

type StatusFilter = (typeof STATUS_OPTIONS)[number]["value"];

const STATUS_META: Record<string, LabelMeta> = {
  pending: { label: "待处理", tone: "warn" },
  waiting_approval: { label: "待审批", tone: "warn" },
  active: { label: "活跃", tone: "active" },
  closed: { label: "已结束", tone: "good" },
  failed: { label: "失败", tone: "bad" },
  denied: { label: "已拒绝", tone: "bad" },
  cancelled: { label: "已取消", tone: "" },
  interrupted: { label: "已中断", tone: "warn" },
};

const EFFECT_META: Record<string, LabelMeta> = {
  read: { label: "只读", tone: "good" },
  write: { label: "写入", tone: "warn" },
  destructive: { label: "破坏性", tone: "bad" },
};

const STATUS_TIPS: Record<string, string> = {
  pending: "待处理：会话已创建，还没有开始执行",
  waiting_approval: "待审批：有人批准后才会执行",
  active: "活跃：会话正在执行",
  closed: "已结束：会话正常结束",
  failed: "失败：执行没有成功，原因见事件时间线",
  denied: "已拒绝：审批被拒绝，没有执行",
  cancelled: "已取消：执行前被取消",
  interrupted: "已中断：执行中途被打断",
};

const EFFECT_TIPS: Record<string, string> = {
  read: "只读：不改变数据",
  write: "写入：会修改数据",
  destructive: "破坏性：可能删除数据或不可逆",
};

const PROTOCOL_LABELS: Record<string, string> = {
  ssh: "SSH",
  postgres: "PostgreSQL",
  mysql: "MySQL",
  k8s: "Kubernetes",
};

const MODE_LABELS: Record<string, string> = {
  exec: "命令执行",
  shell: "交互终端",
  sftp: "文件传输",
  query: "数据库查询",
  k8s: "Kubernetes 操作",
};

const TARGET_KIND_LABELS: Record<string, string> = {
  ssh: "SSH 主机",
  db: "数据库",
  k8s: "Kubernetes",
};

const EVENT_META: Record<string, LabelMeta> = {
  "session.created": { label: "会话创建", tone: "active" },
  "session.authorized": { label: "授权通过", tone: "good" },
  "session.denied": { label: "策略拒绝", tone: "bad" },
  approval_requested: { label: "等待人工审批", tone: "warn" },
  approval_decided: { label: "审批已决定", tone: "good" },
  connected: { label: "已连接目标", tone: "good" },
  "host_key.untrusted": { label: "主机密钥未信任", tone: "warn" },
  "host_key.trusted": { label: "主机密钥已信任", tone: "good" },
  "command.started": { label: "命令开始", tone: "active" },
  "command.completed": { label: "命令完成", tone: "good" },
  "query.executed": { label: "查询已执行", tone: "active" },
  "k8s.executed": { label: "Kubernetes 操作已执行", tone: "active" },
  "file.transferred": { label: "文件已传输", tone: "active" },
  "session.closed": { label: "会话结束", tone: "good" },
  "session.failed": { label: "会话失败", tone: "bad" },
  "session.cancelled": { label: "会话取消", tone: "warn" },
  "session.interrupted": { label: "会话中断", tone: "warn" },
};

const ERROR_KIND_LABELS: Record<string, string> = {
  host_key_untrusted: "SSH 主机密钥尚未信任",
  host_key_mismatch: "SSH 主机密钥与已信任记录不匹配",
  host_key_rejected: "SSH 主机密钥已被拒绝",
  approval_required: "需要人工审批",
  approval_rejected: "审批已拒绝",
  denied: "策略拒绝",
  conflict: "状态冲突",
  connect_failed: "连接目标失败",
  exec_failed: "执行失败",
  output_limit: "输出超出限制",
  session_closed: "会话已关闭",
  unsupported_protocol: "不支持的协议",
  internal: "内部错误",
};

const RECORDING_KEY_LABELS: Record<string, string> = {
  session_key: "会话",
  target_key: "目标",
  account_key: "账号",
  effect: "效果",
  command: "命令",
  argv: "参数",
};

type DialogAction = "approve" | "reject" | "cancel" | "trust";

interface AccessDialog {
  action: DialogAction;
  session: AccessSession;
}

interface ActionVars {
  action: DialogAction;
  key: string;
  text: string;
}

interface DialogMeta {
  title: string;
  description: string;
  fieldLabel: string;
  placeholder: string;
  confirm: string;
  danger: boolean;
}

const DIALOG_META: Record<DialogAction, DialogMeta> = {
  approve: {
    title: "批准访问请求",
    description: "批准后会话将立即连接目标并继续执行本次操作，审批意见会写入审计事件。",
    fieldLabel: "审批备注（可选）",
    placeholder: "例如：已确认为本次变更窗口内的操作",
    confirm: "批准",
    danger: false,
  },
  reject: {
    title: "拒绝访问请求",
    description: "拒绝后会阻止本次连接，并将会话记录为已拒绝。",
    fieldLabel: "拒绝原因（可选）",
    placeholder: "例如：命令与变更单不符",
    confirm: "拒绝",
    danger: true,
  },
  cancel: {
    title: "取消访问会话",
    description: "取消会终止等待或正在执行的会话，已产生的审计记录和录像仍会保留。",
    fieldLabel: "取消原因（可选）",
    placeholder: "例如：操作已不再需要",
    confirm: "取消会话",
    danger: true,
  },
  trust: {
    title: "信任 SSH 主机密钥",
    description: "确认指纹属于目标主机后才会建立信任，后续连接会使用该主机密钥校验目标身份。",
    fieldLabel: "",
    placeholder: "",
    confirm: "信任密钥",
    danger: false,
  },
};

const DIALOG_DONE: Record<DialogAction, string> = {
  approve: "已批准访问请求，会话将继续执行。",
  reject: "已拒绝访问请求。",
  cancel: "已提交取消请求。",
  trust: "已信任主机密钥，可以重新发起连接。",
};

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function labelFrom(labels: Record<string, string>, value: string | undefined): string {
  if (!value) return "—";
  return labels[value] ?? value;
}

function statusMeta(status: string): LabelMeta {
  return STATUS_META[status] ?? { label: status || "未知", tone: "" };
}

function effectMeta(effect: string): LabelMeta {
  return EFFECT_META[effect] ?? { label: effect || "未知", tone: "" };
}

function eventMeta(kind: string): LabelMeta {
  return EVENT_META[kind] ?? { label: kind || "事件", tone: "" };
}

function errorKindLabel(kind: string | undefined): string {
  if (!kind) return "执行异常";
  return ERROR_KIND_LABELS[kind] ?? kind;
}

function badgeClass(tone: Tone): string {
  return tone ? `badge ${tone}` : "badge";
}

function payloadString(payload: Record<string, unknown> | undefined, key: string): string {
  const value = payload?.[key];
  return typeof value === "string" ? value : "";
}

function targetInfo(key: string, target?: AccessTarget): { label: string; detail: string } {
  const label = target?.name?.trim() || target?.key || key;
  const parts: string[] = [];
  if (target?.kind) parts.push(labelFrom(TARGET_KIND_LABELS, target.kind));
  if (target?.address) {
    parts.push(target.port ? `${target.address}:${target.port}` : target.address);
  }
  if (target?.database) parts.push(target.database);
  if (target?.gateway_key) parts.push(`gateway ${target.gateway_key}`);
  return { label, detail: parts.join(" · ") };
}

function sessionOperation(session: AccessSession): string {
  const command = session.command?.trim();
  if (command) return command;
  return `${labelFrom(MODE_LABELS, session.mode)} · ${labelFrom(PROTOCOL_LABELS, session.protocol)}`;
}

function canCancelSession(status: string): boolean {
  return status === "pending" || status === "active";
}

function isLiveStatus(status: string): boolean {
  return status === "pending" || status === "waiting_approval" || status === "active";
}

function formatDuration(session: AccessSession): string {
  const startRaw = session.started_at || session.created_at;
  const start = new Date(startRaw).getTime();
  if (Number.isNaN(start)) return "—";
  let end = Number.NaN;
  if (session.ended_at) {
    end = new Date(session.ended_at).getTime();
  } else if (isLiveStatus(session.status)) {
    end = Date.now();
  }
  if (!Number.isFinite(end) || end < start) return "—";
  const ms = end - start;
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} 秒`;
  const minutes = Math.floor(ms / 60000);
  const seconds = Math.round((ms % 60000) / 1000);
  return `${minutes} 分 ${seconds} 秒`;
}

function textValue(value: unknown): string {
  if (typeof value === "string") return value;
  if (value === null || value === undefined) return "";
  const text = JSON.stringify(value, null, 2);
  return text ?? String(value);
}

function recordingValue(value: unknown): string {
  if (Array.isArray(value)) {
    return value
      .map((item) => (typeof item === "string" ? item : (JSON.stringify(item) ?? String(item))))
      .join(" ");
  }
  return textValue(value);
}

type RecordingFrame = Record<string, unknown>;

function parseRecordingFrames(content: string): RecordingFrame[] | null {
  const lines = content.split(/\r?\n/).filter((line) => line.trim() !== "");
  const frames: RecordingFrame[] = [];
  for (const line of lines) {
    try {
      const parsed: unknown = JSON.parse(line);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
      frames.push(parsed as RecordingFrame);
    } catch {
      return null;
    }
  }
  return frames;
}

function runDialogAction({ action, key, text }: ActionVars): Promise<AccessSession | AccessHostKey> {
  switch (action) {
    case "approve":
      return approveAccessSession(key, text.trim());
    case "reject":
      return rejectAccessSession(key, text.trim());
    case "cancel":
      return cancelAccessSession(key, text.trim());
    case "trust":
      return trustAccessSessionHostKey(key);
  }
  throw new Error("未知的会话操作");
}

function SessionItem({
  session,
  target,
  selected,
  onSelect,
}: {
  session: AccessSession;
  target?: AccessTarget;
  selected: boolean;
  onSelect: (key: string) => void;
}) {
  const status = statusMeta(session.status);
  const info = targetInfo(session.target_key, target);
  return (
    <button
      type="button"
      className={"access-item" + (selected ? " active" : "")}
      aria-pressed={selected}
      onClick={() => onSelect(session.key)}
    >
      <div className="access-item-head">
        <Tooltip content={`${info.label} · ${session.target_key}`} focusable={false}>
          <span className="access-item-target">{info.label}</span>
        </Tooltip>
        <Tooltip content={STATUS_TIPS[session.status] ?? status.label} focusable={false}>
          <span className={badgeClass(status.tone)}>{status.label}</span>
        </Tooltip>
      </div>
      <div className="access-item-cmd">{sessionOperation(session)}</div>
      <div className="access-item-meta">
        <Tooltip
          content={`协议 / 模式：${labelFrom(PROTOCOL_LABELS, session.protocol)} / ${labelFrom(MODE_LABELS, session.mode)}`}
          focusable={false}
        >
          <span>{labelFrom(PROTOCOL_LABELS, session.protocol)}</span>
        </Tooltip>
        <span>·</span>
        <span>{session.actor || "—"}</span>
        <span>·</span>
        <span>{fmtDateTime(session.created_at)}</span>
      </div>
    </button>
  );
}

function RecordingContent({ content }: { content: string }) {
  const frames = useMemo(() => parseRecordingFrames(content), [content]);
  if (frames === null) {
    return <pre className="access-pre">{content || "（空录像）"}</pre>;
  }
  if (frames.length === 0) {
    return <div className="access-muted">录像内容为空。</div>;
  }
  return (
    <div className="access-frames">
      {frames.map((frame, index) => {
        const kind = typeof frame.kind === "string" ? frame.kind : "";
        if (kind === "meta") {
          const entries = Object.entries(frame).filter(([field]) => field !== "kind");
          return (
            <div className="access-frame" key={`${index}-meta`}>
              <div className="access-frame-head">
                <span className="access-frame-kind">元数据</span>
                <span className="access-frame-meta">meta</span>
              </div>
              <dl className="kv-grid access-frame-kv">
                {entries.map(([field, value]) => (
                  <Fragment key={field}>
                    <dt>{RECORDING_KEY_LABELS[field] ?? field}</dt>
                    <dd>
                      <code>{recordingValue(value)}</code>
                    </dd>
                  </Fragment>
                ))}
              </dl>
            </div>
          );
        }
        if (kind === "input" || kind === "output") {
          const stream = typeof frame.stream === "string" ? frame.stream : "";
          const data = typeof frame.data === "string" ? frame.data : textValue(frame.data);
          const label =
            kind === "input" ? "标准输入" : stream === "stderr" ? "标准错误" : "标准输出";
          const tone: Tone = kind === "output" && stream === "stderr" ? "warn" : "";
          return (
            <div className="access-frame" key={`${index}-${kind}`}>
              <div className="access-frame-head">
                <span className={`access-frame-kind${tone ? ` ${tone}` : ""}`}>{label}</span>
                <span className="access-frame-meta">
                  {[stream, data ? `${data.length} 字符` : ""].filter(Boolean).join(" · ")}
                </span>
              </div>
              {data && <pre className="access-pre">{data}</pre>}
            </div>
          );
        }
        if (kind === "exit") {
          const exitCode = typeof frame.exit_code === "number" ? frame.exit_code : null;
          const errorKind = typeof frame.error_kind === "string" ? frame.error_kind : "";
          const truncated = frame.truncated === true;
          const tone: Tone = exitCode === null ? "" : exitCode === 0 && !errorKind ? "good" : "bad";
          const meta = [
            exitCode !== null ? `exit ${exitCode}` : "",
            errorKind ? errorKindLabel(errorKind) : "",
            truncated ? "已截断" : "",
          ]
            .filter(Boolean)
            .join(" · ");
          return (
            <div className="access-frame" key={`${index}-exit`}>
              <div className="access-frame-head">
                <span className={`access-frame-kind${tone ? ` ${tone}` : ""}`}>退出</span>
                <span className="access-frame-meta">{meta || "—"}</span>
              </div>
            </div>
          );
        }
        return (
          <div className="access-frame" key={`${index}-${kind || "frame"}`}>
            <div className="access-frame-head">
              <span className="access-frame-kind">{kind || "帧"}</span>
            </div>
            <pre className="access-pre">{JSON.stringify(frame, null, 2)}</pre>
          </div>
        );
      })}
    </div>
  );
}

export function AccessPage() {
  const visible = useDocumentVisible();
  const queryClient = useQueryClient();
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("");
  const [searchInput, setSearchInput] = useState("");
  const search = useDeferredValue(searchInput.trim().toLowerCase());
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [recordingOpenKey, setRecordingOpenKey] = useState<string | null>(null);
  const [dialog, setDialog] = useState<AccessDialog | null>(null);
  const [dialogText, setDialogText] = useState("");
  const [actionNotice, setActionNotice] = useState("");

  const sessionsQuery = useQuery({
    queryKey: ["access-sessions"],
    queryFn: () => listAccessSessions({ limit: 200 }),
    refetchInterval: visible ? 3000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const targetsQuery = useQuery({
    queryKey: ["access-targets"],
    queryFn: listAccessTargets,
    staleTime: 60000,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const sessions = sessionsQuery.data ?? EMPTY_SESSIONS;
  const targets = targetsQuery.data ?? EMPTY_TARGETS;

  const targetsByKey = useMemo(() => {
    const map = new Map<string, AccessTarget>();
    for (const target of targets) map.set(target.key, target);
    return map;
  }, [targets]);

  const searchFiltered = useMemo(() => {
    const terms = search ? search.split(/\s+/).filter(Boolean) : [];
    if (terms.length === 0) return sessions;
    return sessions.filter((session) => {
      const info = targetInfo(session.target_key, targetsByKey.get(session.target_key));
      const haystack = [
        session.key,
        session.target_key,
        info.label,
        info.detail,
        session.actor ?? "",
        session.account_key ?? "",
        session.command ?? "",
        session.protocol,
        session.mode,
        session.status,
        session.error_kind ?? "",
        session.error ?? "",
        session.trace_session ?? "",
        session.trace_turn ?? "",
        session.trace_run ?? "",
        session.trace_step ?? "",
      ]
        .join("\n")
        .toLowerCase();
      return terms.every((term) => haystack.includes(term));
    });
  }, [sessions, search, targetsByKey]);

  const statusCounts = useMemo(() => {
    const counts: Record<string, number> = {};
    for (const session of searchFiltered) {
      counts[session.status] = (counts[session.status] ?? 0) + 1;
    }
    return counts;
  }, [searchFiltered]);

  const filtered = useMemo(() => {
    if (!statusFilter) return searchFiltered;
    return searchFiltered.filter((session) => session.status === statusFilter);
  }, [searchFiltered, statusFilter]);

  useEffect(() => {
    if (selectedKey !== null) return;
    const first = filtered[0];
    if (first) setSelectedKey(first.key);
  }, [filtered, selectedKey]);

  const selectedFromList = useMemo(
    () => sessions.find((session) => session.key === selectedKey) ?? null,
    [sessions, selectedKey],
  );

  const detailQuery = useQuery({
    queryKey: ["access-session", selectedKey],
    queryFn: () => getAccessSession(selectedKey ?? ""),
    enabled: selectedKey !== null,
    refetchInterval: visible && selectedKey !== null ? 2000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const eventsQuery = useQuery({
    queryKey: ["access-session-events", selectedKey],
    queryFn: () => listAccessSessionEvents(selectedKey ?? ""),
    enabled: selectedKey !== null,
    refetchInterval: visible && selectedKey !== null ? 3000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const recordingQuery = useQuery({
    queryKey: ["access-session-recording", selectedKey],
    queryFn: () => getAccessSessionRecording(selectedKey ?? ""),
    enabled: selectedKey !== null && recordingOpenKey === selectedKey,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const selected = detailQuery.data ?? selectedFromList;
  const events = eventsQuery.data ?? EMPTY_EVENTS;

  const hostKeyEvent = useMemo(
    () => events.findLast((event) => event.kind === "host_key.untrusted") ?? null,
    [events],
  );
  const hostKeyTrusted = events.some((event) => event.kind === "host_key.trusted");
  const hostKeyStatus = payloadString(hostKeyEvent?.payload, "host_key_status");
  const canTrustHostKey =
    selected !== null &&
    !hostKeyTrusted &&
    (hostKeyStatus === "pending" ||
      (hostKeyStatus === "" && selected.error_kind === "host_key_untrusted"));

  const hostKeyAddress =
    selected?.host_key_address || payloadString(hostKeyEvent?.payload, "address") || "";
  const hostKeyFingerprint =
    selected?.host_key_fingerprint || payloadString(hostKeyEvent?.payload, "fingerprint") || "";
  const hostKeyAlgorithm = payloadString(hostKeyEvent?.payload, "algorithm");

  const actionMutation = useMutation<AccessSession | AccessHostKey, Error, ActionVars>({
    mutationFn: runDialogAction,
    onSuccess: (_result, vars) => {
      setDialog(null);
      setDialogText("");
      setActionNotice(DIALOG_DONE[vars.action]);
      void queryClient.invalidateQueries({ queryKey: ["access-sessions"] });
      void queryClient.invalidateQueries({ queryKey: ["access-session", vars.key] });
      void queryClient.invalidateQueries({ queryKey: ["access-session-events", vars.key] });
      void queryClient.invalidateQueries({ queryKey: ["access-session-recording", vars.key] });
    },
  });

  const actionError = actionMutation.isError ? errorMessage(actionMutation.error) : "";

  function selectSession(key: string) {
    setSelectedKey(key);
    setRecordingOpenKey(null);
    setActionNotice("");
    actionMutation.reset();
  }

  function clearFilters() {
    setSearchInput("");
    setStatusFilter("");
  }

  function refresh() {
    void sessionsQuery.refetch();
    if (selectedKey !== null) {
      void detailQuery.refetch();
      void eventsQuery.refetch();
      if (recordingOpenKey === selectedKey) void recordingQuery.refetch();
    }
  }

  function openDialog(action: DialogAction, session: AccessSession) {
    setDialogText("");
    setActionNotice("");
    actionMutation.reset();
    setDialog({ action, session });
  }

  function closeDialog() {
    if (actionMutation.isPending) return;
    setDialog(null);
    setDialogText("");
    actionMutation.reset();
  }

  function submitDialog(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!dialog || actionMutation.isPending) return;
    actionMutation.mutate({ action: dialog.action, key: dialog.session.key, text: dialogText });
  }

  const target = selected ? targetInfo(selected.target_key, targetsByKey.get(selected.target_key)) : null;
  const status = selected ? statusMeta(selected.status) : null;
  const effect = selected ? effectMeta(selected.effect) : null;
  const traceText = selected
    ? [
        selected.trace_session ? `会话 ${selected.trace_session}` : "",
        selected.trace_turn ? `轮次 ${selected.trace_turn}` : "",
        selected.trace_run ? `运行 ${selected.trace_run}` : "",
        selected.trace_step ? `步骤 ${selected.trace_step}` : "",
      ]
        .filter((part) => part !== "")
        .join(" · ")
    : "";
  const hostKeyRelated = Boolean(selected?.error_kind?.startsWith("host_key"));

  const dialogMeta = dialog ? DIALOG_META[dialog.action] : null;
  const dialogHostKeyEvent =
    dialog && dialog.session.key === selectedKey ? hostKeyEvent : null;
  const trustAddress = dialog
    ? dialog.session.host_key_address || payloadString(dialogHostKeyEvent?.payload, "address")
    : "";
  const trustFingerprint = dialog
    ? dialog.session.host_key_fingerprint || payloadString(dialogHostKeyEvent?.payload, "fingerprint")
    : "";
  const trustAlgorithm = dialog ? payloadString(dialogHostKeyEvent?.payload, "algorithm") : "";

  return (
    <section className="page access-page">
      <PageHeader
        title="访问观测"
        desc={<>
            所有经代理执行的 SSH、数据库与 Kubernetes 操作都会在此留存会话、事件和加密录像；审批、取消与主机密钥信任也从这里完成。
        </>}
        right={
          <>
            {sessionsQuery.isFetching
              ? "刷新中…"
              : sessionsQuery.dataUpdatedAt
                ? `更新于 ${fmtDateTime(sessionsQuery.dataUpdatedAt)}`
                : "—"}
            <div>
              <button className="btn small" type="button" onClick={refresh}>
                刷新
              </button>
            </div>
          </>
        }
      />

      <div className="access-toolbar">
        <input
          className="input access-search"
          type="search"
          value={searchInput}
          placeholder="搜索会话、目标、发起人、命令、Trace…"
          aria-label="搜索访问会话"
          onChange={(event) => setSearchInput(event.target.value)}
        />
        <div className="access-toolbar-meta">
          {filtered.length} / {sessions.length} 个会话
        </div>
      </div>

      <div className="access-status-filters" role="group" aria-label="按会话状态筛选">
        {STATUS_OPTIONS.map((option) => {
          const count = option.value ? statusCounts[option.value] ?? 0 : searchFiltered.length;
          const active = statusFilter === option.value;
          return (
            <button
              key={option.value || "all"}
              type="button"
              className={"access-filter" + (active ? " active" : "")}
              aria-pressed={active}
              onClick={() => setStatusFilter(option.value)}
            >
              {option.label}
              <span>{count}</span>
            </button>
          );
        })}
      </div>

      {sessionsQuery.isError && (
        <div className="notice" role="alert">
          <span>{`加载访问会话失败：${errorMessage(sessionsQuery.error)}`}</span>
          <button className="btn small" type="button" onClick={() => void sessionsQuery.refetch()}>
            重试
          </button>
        </div>
      )}

      {actionNotice && (
        <div className="access-success" role="status">
          {actionNotice}
        </div>
      )}

      <div className="access-layout">
        <aside className="access-list-panel" aria-label="会话列表">
          <div className="access-list-head">
            <span>会话</span>
            <span>{filtered.length} 个</span>
          </div>
          {sessionsQuery.isLoading && sessions.length === 0 ? (
            <div className="empty-state">
              <h3>加载会话中…</h3>
            </div>
          ) : filtered.length === 0 ? (
            <div className="empty-state">
              <h3>{sessions.length === 0 ? "暂无访问会话" : "没有匹配的会话"}</h3>
              <p>
                {sessions.length === 0
                  ? "当 Agent 或你通过 Access Broker 执行 SSH、数据库或 Kubernetes 操作后，会话会出现在这里。"
                  : "调整搜索词或状态筛选后再试。"}
              </p>
              {sessions.length > 0 && (
                <button className="btn small" type="button" onClick={clearFilters}>
                  清除筛选
                </button>
              )}
            </div>
          ) : (
            <div className="access-list">
              {filtered.map((session) => (
                <SessionItem
                  key={session.key}
                  session={session}
                  target={targetsByKey.get(session.target_key)}
                  selected={session.key === selectedKey}
                  onSelect={selectSession}
                />
              ))}
            </div>
          )}
        </aside>

        <section className="access-detail-card" aria-label="会话详情">
          {!selected || !target || !status || !effect ? (
            <div className="empty-state">
              <h3>选择一个会话</h3>
              <p>从左侧列表选择会话以查看执行详情、事件时间线和加密录像。</p>
            </div>
          ) : (
            <>
              <div className="access-detail-head">
                <div className="access-detail-title-wrap">
                  <div className="access-detail-title">
                    <h2>{target.label}</h2>
                    <Tooltip content={STATUS_TIPS[selected.status] ?? status.label}>
                      <span className={badgeClass(status.tone)}>{status.label}</span>
                    </Tooltip>
                    <Tooltip content={EFFECT_TIPS[selected.effect] ?? effect.label}>
                      <span className={badgeClass(effect.tone)}>{effect.label}</span>
                    </Tooltip>
                    {selected.truncated && (
                      <Tooltip content="输出超过展示上限：这里只显示前一部分，完整记录见会话录像与事件时间线">
                        <span className="badge warn">输出已截断</span>
                      </Tooltip>
                    )}
                  </div>
                  <div className="access-detail-sub">
                    <code>{selected.key}</code>
                    {target.detail && (
                      <>
                        <span>·</span>
                        <span>{target.detail}</span>
                      </>
                    )}
                    <span>·</span>
                    <span>
                      {labelFrom(PROTOCOL_LABELS, selected.protocol)} /{" "}
                      {labelFrom(MODE_LABELS, selected.mode)}
                    </span>
                  </div>
                </div>
                <div className="access-actions">
                  {selected.status === "waiting_approval" && (
                    <>
                      <button
                        className="btn small primary"
                        type="button"
                        onClick={() => openDialog("approve", selected)}
                      >
                        批准
                      </button>
                      <button
                        className="btn small danger"
                        type="button"
                        onClick={() => openDialog("reject", selected)}
                      >
                        拒绝
                      </button>
                    </>
                  )}
                  {canCancelSession(selected.status) && (
                    <button
                      className="btn small danger"
                      type="button"
                      onClick={() => openDialog("cancel", selected)}
                    >
                      取消会话
                    </button>
                  )}
                </div>
              </div>

              {detailQuery.isError && (
                <div className="notice" role="alert">
                  <span>{`刷新会话详情失败：${errorMessage(detailQuery.error)}`}</span>
                  <button
                    className="btn small"
                    type="button"
                    onClick={() => void detailQuery.refetch()}
                  >
                    重试
                  </button>
                </div>
              )}

              <section className="access-section">
                <div className="access-section-head">
                  <h3 className="access-section-title">命令 / 操作</h3>
                </div>
                {selected.command ? (
                  <pre className="access-command">{selected.command}</pre>
                ) : (
                  <div className="access-muted">未记录命令内容。</div>
                )}
              </section>

              {selected.error && (
                <div className={"access-alert" + (hostKeyRelated ? "" : " bad")} role="status">
                  <div className="access-alert-body">
                    <div className="access-alert-title">
                      <span>{errorKindLabel(selected.error_kind)}</span>
                      {hostKeyRelated && hostKeyTrusted && (
                        <span className="badge good">主机密钥已信任</span>
                      )}
                    </div>
                    <div className="access-alert-text">{selected.error}</div>
                    {hostKeyAddress && (
                      <div className="access-alert-text">
                        地址 <code>{hostKeyAddress}</code>
                      </div>
                    )}
                    {hostKeyFingerprint && (
                      <div className="access-alert-text">
                        指纹 <code>{hostKeyFingerprint}</code>
                      </div>
                    )}
                  </div>
                  {canTrustHostKey && (
                    <button
                      className="btn small primary"
                      type="button"
                      onClick={() => openDialog("trust", selected)}
                    >
                      信任主机密钥
                    </button>
                  )}
                </div>
              )}

              <section className="access-section">
                <div className="access-section-head">
                  <h3 className="access-section-title">会话信息</h3>
                </div>
                <dl className="kv-grid access-kv">
                  <dt>目标</dt>
                  <dd>
                    <div>{target.label}</div>
                    <div className="access-kv-sub">
                      {selected.target_key}
                      {target.detail ? ` · ${target.detail}` : ""}
                    </div>
                  </dd>
                  <dt>账号</dt>
                  <dd>
                    <code>{selected.account_key || "—"}</code>
                  </dd>
                  <dt>发起人</dt>
                  <dd>{selected.actor || "—"}</dd>
                  <dt>协议 / 模式</dt>
                  <dd>
                    {labelFrom(PROTOCOL_LABELS, selected.protocol)} /{" "}
                    {labelFrom(MODE_LABELS, selected.mode)}
                  </dd>
                  <dt>策略 Profile</dt>
                  <dd>
                    <code>{selected.profile_key || "—"}</code>
                  </dd>
                  <dt>创建时间</dt>
                  <dd>{fmtDateTime(selected.created_at)}</dd>
                  <dt>开始时间</dt>
                  <dd>{selected.started_at ? fmtDateTime(selected.started_at) : "—"}</dd>
                  <dt>结束时间</dt>
                  <dd>{selected.ended_at ? fmtDateTime(selected.ended_at) : "—"}</dd>
                  <dt>耗时</dt>
                  <dd>{formatDuration(selected)}</dd>
                  <dt>退出码</dt>
                  <dd>{selected.ended_at ? selected.exit_code : "—"}</dd>
                  <dt>流量</dt>
                  <dd>
                    入 {fmtBytes(selected.bytes_in)} · 出 {fmtBytes(selected.bytes_out)}
                  </dd>
                  {(hostKeyAddress || hostKeyFingerprint) && (
                    <>
                      <dt>主机密钥</dt>
                      <dd>
                        {hostKeyAddress && (
                          <div>
                            地址 <code>{hostKeyAddress}</code>
                          </div>
                        )}
                        {hostKeyAlgorithm && (
                          <div>
                            算法 <code>{hostKeyAlgorithm}</code>
                          </div>
                        )}
                        {hostKeyFingerprint && (
                          <div>
                            指纹 <code>{hostKeyFingerprint}</code>
                          </div>
                        )}
                      </dd>
                    </>
                  )}
                  {selected.approval_ref && (
                    <>
                      <dt>审批引用</dt>
                      <dd>
                        <code>{selected.approval_ref}</code>
                      </dd>
                    </>
                  )}
                  {traceText && (
                    <>
                      <dt>追踪</dt>
                      <dd>{traceText}</dd>
                    </>
                  )}
                  {selected.gateway_key && (
                    <>
                      <dt>Gateway</dt>
                      <dd>
                        <code>{selected.gateway_key}</code>
                      </dd>
                    </>
                  )}
                  <dt>录像</dt>
                  <dd>{selected.recording_key ? "已生成（按需解密查看）" : "无"}</dd>
                </dl>

                {selected.policy_snapshot && Object.keys(selected.policy_snapshot).length > 0 && (
                  <details className="access-fold">
                    <summary>策略快照</summary>
                    <pre className="access-json">
                      {JSON.stringify(selected.policy_snapshot, null, 2)}
                    </pre>
                  </details>
                )}
              </section>

              <section className="access-section">
                <div className="access-section-head">
                  <h3 className="access-section-title">事件时间线</h3>
                  <span className="access-section-desc">
                    {eventsQuery.isFetching ? "刷新中…" : `${events.length} 条`}
                  </span>
                </div>
                {eventsQuery.isError && (
                  <div className="notice" role="alert">
                    <span>{`加载事件失败：${errorMessage(eventsQuery.error)}`}</span>
                    <button
                      className="btn small"
                      type="button"
                      onClick={() => void eventsQuery.refetch()}
                    >
                      重试
                    </button>
                  </div>
                )}
                {eventsQuery.isLoading && events.length === 0 ? (
                  <div className="access-muted">加载事件中…</div>
                ) : events.length === 0 ? (
                  <div className="access-muted">还没有事件记录。</div>
                ) : (
                  <ol className="access-events">
                    {events.map((event) => {
                      const meta = eventMeta(event.kind);
                      const payloadText =
                        event.payload && Object.keys(event.payload).length > 0
                          ? JSON.stringify(event.payload, null, 2)
                          : "";
                      return (
                        <li
                          className="access-event"
                          key={event.id ?? `${event.session_key}-${event.seq}`}
                        >
                          <span
                            className={
                              "access-event-dot" + (meta.tone ? ` ${meta.tone}` : "")
                            }
                            aria-hidden="true"
                          />
                          <div className="access-event-body">
                            <div className="access-event-head">
                              <span className="access-event-kind">{meta.label}</span>
                              <span className="access-event-time">{fmtDateTime(event.ts)}</span>
                            </div>
                            <div className="access-event-meta">
                              #{event.seq} · <code>{event.kind}</code>
                              {event.actor ? ` · ${event.actor}` : ""}
                            </div>
                            {payloadText && (
                              <pre className="access-event-payload">{payloadText}</pre>
                            )}
                          </div>
                        </li>
                      );
                    })}
                  </ol>
                )}
              </section>

              <section className="access-section">
                <div className="access-section-head">
                  <h3 className="access-section-title">会话录像</h3>
                  {selected.recording_key && (
                    <div className="access-recording-actions">
                      {recordingOpenKey === selected.key ? (
                        <button
                          className="btn small"
                          type="button"
                          disabled={recordingQuery.isFetching}
                          onClick={() => void recordingQuery.refetch()}
                        >
                          {recordingQuery.isFetching ? "刷新中…" : "刷新录像"}
                        </button>
                      ) : (
                        <button
                          className="btn small"
                          type="button"
                          onClick={() => setRecordingOpenKey(selected.key)}
                        >
                          查看录像
                        </button>
                      )}
                    </div>
                  )}
                </div>
                {!selected.recording_key ? (
                  <div className="access-muted">本次会话没有生成录像。</div>
                ) : recordingOpenKey !== selected.key ? (
                  <div className="access-muted">录像已加密存储，点击“查看录像”按需解密查看。</div>
                ) : recordingQuery.isError ? (
                  <div className="notice" role="alert">
                    <span>{`加载录像失败：${errorMessage(recordingQuery.error)}`}</span>
                    <button
                      className="btn small"
                      type="button"
                      onClick={() => void recordingQuery.refetch()}
                    >
                      重试
                    </button>
                  </div>
                ) : recordingQuery.isLoading ? (
                  <div className="access-muted">加载录像中…</div>
                ) : recordingQuery.data ? (
                  <RecordingBody recording={recordingQuery.data} />
                ) : null}
              </section>
            </>
          )}
        </section>
      </div>

      {dialog && dialogMeta && (
        <div className="modal-overlay" role="presentation" onClick={closeDialog}>
          <form
            className="modal-content access-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="access-dialog-title"
            onClick={(event) => event.stopPropagation()}
            onSubmit={submitDialog}
          >
            <div className="modal-head">
              <div>
                <h2 id="access-dialog-title">{dialogMeta.title}</h2>
                <p>{dialogMeta.description}</p>
              </div>
            </div>
            {actionError && (
              <div className="notice" role="alert">
                {actionError}
              </div>
            )}
            {dialog.action === "trust" ? (
              <>
                <dl className="kv-grid access-dialog-facts">
                  <dt>目标</dt>
                  <dd>
                    <code>{dialog.session.target_key}</code>
                  </dd>
                  {trustAddress && (
                    <>
                      <dt>地址</dt>
                      <dd>
                        <code>{trustAddress}</code>
                      </dd>
                    </>
                  )}
                  {trustAlgorithm && (
                    <>
                      <dt>算法</dt>
                      <dd>
                        <code>{trustAlgorithm}</code>
                      </dd>
                    </>
                  )}
                  {trustFingerprint && (
                    <>
                      <dt>指纹</dt>
                      <dd>
                        <code>{trustFingerprint}</code>
                      </dd>
                    </>
                  )}
                </dl>
                <p className="hint">
                  仅当你在其他可信渠道核对过该指纹属于目标主机时再继续。信任后未来连接会使用该主机密钥校验目标。
                </p>
              </>
            ) : (
              <div className="modal-field">
                <label htmlFor="access-dialog-note">{dialogMeta.fieldLabel}</label>
                <textarea
                  id="access-dialog-note"
                  className="input"
                  rows={3}
                  value={dialogText}
                  placeholder={dialogMeta.placeholder}
                  onChange={(event) => setDialogText(event.target.value)}
                />
              </div>
            )}
            <div className="modal-actions">
              <button
                type="button"
                className="btn"
                disabled={actionMutation.isPending}
                onClick={closeDialog}
              >
                取消
              </button>
              <button
                type="submit"
                className={dialogMeta.danger ? "btn danger" : "btn primary"}
                disabled={actionMutation.isPending}
              >
                {actionMutation.isPending ? "提交中…" : dialogMeta.confirm}
              </button>
            </div>
          </form>
        </div>
      )}
    </section>
  );
}

function RecordingBody({ recording }: { recording: AccessRecordingView }) {
  return (
    <>
      <div className="access-recording-meta">
        <span>
          格式 <code>{recording.format}</code>
        </span>
        <span>大小 {fmtBytes(recording.size)}</span>
        {recording.truncated && <span className="badge warn">录像已截断</span>}
      </div>
      <div className="access-sha">
        <span>SHA256</span>
        <code>{recording.sha256}</code>
      </div>
      <RecordingContent content={recording.content} />
    </>
  );
}
