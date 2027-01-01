import type { ReactNode } from "react";

type PageHeaderProps = {
  title: ReactNode;
  desc?: ReactNode;
  /** 页头右侧：页面状态、计数、标签页或主操作。窄屏会换到标题下方。 */
  right?: ReactNode;
  titleId?: string;
  className?: string;
};

// PageHeader is the one slim header row every /ui page uses: title and a
// one-sentence purpose on the left, status or actions on the right. It keeps
// the top band to a single line and uses the full window width (see
// docs/design/frontend-layout.md). Do not hand-write `page-head` again.
export function PageHeader({ title, desc, right, titleId, className }: PageHeaderProps): ReactNode {
  return (
    <header className={className ? `page-head ${className}` : "page-head"}>
      <div className="page-head-main">
        <h1 id={titleId} tabIndex={-1}>
          {title}
        </h1>
        {desc ? <p className="page-desc">{desc}</p> : null}
      </div>
      {right ? <div className="page-status">{right}</div> : null}
    </header>
  );
}
