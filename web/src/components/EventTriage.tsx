import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import {
  decideTriage,
  getTriage,
  rerunTriage,
  sendTriage,
  type Triage,
  type TriageDecisionInput,
  type TriageListState,
  type TriageVerdict,
} from "../api/triage";
import type { EventItem } from "../api/events";
import { Tooltip } from "./Tooltip";
import { useToast } from "./Toasts";
import { fmtDateTime } from "../constants";

const STATE_LABELS: Record<TriageListState, string> = {
  none: "未研判",
  running: "研判中",
  deciding: "待我决定",
  closed: "已结案",
  failed: "研判失败",
};

const STATE_TONE: Record<TriageListState, string> = {
  none: "",
  running: "",
  deciding: "warn",
  closed: "good",
  failed: "bad",
};

/** List-row badge text for the event's triage state (also used by EventsPage). */
export function triageListStateLabel(state: string): string {
  return STATE_LABELS[(state as TriageListState) in STATE_LABELS ? (state as TriageListState) : "none"];
}

/** List-row badge tone class for the event's triage state. */
export function triageListStateTone(state: string): string {
  return STATE_TONE[(state as TriageListState) in STATE_TONE ? (state as TriageListState) : "none"];
}

const DECISION_LABELS: Record<string, string> = {
  open: "待我决定",
  adopted: "已结案 · 采纳",
  corrected: "已结案 · 纠正",
  ignored: "已结案 · 忽略",
  adopted_short: "采纳",
  corrected_short: "纠正",
};

const EVIDENCE_TYPE_LABELS: Record<string, string> = {
  memory: "记忆",
  cmdb: "CMDB",
  kb: "知识库",
};

const CHECK_NAMES: Record<string, string> = {
  C1: "输出齐全",
  C2: "引用存在",
  C3: "事实一致",
  C4: "源值未变",
  C5: "判定有据",
};

const VERDICT_LABELS: Record<TriageVerdict, string> = {
  yes: "是",
  no: "否",
  unknown: "不知道",
};

const VERDICT_TONE: Record<TriageVerdict, string> = {
  yes: "good",
  no: "warn",
  unknown: "",
};

const OUT_OF_SCOPE_KINDS = new Set(["im_group"]);
const IM_KINDS = new Set(["im_private", "im_group_at", "im_group"]);

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function clip(text: string, max: number): string {
  const chars = Array.from(text.trim());
  if (chars.length <= max) return chars.join("");
  return chars.slice(0, max).join("") + "…";
}

function decisionTone(decision: string): string {
  switch (decision) {
    case "open":
      return "warn";
    case "adopted":
    case "corrected":
    case "ignored":
      return "good";
  }
  return "";
}

function triageBadgeText(item: Triage): string {
  if (item.state === "running") return "研判中";
  if (item.state === "failed") return "研判失败";
  return DECISION_LABELS[item.decision] ?? item.decision;
}

function triageBadgeTone(item: Triage): string {
  if (item.state === "running") return "";
  if (item.state === "failed") return "bad";
  return decisionTone(item.decision);
}

function sendHint(item: Triage): boolean {
  return /dws.*(未找到|not found|executable)|未登录|not logged in|等待登录/i.test(item.send_error);
}

interface Props {
  event: EventItem;
  announce: (message: string) => void;
}

