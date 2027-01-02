#!/usr/bin/env python3
"""Page-shell guard for the /ui pages (docs/design/frontend-layout.md).

Why it exists: 工具 / 知识库 / 访问 / CMDB / 项目 / 事件 six pages had drifted
into the same shape — a centered `max-width:1240px` page (leaving both sides of
wide windows empty), and a three-line header (eyebrow + title + purpose) whose
right half was empty. The fix is one shared shell: `.page` runs fluid to both
edges and `PageHeader` renders one slim row (title + purpose on the left,
status / actions on the right). This guard keeps the next page from copying the
old shape back in.

Checks
  1. Every `web/src/pages/*Page.tsx` that renders `.page` uses `<PageHeader>`,
     or a desktop window toolbar (`<header className="...events-topbar">` with
     an `<h1>`, `.page-help` and `<Tooltip>`; see docs/design/desktop-style.md),
     and does not hand-write `page-head` or `eyebrow`.
  2. No `.page` / `.*-page` CSS rule caps the page width below 1600px or centers
     it with `margin: ... auto`.
  3. The base `.page` rule stays fluid (`width:100%; max-width:none`) and the
     base `.page-head` rule stays a wrapping row (not a column).
  4. The page purpose stays in a tooltip: `PageHeader` renders `<Tooltip>`,
     `Tooltip.tsx` keeps role/aria wiring, and `styles.css` keeps `.tip-*`.

Usage: python3 scripts/check_page_layout.py   (exit 0 pass / 1 problems)
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PAGES_DIR = ROOT / "web" / "src" / "pages"
CSS_FILE = ROOT / "web" / "src" / "styles.css"
HEADER_FILE = ROOT / "web" / "src" / "components" / "PageHeader.tsx"
TOOLTIP_FILE = ROOT / "web" / "src" / "components" / "Tooltip.tsx"
HELP_TIP_FILE = ROOT / "web" / "src" / "components" / "HelpTip.tsx"

PAGE_WIDE_MIN_PX = 1600


def strip_comments(css: str) -> str:
    return re.sub(r"/\*.*?\*/", "", css, flags=re.DOTALL)


def parse_rules(css: str, ctx: str = "") -> list[tuple[str, str, str]]:
    """Return (media-context, selector, body) for every style rule, nested @media included."""
    out: list[tuple[str, str, str]] = []
    i = 0
    start = 0
    n = len(css)
    while i < n:
        c = css[i]
        if c == "{":
            header = css[start:i].strip()
            depth = 1
            j = i + 1
            while j < n and depth:
                if css[j] == "{":
                    depth += 1
                elif css[j] == "}":
                    depth -= 1
                j += 1
            body = css[i + 1 : j - 1]
            if header.startswith("@media"):
                out.extend(parse_rules(body, header))
            elif not header.startswith("@"):
                out.append((ctx, header, body))
            i = j
            start = j
        elif c == ";":
            start = i + 1
            i += 1
        else:
            i += 1
    return out


def selectors(header: str) -> list[str]:
    return [part.strip() for part in header.split(",") if part.strip()]


def px_value(raw: str) -> float | None:
    m = re.match(r"\s*([0-9.]+)\s*(px)?\s*$", raw)
    if not m:
        return None
    if m.group(2) == "px" or "." in m.group(1):
        return float(m.group(1))
    # unitless 0 counts as 0; anything else unitless is not a pixel cap
    return 0.0 if float(m.group(1)) == 0 else None


def check_pages() -> list[str]:
    problems: list[str] = []
    pages = sorted(PAGES_DIR.glob("*.tsx"))
    shell_pages = 0
    for path in pages:
        src = path.read_text(encoding="utf-8")
        if 'className="page' not in src and 'className={"page' not in src:
            continue
        shell_pages += 1
        name = path.name
        uses_page_header = "<PageHeader" in src and 'components/PageHeader"' in src
        uses_window_toolbar = (
            re.search(r'<header\s+className="[^"]*\b(?:events-topbar|window-toolbar)\b', src) is not None
            and "<h1" in src
            and 'className="page-help"' in src
            and "<Tooltip" in src
        )
        if not (uses_page_header or uses_window_toolbar):
            problems.append(
                f"{name}: 渲染 .page 但没用 <PageHeader>，也没有桌面窗口工具栏"
                "（<header class=…topbar> + h1 + page-help + Tooltip；见 docs/design/desktop-style.md）"
            )
        if re.search(r'<header\s+className="page-head', src):
            problems.append(f"{name}: 手写了 <header className=\"page-head\">，请改用 PageHeader")
        if 'className="eyebrow"' in src:
            problems.append(f"{name}: 页面里出现 eyebrow 标签；页头已统一为一行（PageHeader），不再写 eyebrow")
    if shell_pages == 0:
        problems.append("web/src/pages 下没有找到任何渲染 .page 的页面（检查路径）")
    if not HEADER_FILE.exists():
        problems.append("缺少 web/src/components/PageHeader.tsx")
    else:
        hdr = HEADER_FILE.read_text(encoding="utf-8")
        for token in ("page-head-main", "page-desc", "page-status", "<Tooltip"):
            if token not in hdr:
                problems.append(f"PageHeader.tsx 缺少 {token}（页面三层结构被改动；说明文字应走 Tooltip）")
    if not TOOLTIP_FILE.exists():
        problems.append("缺少 web/src/components/Tooltip.tsx")
    else:
        tip = TOOLTIP_FILE.read_text(encoding="utf-8")
        for token in ('role="tooltip"', "aria-describedby"):
            if token not in tip:
                problems.append(f"Tooltip.tsx 缺少 {token}（tooltip 需可由键盘聚焦触发并关联触发器）")
    if not HELP_TIP_FILE.exists():
        problems.append("缺少 web/src/components/HelpTip.tsx（区块标题旁的 ? 说明按钮）")
    elif "<Tooltip" not in HELP_TIP_FILE.read_text(encoding="utf-8"):
        problems.append("HelpTip.tsx 必须把说明放进 <Tooltip>，不要常驻成段落")
    return problems


def check_css() -> list[str]:
    problems: list[str] = []
    css = strip_comments(CSS_FILE.read_text(encoding="utf-8"))
    rules = parse_rules(css)
    base_page: str | None = None
    base_head: str | None = None

    page_class = re.compile(r"^\.(?:page|[a-z0-9-]+-page)$")
    for ctx, header, body in rules:
        sels = selectors(header)
        if not ctx:
            if sels == [".page"] and base_page is None:
                base_page = body
            if sels == [".page-head"] and base_head is None:
                base_head = body
        for sel in sels:
            if not page_class.match(sel):
                continue
            # 1) width cap on a page-level selector
            for m in re.finditer(r"(?<![a-z-])max-width\s*:\s*([^;]+)", body):
                raw = m.group(1).strip()
                if raw.lower() == "none":
                    continue
                val = px_value(raw)
                if val is None or val < PAGE_WIDE_MIN_PX:
                    where = f"（{ctx}）" if ctx else ""
                    problems.append(
                        f"{sel}{where}: max-width:{m.group(1).strip()} 把页面收窄了；页面应铺满主区（>= {PAGE_WIDE_MIN_PX}px 或 none）"
                    )
            # 2) centered page column
            for m in re.finditer(r"(?<![a-z-])margin\s*:\s*([^;]+)", body):
                if re.search(r"\bauto\b", m.group(1)):
                    where = f"（{ctx}）" if ctx else ""
                    problems.append(f"{sel}{where}: margin:{m.group(1).strip()} 居中留白；页面不再加居中限宽")

    if base_page is None:
        problems.append("web/src/styles.css 缺少基础 .page 规则")
    else:
        compact = re.sub(r"\s+", "", base_page)
        if "width:100%" not in compact or "max-width:none" not in compact:
            problems.append(".page 基础规则必须是 width:100%; max-width:none（铺满主区，不再居中限宽）")
    if base_head is None:
        problems.append("web/src/styles.css 缺少基础 .page-head 规则")
    else:
        compact = re.sub(r"\s+", "", base_head)
        if "flex-direction:column" in compact:
            problems.append(".page-head 基础规则不能是 column（页头单行，窄屏才换行）")
        if "flex-wrap:wrap" not in compact:
            problems.append(".page-head 基础规则需要 flex-wrap:wrap（窄屏右侧槽换到标题下方）")
    for token in (".tip-anchor{", ".tip-bubble{"):
        if token not in re.sub(r"\s+", "", css):
            problems.append(f"web/src/styles.css 缺少 {token[:-1]} 样式（统一 tooltip 气泡）")
    return problems


def main() -> int:
    problems = check_pages() + check_css()
    if problems:
        print("页面布局约定不符（docs/design/frontend-layout.md）：")
        for item in problems:
            print(f"  - {item}")
        return 1
    print("OK: 页面外壳符合布局约定（铺满主区 + 单行 PageHeader 或桌面窗口工具栏）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
