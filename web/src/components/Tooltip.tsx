import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";

type Side = "top" | "bottom" | "left" | "right";

type TooltipProps = {
  /** 气泡内容。只放补充信息：关键信息本身仍要直接显示在页面上。 */
  content: ReactNode;
  side?: Side;
  /** 非交互触发器是否可 Tab 聚焦（默认可以；子元素本身已可聚焦时不再重复加 tabIndex）。 */
  focusable?: boolean;
  children: ReactNode;
};

const GAP = 8;
const EDGE = 8;
const SHOW_DELAY_MS = 260;

// Tooltip is a small accessible hover/focus hint: fixed-position bubble through a
// portal (never clipped by scroll containers), flips/clamps inside the viewport,
// closes on blur, Escape, scroll or resize. See docs/design/frontend-layout.md.
export function Tooltip({ content, side = "top", focusable = true, children }: TooltipProps): ReactNode {
  const id = useId();
  const anchorRef = useRef<HTMLSpanElement>(null);
  const bubbleRef = useRef<HTMLDivElement>(null);
  const showTimer = useRef<number | null>(null);
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);

  const clearShowTimer = useCallback(() => {
    if (showTimer.current !== null) {
      window.clearTimeout(showTimer.current);
      showTimer.current = null;
    }
  }, []);

  const hide = useCallback(() => {
    clearShowTimer();
    setOpen(false);
    setPos(null);
  }, [clearShowTimer]);

  const scheduleShow = useCallback(
    (delay: number) => {
      clearShowTimer();
      showTimer.current = window.setTimeout(() => {
        showTimer.current = null;
        setOpen(true);
      }, delay);
    },
    [clearShowTimer],
  );

  useEffect(() => clearShowTimer, [clearShowTimer]);

  // Give keyboard users the same hint: interactive children already take focus;
  // plain text / badges become focusable unless the caller opts out.
  useEffect(() => {
    const anchor = anchorRef.current;
    if (!anchor) return;
    const focusableChild = anchor.querySelector<HTMLElement>(
      'a[href],button,input,select,textarea,[tabindex]:not([tabindex="-1"])',
    );
    if (focusableChild) {
      focusableChild.setAttribute("aria-describedby", id);
      return () => focusableChild.removeAttribute("aria-describedby");
    }
    if (!focusable) return;
    anchor.tabIndex = 0;
    anchor.setAttribute("aria-describedby", id);
    return () => {
      anchor.removeAttribute("tabindex");
      anchor.removeAttribute("aria-describedby");
    };
  }, [id, focusable, children]);

  useLayoutEffect(() => {
    if (!open) return;
    const anchor = anchorRef.current;
    const bubble = bubbleRef.current;
    if (!anchor || !bubble) return;
    const a = anchor.getBoundingClientRect();
    const b = bubble.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    let left = 0;
    let top = 0;
    if (side === "top") {
      left = a.left + a.width / 2 - b.width / 2;
      top = a.top - b.height - GAP;
    } else if (side === "bottom") {
      left = a.left + a.width / 2 - b.width / 2;
      top = a.bottom + GAP;
    } else if (side === "right") {
      left = a.right + GAP;
      top = a.top + a.height / 2 - b.height / 2;
    } else {
      left = a.left - b.width - GAP;
      top = a.top + a.height / 2 - b.height / 2;
    }
    if (side === "top" && top < EDGE) top = a.bottom + GAP;
    if (side === "bottom" && top + b.height > vh - EDGE) top = a.top - b.height - GAP;
    if (side === "right" && left + b.width > vw - EDGE) left = a.left - b.width - GAP;
    if (side === "left" && left < EDGE) left = a.right + GAP;
    left = Math.min(Math.max(EDGE, left), Math.max(EDGE, vw - b.width - EDGE));
    top = Math.min(Math.max(EDGE, top), Math.max(EDGE, vh - b.height - EDGE));
    setPos({ left, top });
  }, [open, side, content]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") hide();
    };
    const onScrollOrResize = () => hide();
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", onScrollOrResize, true);
    window.addEventListener("resize", onScrollOrResize);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", onScrollOrResize, true);
      window.removeEventListener("resize", onScrollOrResize);
    };
  }, [open, hide]);

  return (
    <>
      <span
        ref={anchorRef}
        className="tip-anchor"
        onMouseEnter={() => scheduleShow(SHOW_DELAY_MS)}
        onMouseLeave={hide}
        onFocus={() => scheduleShow(0)}
        onBlur={hide}
      >
        {children}
      </span>
      {open && typeof document !== "undefined"
        ? createPortal(
            <div
              ref={bubbleRef}
              id={id}
              role="tooltip"
              className="tip-bubble"
              style={pos ? { left: pos.left, top: pos.top } : { left: 0, top: 0, visibility: "hidden" }}
            >
              {content}
            </div>,
            document.body,
          )
        : null}
    </>
  );
}
