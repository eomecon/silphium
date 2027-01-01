import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { DINGTALK_ID, listIntegrations, type Integration } from "../api/integrations";

type GuideState = "done" | "current" | "todo";

const GUIDE_STATE_LABEL: Record<GuideState, string> = {
  done: "已完成",
  current: "当前步骤",
  todo: "未开始",
};

function GuideStep({
  no,
  title,
  detail,
  state,
}: {
  no: number;
  title: string;
  detail: string;
  state: GuideState;
}) {
  return (
    <li className={"home-guide-step " + state}>
      <span className="home-guide-step-no" aria-hidden="true">
        {no}
      </span>
      <span className="home-guide-step-body">
        <strong>{title}</strong>
        <span className="home-guide-step-detail">{detail}</span>
      </span>
      <span className={"badge home-guide-badge " + state}>{GUIDE_STATE_LABEL[state]}</span>
    </li>
  );
}

function DingTalkGuide({ item }: { item: Integration }) {
  // A stale login still probes as logged_in, but the event listeners already
  // refuse it; guide the user back to log in again instead of hiding the card.
  const reauth = item.logged_in && !!item.reauth_required;
  const step1: GuideState = item.installed ? "done" : "current";
  const step2: GuideState = item.logged_in && !reauth ? "done" : item.installed ? "current" : "todo";
  const step3: GuideState = item.logged_in && !reauth ? "current" : "todo";
  const cta = !item.installed ? "前往下载 dws" : reauth ? "前往重新登录" : "前往登录钉钉";
  const step1Detail = item.installed
    ? `已下载 ${item.version || "dws"}`
    : "钉钉命令行工具，约 150 MB，在网页上一键下载";
  const step2Detail = reauth
    ? "登录已失效，需要重新登录钉钉恢复接收"
    : item.logged_in
      ? "已登录钉钉"
      : "在集成页点「登录钉钉」，打开钉钉授权页确认";

  return (
    <section className="home-guide" aria-labelledby="home-guide-title">
      <div className="eyebrow">平台集成 · 钉钉</div>
      <h2 id="home-guide-title" className="home-guide-title">
        先把钉钉接进来
      </h2>
      <p className="home-guide-desc">
        装好 dws 并登录钉钉后，私聊、群聊、OA 审批和新邮件会实时进入事件收件箱。
      </p>
      <ol className="home-guide-steps">
        <GuideStep no={1} title="下载 dws" detail={step1Detail} state={step1} />
        <GuideStep no={2} title="登录钉钉" detail={step2Detail} state={step2} />
        <GuideStep no={3} title="查看事件收件箱" detail="钉钉消息会实时进入事件收件箱" state={step3} />
      </ol>
      <Link to="/settings/integrations" className="btn primary integration-link home-guide-cta">
        {cta}
      </Link>
    </section>
  );
}

export function HomePage() {
  const query = useQuery({
    queryKey: ["integrations"],
    queryFn: listIntegrations,
    refetchInterval: 15000,
    refetchOnWindowFocus: true,
    retry: false,
  });
  const item = query.data?.items.find((it) => it.id === DINGTALK_ID);
  const showGuide = !!item && (!item.installed || !item.logged_in || !!item.reauth_required);

  return (
    <section
      className={"home-page" + (showGuide ? " home-page-guide" : "")}
      aria-labelledby="home-title"
    >
      <h1 id="home-title" className="sr-only">
        Silphium Gateway
      </h1>
      {showGuide && item && <DingTalkGuide item={item} />}
      <p className="home-hello">hello world</p>
    </section>
  );
}
