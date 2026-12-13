#!/bin/bash
# SPDX-License-Identifier: MIT
# AI-Generated: true
# Fill the website's docs collection from the docs in this repo.
#
# Simplified Chinese is the source; docs/en/<name>.md holds the English translation of the same
# page. Both go to the site as one file per language sharing a page name, so a page that has no
# translation yet falls back to Chinese with a visible notice instead of 404.
#
# The docs are written and reviewed here; the site only renders them, so its content directory is
# generated, never hand-edited:
#
#   ./scripts/sync-docs-to-website.sh ../website      # writes src/content/docs/silphium/*.md
#
# Title comes from the first H1, description from the first paragraph, order from the table below
# — that keeps the markdown free of frontmatter we would have to maintain twice.

set -euo pipefail

DEST_ROOT="${1:?usage: $0 <path-to-website-repo>}"
SRC_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$DEST_ROOT/src/content/docs/silphium"
[ -d "$DEST_ROOT/src" ] || { echo "Error: $DEST_ROOT does not look like the website repo" >&2; exit 1; }

mkdir -p "$OUT"
python3 - "$OUT" "$SRC_ROOT/docs" <<'PY'
import json, pathlib, re, sys

out = pathlib.Path(sys.argv[1])
docs = pathlib.Path(sys.argv[2])

# 站点发布哪几篇：源文件名 → 页面名与排序（顺序也是侧栏顺序）
# silphium 的文档都在 docs/ 根下，不分栏目；全部归到 design。
PLAN = [
    ("plan", "design-plan", 1),
    ("sessions", "design-sessions", 2),
    ("memory-redesign", "design-memory", 3),
    ("tui-design", "design-tui", 4),
    ("heron-runtime", "design-heron", 5),
]

# 源文件相对路径 → 页面名，用来把文档之间的相对链接改成站点地址
PAGES = {f"{name}.md": page for name, page, _ in PLAN}
SITE = "https://eomecon.com"
REPO = "https://github.com/eomecon/silphium/blob/main"


def rewrite_links(text, src_rel, lang):
    """文档之间的相对链接改成站点地址；仓库里其他文件改成 GitHub 地址。

    源文件在 docs/ 下，英文版在 docs/en/ —— 都按中文版的位置解析，
    否则英文版多一层目录，../ 会指到 docs/ 里去。
    """
    base = (docs / src_rel).parent
    repo_root = docs.parent

    def repl(match):
        target = match.group(1)
        if target.startswith(("http://", "https://", "#", "mailto:")):
            return match.group(0)
        path, _, anchor = target.partition("#")
        resolved = (base / path).resolve()
        suffix = f"#{anchor}" if anchor else ""
        try:
            rel = resolved.relative_to(docs.resolve()).as_posix()
        except ValueError:
            pass
        else:
            page = PAGES.get(rel)
            if page:
                return f"]({SITE}/{lang}/docs/silphium/{page}{suffix})"
            return f"]({REPO}/docs/{rel}{suffix})"
        # 仓库里文档以外的文件
        try:
            rel_repo = resolved.relative_to(repo_root.resolve()).as_posix()
        except ValueError:
            return match.group(0)
        return f"]({REPO}/{rel_repo}{suffix})"

    return re.sub(r"\]\(([^)\s]+)\)", repl, text)


def first_heading(text):
    for line in text.split("\n"):
        if line.startswith("# "):
            return line[2:].strip()
    return ""


def first_paragraph(text):
    body = re.sub(r"^# .*\n", "", text, count=1)
    for block in body.split("\n\n"):
        b = block.strip()
        if not b or b.startswith(("#", "|", "```", ">", "-", "*")) or re.match(r"^\d+\.", b):
            continue
        b = re.sub(r"\[([^\]]+)\]\([^)]+\)", r"\1", b)
        b = re.sub(r"[`*_]", "", b).replace("\n", " ")
        return b[:160]
    return ""


count = {"zh": 0, "en": 0}
missing = []
for name, page, order in PLAN:
    src_rel = f"{name}.md"
    for lang, root in (("zh", docs), ("en", docs / "en")):
        # 英文版只在 docs/en/<name>.md 存在时发布，缺失就交给站点回退
        path = root / src_rel
        if not path.exists():
            if lang == "en":
                missing.append(src_rel)
            continue
        text = rewrite_links(path.read_text(), src_rel, lang)
        title = first_heading(text) or name
        # 标题由页面渲染（<h1>），正文里的一级标题要去掉，否则页面上会出现两行标题
        body = re.sub(r"\A#[ \t]+[^\n]*\n+", "", text, count=1)
        front = "\n".join([
            "---",
            f"title: {json.dumps(title, ensure_ascii=False)}",
            f"description: {json.dumps(first_paragraph(text) or title, ensure_ascii=False)}",
            f"page: {page}",
            "section: design",
            f"order: {order}",
            f"lang: {lang}",
            "---",
            "",
        ])
        # 简体是 <page>.md，其他语言加 -<lang> 后缀：glob loader 会把 .en 当语言剥离，
        # 那样两种语言的页面名会撞车，条目被丢掉
        filename = f"{page}.md" if lang == "zh" else f"{page}-{lang}.md"
        (out / filename).write_text(front + body)
        count[lang] += 1

print(f"wrote {count['zh']} zh + {count['en']} en doc(s) to {out}")
if missing:
    print("no English translation yet (site shows Chinese with a notice): " + ", ".join(missing))
PY
