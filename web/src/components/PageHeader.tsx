import type { ReactNode } from "react";
import { Tooltip } from "./Tooltip";

type PageHeaderProps = {
  title: ReactNode;
  /** 页面用途一句话；平时收在标题旁的问号按钮里，悬停或聚焦时以 tooltip 显示。 */
  desc?: ReactNode;
  /** 页头右侧：页面状态、计数、标签页或主操作。窄屏会换到标题下方。 */
  right?: ReactNode;
  titleId?: string;
  className?: string;
};

// PageHeader is the one slim header row every /ui page uses: title (+ a help
// button whose tooltip carries the one-sentence purpose) on the left, status or
// actions on the right. It keeps the top band to a single line and uses the full
// window width (see docs/design/frontend-layout.md). Do not hand-write
// `page-head` again.
export function PageHeader({ title, desc, right, titleId, className }: PageHeaderProps): ReactNode {
  return (
    <header className={className ? `page-head ${className}` : "page-head"}>
      <div className="page-head-main">
        <h1 id={titleId} tabIndex={-1}>
          {title}
        </h1>
        {desc ? (
          <Tooltip content={<span className="page-desc">{desc}</span>}>
            <button type="button" className="page-help" aria-label="页面用途说明">
              ?
            </button>
          </Tooltip>
        ) : null}
      </div>
      {right ? <div className="page-status">{right}</div> : null}
    </header>
  );
}
