import type { ReactNode } from "react";
import { Tooltip } from "./Tooltip";

// HelpTip is the small "?" button shown beside a page or section title: the
// explanation lives in a tooltip instead of a paragraph that stays on screen.
// Use it when a hint is genuinely needed; delete the hint otherwise.
export function HelpTip({
  content,
  label = "说明",
}: {
  content: ReactNode;
  label?: string;
}): ReactNode {
  return (
    <Tooltip content={content}>
      <button type="button" className="page-help" aria-label={label}>
        ?
      </button>
    </Tooltip>
  );
}