export function EventTriage({ event, announce }: Props) {
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const eventId = event.id;

  const [correcting, setCorrecting] = useState(false);
  const [draftInput, setDraftInput] = useState("");
  const [categoryInput, setCategoryInput] = useState("");
  const [categoryDefInput, setCategoryDefInput] = useState("");
  const [verdictInput, setVerdictInput] = useState<TriageVerdict>("unknown");

  useEffect(() => {
    setCorrecting(false);
  }, [eventId]);

  const triageQuery = useQuery({
    queryKey: ["triage", eventId],
    queryFn: () => getTriage(eventId),
    refetchOnWindowFocus: false,
    retry: false,
    refetchInterval: (query) => (query.state.data?.item?.state === "running" ? 2000 : 10000),
  });

  const applyItem = (item: Triage) => {
    queryClient.setQueryData<{ item: Triage | null }>(["triage", eventId], { item });
    void queryClient.invalidateQueries({ queryKey: ["events-items"] });
    void queryClient.invalidateQueries({ queryKey: ["events-item", eventId] });
  };

  const rerunMutation = useMutation({
    mutationFn: () => rerunTriage(eventId),
    onSuccess: (res) => {
      applyItem(res.item);
      setCorrecting(false);
      announce("已开始重新研判");
    },
    onError: (err) => toast(`重新研判失败：${errorText(err)}`, "error"),
  });

  const decideMutation = useMutation({
    mutationFn: (input: TriageDecisionInput) => decideTriage(eventId, input),
    onSuccess: (res) => {
      applyItem(res.item);
      setCorrecting(false);
      const label = DECISION_LABELS[res.item.decision] ?? "已保存";
      announce(label);
    },
    onError: (err) => toast(`保存决定失败：${errorText(err)}`, "error"),
  });

  const sendMutation = useMutation({
    mutationFn: () => sendTriage(eventId),
    onSuccess: (res) => {
      applyItem(res.item);
      if (res.item.send_state === "sent") {
        announce("已发送答复");
        toast("已发送答复", "ok");
      } else {
        announce("发送失败");
        toast(`发送失败：${res.item.send_error || "未知原因"}`, "error");
      }
    },
    onError: (err) => toast(`发送失败：${errorText(err)}`, "error"),
  });

  const item = triageQuery.data?.item ?? null;
  const loadError = triageQuery.isError ? errorText(triageQuery.error) : "";
  const serviceDisabled = loadError.includes("研判服务未启用");

  const startCorrecting = () => {
    if (!item) return;
    setDraftInput(item.draft);
    setCategoryInput(item.category);
    setCategoryDefInput(item.category_def);
    setVerdictInput(item.verdict);
    setCorrecting(true);
  };

  const saveCorrection = () => {
    decideMutation.mutate({
      decision: "corrected",
      draft: draftInput,
      category: categoryInput,
      category_def: categoryDefInput,
      verdict: verdictInput,
    });
  };

  const busy = decideMutation.isPending || rerunMutation.isPending || sendMutation.isPending;

  return (
    <section className="events-triage" aria-label="研判">
      <TriageHead
        item={item}
        outOfScope={OUT_OF_SCOPE_KINDS.has(event.kind)}
        hasNew={IM_KINDS.has(event.kind) && item !== null && item.state !== "running" && event.message_count > item.message_count}
        busy={busy}
        onRerun={() => rerunMutation.mutate()}
      />

      {serviceDisabled ? (
        <div className="empty-state events-triage-empty">研判未启用（[triage].enabled = false）</div>
      ) : loadError ? (
        <div className="events-triage-error">加载研判失败：{loadError}</div>
      ) : triageQuery.isLoading ? (
        <div className="events-triage-hint">加载中…</div>
      ) : item === null ? (
        <div className="empty-state events-triage-empty">尚未研判</div>
      ) : item.state === "running" ? (
        <div className="empty-state events-triage-empty">研判中…</div>
      ) : item.state === "failed" ? (
        <div className="events-triage-failed">
          <span>研判失败：{item.error || "未知原因"}</span>
          <button type="button" className="btn small" disabled={busy} onClick={() => rerunMutation.mutate()}>
            重试
          </button>
        </div>
      ) : (
        <TriageCard
          item={item}
          eventKind={event.kind}
          correcting={correcting}
          busy={busy}
          draftInput={draftInput}
          categoryInput={categoryInput}
          categoryDefInput={categoryDefInput}
          verdictInput={verdictInput}
          onDraftChange={setDraftInput}
          onCategoryChange={setCategoryInput}
          onCategoryDefChange={setCategoryDefInput}
          onVerdictChange={setVerdictInput}
          onAdopt={() => decideMutation.mutate({ decision: "adopted" })}
          onStartCorrecting={startCorrecting}
          onSaveCorrection={saveCorrection}
          onCancelCorrection={() => setCorrecting(false)}
          onIgnore={() => decideMutation.mutate({ decision: "ignored" })}
          onSend={() => sendMutation.mutate()}
          sending={sendMutation.isPending}
        />
      )}
    </section>
  );
}

function TriageHead({
  item,
  outOfScope,
  hasNew,
  busy,
  onRerun,
}: {
  item: Triage | null;
  outOfScope: boolean;
  hasNew: boolean;
  busy: boolean;
  onRerun: () => void;
}) {
  const state: TriageListState =
    item === null ? "none" : item.state === "running" ? "running" : item.state === "failed" ? "failed" : item.decision === "open" ? "deciding" : "closed";
  const label = item && item.state === "done" ? triageBadgeText(item) : STATE_LABELS[state];
  const tone = item && item.state === "done" ? triageBadgeTone(item) : STATE_TONE[state];
  const closed = item !== null && item.state === "done" && item.decision !== "open";
  const canRerun =
    !outOfScope &&
    item !== null &&
    item.state !== "running" &&
    (item.state === "failed" || item.decision === "open" || (closed && hasNew));
  return (
    <div className="events-triage-head">
      <div className="events-triage-title">
        <span>研判</span>
        <span className={"triage-badge " + tone}>{label}</span>
        {hasNew && <span className="triage-badge accent">有新消息</span>}
      </div>
      {canRerun && (
        <button type="button" className="btn small ghost events-triage-rerun" disabled={busy} onClick={onRerun}>
          重新研判
        </button>
      )}
    </div>
  );
}

interface CardProps {
  item: Triage;
  eventKind: string;
  correcting: boolean;
  busy: boolean;
  draftInput: string;
  categoryInput: string;
  categoryDefInput: string;
  verdictInput: TriageVerdict;
  onDraftChange: (v: string) => void;
  onCategoryChange: (v: string) => void;
  onCategoryDefChange: (v: string) => void;
  onVerdictChange: (v: TriageVerdict) => void;
  onAdopt: () => void;
  onStartCorrecting: () => void;
  onSaveCorrection: () => void;
  onCancelCorrection: () => void;
  onIgnore: () => void;
  onSend: () => void;
  sending: boolean;
}

function TriageCard({
  item,
  eventKind,
  correcting,
  busy,
  draftInput,
  categoryInput,
  categoryDefInput,
  verdictInput,
  onDraftChange,
  onCategoryChange,
  onCategoryDefChange,
  onVerdictChange,
  onAdopt,
  onStartCorrecting,
  onSaveCorrection,
  onCancelCorrection,
  onIgnore,
  onSend,
  sending,
}: CardProps) {
  const isOA = eventKind === "oa_approval";
  const draftLabel = isOA ? "处理建议" : "答复草稿";
  const allPass = item.checks.length > 0 && item.checks.every((c) => c.pass);
  const metrics = item.metrics;
  const decided = item.decision === "adopted" || item.decision === "corrected";
  const sendableKind = eventKind === "im_private" || eventKind === "im_group_at";

  return (
    <>
      <div className="events-triage-category">
        {correcting ? (
          <div className="events-triage-edit-category">
            <label className="events-triage-field">
              <span>归类名</span>
              <input
                className="input"
                value={categoryInput}
                aria-label="归类名"
                onChange={(e) => onCategoryChange(e.target.value)}
              />
            </label>
            <label className="events-triage-field">
              <span>归类定义</span>
              <input
                className="input"
                value={categoryDefInput}
                aria-label="归类定义"
                onChange={(e) => onCategoryDefChange(e.target.value)}
              />
            </label>
          </div>
        ) : (
          <>
            <span className="events-triage-category-name">{item.category || "（未归类）"}</span>
            {item.category_def && <span className="events-triage-category-def">{item.category_def}</span>}
          </>
        )}
      </div>

      {item.evidence.length === 0 ? (
        <div className="events-triage-hint">无依据</div>
      ) : (
        <ul className="events-triage-evidence" aria-label="依据">
          {item.evidence.map((ev) => (
            <li key={ev.type + "|" + ev.ref_id} className="events-triage-evidence-row">
              <div className="events-triage-evidence-head">
                <span className="events-triage-evidence-type">{EVIDENCE_TYPE_LABELS[ev.type] ?? ev.type}</span>
                <span className="events-triage-evidence-title">{ev.title || ev.ref_id}</span>
                {ev.version && (
                  <Tooltip content={`版本：${ev.version}`} focusable={false}>
                    <span className="events-triage-evidence-version">{ev.version}</span>
                  </Tooltip>
                )}
              </div>
              {ev.value && <div className="events-triage-evidence-value">{ev.value}</div>}
              {ev.note && <div className="events-triage-evidence-note">{ev.note}</div>}
            </li>
          ))}
        </ul>
      )}

      <div className="events-triage-block">
        <div className="events-triage-label">{draftLabel}</div>
        {correcting ? (
          <textarea
            className="events-triage-textarea"
            aria-label={draftLabel}
            value={draftInput}
            rows={4}
            onChange={(e) => onDraftChange(e.target.value)}
          />
        ) : (
          <div className="events-triage-draft">{item.draft || "（空）"}</div>
        )}
      </div>

      <div className="events-triage-metrics" aria-label="量化指标">
        <Metric label="近 7 天" value={`${metrics.same_7d} 次`} />
        <Metric label="近 30 天" value={`${metrics.same_30d} 次`} />
        <Metric label="累计" value={`${metrics.same_total} 次`} />
        <Metric label="连续" value={`${metrics.consecutive_days} 天`} />
        {metrics.last_case && (
          <Tooltip content={`上次同类结案（${decisionShort(metrics.last_case.decision)}）：${metrics.last_case.answer}`} focusable={false}>
            <Metric
              label="上次"
              value={`${fmtDateTime(metrics.last_case.closed_at)} · ${decisionShort(metrics.last_case.decision)} · ${clip(metrics.last_case.answer, 40)}`}
            />
          </Tooltip>
        )}
        <SourceCompare metrics={metrics} />
      </div>

      <ul className="events-triage-checks" aria-label="验收清单">
        {item.checks.map((c) => (
          <li key={c.code} className="events-triage-check">
            <span className="events-triage-check-code">{c.code}</span>
            <span className="events-triage-check-name">{CHECK_NAMES[c.code] ?? ""}</span>
            <span className={"events-triage-check-pass " + (c.pass ? "good" : "bad")}>{c.pass ? "过" : "不过"}</span>
            {c.detail && <span className="events-triage-check-detail">{c.detail}</span>}
          </li>
        ))}
      </ul>

      <div className="events-triage-verdict">
        <span className="events-triage-label">AI 判定</span>
        <span className={"triage-badge " + (allPass ? VERDICT_TONE[item.verdict] ?? "" : "")}>
          {allPass ? VERDICT_LABELS[item.verdict] ?? item.verdict : "不知道（验收未过）"}
        </span>
      </div>

      {item.decision === "open" && !correcting && (
        <div className="events-triage-actions">
          <button type="button" className="btn events-triage-btn" disabled={busy} onClick={onAdopt}>
            采纳
          </button>
          <button type="button" className="btn ghost events-triage-btn" disabled={busy} onClick={onStartCorrecting}>
            纠正
          </button>
          <button
            type="button"
            className="btn ghost events-triage-btn"
            aria-label="忽略研判"
            disabled={busy}
            onClick={onIgnore}
          >
            忽略
          </button>
        </div>
      )}

      {item.decision === "open" && correcting && (
        <div className="events-triage-actions">
          <label className="events-triage-field events-triage-verdict-edit">
            <span>判定</span>
            <select
              className="input"
              aria-label="判定"
              value={verdictInput}
              onChange={(e) => onVerdictChange(e.target.value as TriageVerdict)}
            >
              <option value="yes">是</option>
              <option value="no">否</option>
              <option value="unknown">不知道</option>
            </select>
          </label>
          <div className="events-triage-edit-buttons">
            <button type="button" className="btn events-triage-btn" disabled={busy} onClick={onSaveCorrection}>
              保存纠正
            </button>
            <button type="button" className="btn ghost events-triage-btn" disabled={busy} onClick={onCancelCorrection}>
              取消
            </button>
          </div>
        </div>
      )}

      {item.decision !== "open" && item.corrections.length > 0 && (
        <ul className="events-triage-corrections" aria-label="改前改后">
          {item.corrections.map((c) => (
            <li key={c.field}>
              {correctionFieldLabel(c.field)}：「{c.before}」→「{c.after}」
            </li>
          ))}
        </ul>
      )}

      {decided && sendableKind && (
        <div className="events-triage-send">
          {item.send_state === "sent" ? (
            <span className="events-triage-send-state">已发送{item.sent_at ? ` · ${fmtDateTime(item.sent_at)}` : ""}</span>
          ) : item.send_state === "failed" ? (
            <>
              <span className="events-triage-send-state bad">失败：{item.send_error || "未知原因"}</span>
              {sendHint(item) && (
                <Link to="/settings/integrations" className="events-triage-send-link">
                  去设置 → 集成
                </Link>
              )}
              <button type="button" className="btn small" disabled={sending} onClick={onSend}>
                {sending ? "发送中…" : "重试"}
              </button>
            </>
          ) : (
            <>
              <button type="button" className="btn events-triage-btn" disabled={sending} onClick={onSend}>
                {sending ? "发送中…" : "发送答复"}
              </button>
              <span className="events-triage-send-state">未发送</span>
            </>
          )}
        </div>
      )}
    </>
  );
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <span className="events-triage-metric">
      <span className="events-triage-metric-key">{label}</span>
      <span className="events-triage-metric-value">{value}</span>
    </span>
  );
}

function SourceCompare({ metrics }: { metrics: Triage["metrics"] }) {
  if (metrics.source_compare === "changed") {
    return (
      <span className="events-triage-metric changed">
        <span className="events-triage-metric-key">源值</span>
        <span className="events-triage-metric-value bad">
          依据已变（{clip(metrics.old_value ?? "", 40) || "—"} → {clip(metrics.new_value ?? "", 40) || "—"}）
        </span>
      </span>
    );
  }
  const text = metrics.source_compare === "unchanged" ? "未变" : "首次";
  return <Metric label="源值" value={text} />;
}

function decisionShort(decision: string): string {
  if (decision === "adopted") return "采纳";
  if (decision === "corrected") return "纠正";
  return decision;
}

function correctionFieldLabel(field: string): string {
  switch (field) {
    case "draft":
      return "草稿";
    case "category":
      return "归类";
    case "category_def":
      return "归类定义";
    case "verdict":
      return "判定";
  }
  return field;
}
