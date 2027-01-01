import type { ReactNode } from "react";

type Alignment = "left" | "center" | "right" | undefined;

interface ListItem {
  text: string;
  blocks: Block[];
}

type Block =
  | { kind: "paragraph"; text: string }
  | { kind: "heading"; level: number; text: string }
  | { kind: "code"; lang: string; text: string }
  | { kind: "quote"; blocks: Block[] }
  | { kind: "list"; ordered: boolean; start: number; items: ListItem[] }
  | { kind: "hr" }
  | { kind: "table"; headers: string[]; align: Alignment[]; rows: string[][] };

interface Fence {
  char: string;
  length: number;
  lang: string;
}

interface ListMarker {
  indent: number;
  ordered: boolean;
  start: number;
  text: string;
}

interface LinkParts {
  label: string;
  url: string | null;
  end: number;
}

export function Markdown({ content }: { content: string }): ReactNode {
  if (!content) return null;
  return <>{renderBlocks(parseBlocks(content))}</>;
}

// InlineMarkdown renders one line of inline Markdown (bold, italic, code,
// links, <font color>): used for event titles, where a leading heading marker
// such as "#### " is dropped and line breaks collapse to spaces.
export function InlineMarkdown({ content }: { content: string }): ReactNode {
  if (!content) return null;
  const inline = content
    .replace(/\r\n?/g, "\n")
    .trim()
    .replace(/^#{1,6}\s+/, "")
    .replace(/\s*\n\s*/g, " ");
  return <>{renderInline(inline)}</>;
}

const fontOpenRe = /^<font\s+color\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))\s*>/i;
const brRe = /^<br\s*\/?>/i;
const safeColorRe = /^(#[0-9a-fA-F]{3,8}|[a-zA-Z]{3,20})$/;

function parseBlocks(source: string): Block[] {
  const lines = source.replace(/\r\n?/g, "\n").split("\n");
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (!line.trim()) {
      i++;
      continue;
    }

    const fence = matchFence(line);
    if (fence) {
      i = parseCodeBlock(lines, i, fence, blocks);
      continue;
    }

    const heading = matchHeading(line);
    if (heading) {
      blocks.push(heading);
      i++;
      continue;
    }

    if (isHorizontalRule(line)) {
      blocks.push({ kind: "hr" });
      i++;
      continue;
    }

    if (isQuoteLine(line)) {
      i = parseQuote(lines, i, blocks);
      continue;
    }

    const table = parseTable(lines, i);
    if (table) {
      blocks.push(table.block);
      i = table.next;
      continue;
    }

    if (matchListMarker(line)) {
      const parsed = parseList(lines, i);
      blocks.push(parsed.block);
      i = parsed.next;
      continue;
    }

    i = parseParagraph(lines, i, blocks);
  }

  return blocks;
}

function matchFence(line: string): Fence | null {
  const match = /^\s{0,3}(`{3,}|~{3,})\s*(.*)$/.exec(line);
  if (!match) return null;
  const marker = match[1] ?? "";
  const info = match[2] ?? "";
  return {
    char: marker.charAt(0),
    length: marker.length,
    lang: info.trim().split(/\s+/)[0] ?? "",
  };
}

function isClosingFence(line: string, fence: Fence): boolean {
  const trimmed = line.trim();
  let count = 0;
  while (trimmed.charAt(count) === fence.char) count++;
  return count >= fence.length && trimmed.slice(count).trim() === "";
}

function parseCodeBlock(
  lines: string[],
  start: number,
  fence: Fence,
  blocks: Block[],
): number {
  const code: string[] = [];
  let i = start + 1;
  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (isClosingFence(line, fence)) {
      i++;
      break;
    }
    code.push(line);
    i++;
  }
  blocks.push({ kind: "code", lang: fence.lang, text: code.join("\n") });
  return i;
}

function matchHeading(
  line: string,
): { kind: "heading"; level: number; text: string } | null {
  const match = /^\s{0,3}(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/.exec(line);
  if (!match) return null;
  const hashes = match[1] ?? "";
  return { kind: "heading", level: hashes.length, text: match[2] ?? "" };
}

function isHorizontalRule(line: string): boolean {
  return /^\s{0,3}([-*_])(?:[ \t]*\1){2,}\s*$/.test(line);
}

function isQuoteLine(line: string): boolean {
  return /^\s{0,3}>/.test(line);
}

function parseQuote(lines: string[], start: number, blocks: Block[]): number {
  const inner: string[] = [];
  let i = start;
  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (!isQuoteLine(line)) break;
    inner.push(line.replace(/^\s{0,3}>\s?/, ""));
    i++;
  }
  blocks.push({ kind: "quote", blocks: parseBlocks(inner.join("\n")) });
  return i;
}

function parseTable(
  lines: string[],
  start: number,
): { block: Block; next: number } | null {
  const headerLine = lines[start] ?? "";
  const delimiterLine = lines[start + 1] ?? "";
  if (!headerLine.includes("|") || !delimiterLine.includes("-")) return null;

  const headers = splitTableRow(headerLine);
  const align = parseTableDelimiter(delimiterLine);
  if (!align || align.length !== headers.length) return null;

  const rows: string[][] = [];
  let i = start + 2;
  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (!line.trim() || !line.includes("|")) break;
    const cells = splitTableRow(line);
    while (cells.length < headers.length) cells.push("");
    rows.push(cells.slice(0, headers.length));
    i++;
  }
  return {
    block: { kind: "table", headers, align, rows },
    next: i,
  };
}

function splitTableRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith("|")) trimmed = trimmed.slice(1);
  if (trimmed.endsWith("|") && !trimmed.endsWith("\\|")) {
    trimmed = trimmed.slice(0, -1);
  }
  const cells: string[] = [];
  let current = "";
  let codeTicks = 0;
  for (let i = 0; i < trimmed.length; i++) {
    const ch = trimmed.charAt(i);
    if (ch === "\\" && codeTicks === 0 && i + 1 < trimmed.length) {
      const next = trimmed.charAt(i + 1);
      if (next === "|") {
        current += "|";
        i++;
        continue;
      }
      current += ch;
      continue;
    }
    if (ch === "`") {
      let count = 1;
      while (trimmed.charAt(i + count) === "`") count++;
      if (codeTicks === 0) codeTicks = count;
      else if (codeTicks === count) codeTicks = 0;
      current += trimmed.slice(i, i + count);
      i += count - 1;
      continue;
    }
    if (ch === "|" && codeTicks === 0) {
      cells.push(current.trim());
      current = "";
      continue;
    }
    current += ch;
  }
  cells.push(current.trim());
  return cells;
}

function parseTableDelimiter(line: string): Alignment[] | null {
  const cells = splitTableRow(line);
  if (cells.length === 0) return null;
  const alignments: Alignment[] = [];
  for (const cell of cells) {
    if (!/^:?-{3,}:?$/.test(cell)) return null;
    const left = cell.startsWith(":");
    const right = cell.endsWith(":");
    alignments.push(
      left && right ? "center" : right ? "right" : left ? "left" : undefined,
    );
  }
  return alignments;
}

function indentWidth(line: string): number {
  let width = 0;
  for (let i = 0; i < line.length; i++) {
    const ch = line.charAt(i);
    if (ch === " ") width++;
    else if (ch === "\t") width += 4;
    else break;
  }
  return width;
}

function stripIndent(line: string, width: number): string {
  let i = 0;
  let consumed = 0;
  while (i < line.length && consumed < width) {
    const ch = line.charAt(i);
    if (ch === " ") {
      consumed++;
      i++;
    } else if (ch === "\t") {
      consumed += 4;
      i++;
    } else {
      break;
    }
  }
  return line.slice(i);
}

function matchListMarker(line: string): ListMarker | null {
  const match = /^([ \t]*)([-+*]|\d+[.)])[ \t]+(.*)$/.exec(line);
  if (!match) return null;
  const marker = match[2] ?? "";
  const ordered = /\d/.test(marker);
  const start = ordered ? Number.parseInt(marker, 10) || 1 : 1;
  return {
    indent: indentWidth(match[1] ?? ""),
    ordered,
    start,
    text: match[3] ?? "",
  };
}

function parseList(
  lines: string[],
  start: number,
): { block: Block; next: number } {
  const first = matchListMarker(lines[start] ?? "");
  if (!first) return { block: { kind: "paragraph", text: lines[start] ?? "" }, next: start + 1 };

  const baseIndent = first.indent;
  const ordered = first.ordered;
  const listStart = first.start;
  const items: ListItem[] = [];
  let i = start;

  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (!line.trim()) {
      let next = i + 1;
      while (next < lines.length && !(lines[next] ?? "").trim()) next++;
      if (next < lines.length) {
        const nextIndent = indentWidth(lines[next] ?? "");
        const nextMarker = matchListMarker(lines[next] ?? "");
        if (nextIndent > baseIndent) {
          i = next;
          continue;
        }
        if (nextMarker && nextMarker.indent === baseIndent && nextMarker.ordered === ordered) {
          i = next;
          continue;
        }
      }
      break;
    }

    const marker = matchListMarker(line);
    const indent = indentWidth(line);

    if (marker && indent <= baseIndent) {
      if (indent < baseIndent || marker.ordered !== ordered) break;
      items.push({ text: marker.text, blocks: [] });
      i++;
      continue;
    }

    const currentItem = items[items.length - 1];
    if (!currentItem) break;

    if (marker && indent > baseIndent) {
      const nested: string[] = [];
      let j = i;
      while (j < lines.length) {
        const nestedLine = lines[j] ?? "";
        if (!nestedLine.trim()) {
          let next = j + 1;
          while (next < lines.length && !(lines[next] ?? "").trim()) next++;
          if (next < lines.length && indentWidth(lines[next] ?? "") > baseIndent) {
            nested.push("");
            j++;
            continue;
          }
          break;
        }
        if (indentWidth(nestedLine) <= baseIndent) break;
        nested.push(stripIndent(nestedLine, marker.indent));
        j++;
      }
      currentItem.blocks.push(...parseBlocks(nested.join("\n")));
      i = j;
      continue;
    }

    if (indent > baseIndent) {
      const continuation = stripIndent(
        line,
        Math.min(indent, baseIndent + 2),
      ).trim();
      currentItem.text += "\n" + continuation;
      i++;
      continue;
    }

    break;
  }

  return {
    block: { kind: "list", ordered, start: listStart, items },
    next: i,
  };
}

function isBlockStart(lines: string[], index: number): boolean {
  const line = lines[index] ?? "";
  if (!line.trim()) return true;
  if (matchFence(line) || matchHeading(line) || isHorizontalRule(line) || isQuoteLine(line) || matchListMarker(line)) {
    return true;
  }
  return Boolean(parseTable(lines, index));
}

function parseParagraph(
  lines: string[],
  start: number,
  blocks: Block[],
): number {
  const paragraph: string[] = [];
  let i = start;
  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (!line.trim()) break;
    if (paragraph.length > 0 && isBlockStart(lines, i)) break;
    paragraph.push(line.trim());
    i++;
  }
  blocks.push({ kind: "paragraph", text: paragraph.join("\n") });
  return i;
}

function renderBlocks(blocks: Block[]): ReactNode[] {
  return blocks.map((block, index) => {
    switch (block.kind) {
      case "paragraph":
        return <p key={index}>{renderInline(block.text)}</p>;
      case "heading": {
        const Tag = `h${block.level}` as "h1" | "h2" | "h3" | "h4" | "h5" | "h6";
        return <Tag key={index}>{renderInline(block.text)}</Tag>;
      }
      case "code":
        return (
          <div key={index} className="md-code-block">
            {block.lang && <div className="md-code-lang">{block.lang}</div>}
            <pre>
              <code>{block.text}</code>
            </pre>
          </div>
        );
      case "quote":
        return <blockquote key={index}>{renderBlocks(block.blocks)}</blockquote>;
      case "list": {
        const items = block.items.map((item, itemIndex) => (
          <li key={itemIndex}>
            {item.text ? renderInline(item.text) : null}
            {item.blocks.length > 0 && renderBlocks(item.blocks)}
          </li>
        ));
        if (block.ordered) {
          return (
            <ol key={index} start={block.start !== 1 ? block.start : undefined}>
              {items}
            </ol>
          );
        }
        return <ul key={index}>{items}</ul>;
      }
      case "hr":
        return <hr key={index} />;
      case "table":
        return (
          <div key={index} className="md-table-wrap">
            <table>
              <thead>
                <tr>
                  {block.headers.map((header, cellIndex) => (
                    <th
                      key={cellIndex}
                      style={
                        block.align[cellIndex]
                          ? { textAlign: block.align[cellIndex] }
                          : undefined
                      }
                    >
                      {renderInline(header)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {block.rows.map((row, rowIndex) => (
                  <tr key={rowIndex}>
                    {row.map((cell, cellIndex) => (
                      <td
                        key={cellIndex}
                        style={
                          block.align[cellIndex]
                            ? { textAlign: block.align[cellIndex] }
                            : undefined
                        }
                      >
                        {renderInline(cell)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
    }
  });
}

function renderInline(text: string, allowLinks = true): ReactNode[] {
  const nodes: ReactNode[] = [];
  let buffer = "";
  let key = 0;
  let i = 0;

  const flush = () => {
    if (buffer) {
      nodes.push(buffer);
      buffer = "";
    }
  };

  while (i < text.length) {
    const ch = text.charAt(i);

    if (ch === "\\" && i + 1 < text.length) {
      const next = text.charAt(i + 1);
      if (/[\\`*_{}[\]()#+\-.!~>]/.test(next)) {
        buffer += next;
        i += 2;
        continue;
      }
    }

    if (ch === "\n") {
      flush();
      nodes.push(<br key={key++} />);
      i++;
      continue;
    }

    if (ch === "`") {
      let ticks = 1;
      while (text.charAt(i + ticks) === "`") ticks++;
      const fence = "`".repeat(ticks);
      const end = text.indexOf(fence, i + ticks);
      if (end !== -1) {
        flush();
        let code = text.slice(i + ticks, end);
        if (code.length > 1 && code.startsWith(" ") && code.endsWith(" ") && code.trim() !== "") {
          code = code.slice(1, -1);
        }
        nodes.push(
          <code key={key++} className="md-inline-code">
            {code}
          </code>,
        );
        i = end + ticks;
        continue;
      }
      buffer += fence;
      i += ticks;
      continue;
    }

    if (ch === "!" && text.charAt(i + 1) === "[") {
      const image = parseLink(text, i + 1);
      if (image) {
        flush();
        if (image.url) {
          nodes.push(
            <img
              key={key++}
              className="md-image"
              src={image.url}
              alt={image.label}
              loading="lazy"
              referrerPolicy="no-referrer"
            />,
          );
        } else {
          nodes.push(image.label);
        }
        i = image.end;
        continue;
      }
    }

    if (allowLinks && ch === "[") {
      const link = parseLink(text, i);
      if (link) {
        flush();
        if (link.url) {
          nodes.push(
            <a
              key={key++}
              href={link.url}
              target="_blank"
              rel="noreferrer noopener"
            >
              {renderInline(link.label, false)}
            </a>,
          );
        } else {
          nodes.push(renderInline(link.label, false));
        }
        i = link.end;
        continue;
      }
    }

    if (ch === "<") {
      const rest = text.slice(i);
      const br = brRe.exec(rest);
      if (br) {
        flush();
        nodes.push(<br key={key++} />);
        i += br[0].length;
        continue;
      }
      const fontOpen = fontOpenRe.exec(rest);
      if (fontOpen) {
        const openLen = fontOpen[0].length;
        const closeIdx = text.toLowerCase().indexOf("</font>", i + openLen);
        if (closeIdx !== -1) {
          const color = (fontOpen[1] ?? fontOpen[2] ?? fontOpen[3] ?? "").trim();
          const inner = text.slice(i + openLen, closeIdx);
          flush();
          nodes.push(
            <span
              key={key++}
              style={safeColorRe.test(color) ? { color } : undefined}
            >
              {renderInline(inner, allowLinks)}
            </span>,
          );
          i = closeIdx + "</font>".length;
          continue;
        }
        // Unclosed <font ...>: drop the opening tag and keep the rest as text.
        i += openLen;
        continue;
      }
      const close = text.indexOf(">", i + 1);
      if (close !== -1) {
        const inner = text.slice(i + 1, close).trim();
        if (/^(https?:\/\/|mailto:)/i.test(inner)) {
          flush();
          const url = safeUrl(inner, false);
          if (url) {
            nodes.push(
              <a
                key={key++}
                href={url}
                target="_blank"
                rel="noreferrer noopener"
              >
                {inner}
              </a>,
            );
          } else {
            nodes.push(inner);
          }
          i = close + 1;
          continue;
        }
      }
    }

    if (text.startsWith("**", i) || text.startsWith("__", i)) {
      const marker = text.slice(i, i + 2);
      if (canOpenMarker(text, i, marker)) {
        const end = findClosingMarker(text, i + 2, marker);
        if (end !== -1) {
          flush();
          nodes.push(
            <strong key={key++}>
              {renderInline(text.slice(i + 2, end), allowLinks)}
            </strong>,
          );
          i = end + 2;
          continue;
        }
      }
      buffer += marker;
      i += 2;
      continue;
    }

    if (text.startsWith("~~", i)) {
      const end = findClosingMarker(text, i + 2, "~~");
      if (end !== -1) {
        flush();
        nodes.push(<del key={key++}>{renderInline(text.slice(i + 2, end), allowLinks)}</del>);
        i = end + 2;
        continue;
      }
      buffer += "~~";
      i += 2;
      continue;
    }

    if (ch === "*" || ch === "_") {
      if (canOpenMarker(text, i, ch)) {
        const end = findClosingMarker(text, i + 1, ch);
        if (end !== -1) {
          flush();
          nodes.push(<em key={key++}>{renderInline(text.slice(i + 1, end), allowLinks)}</em>);
          i = end + 1;
          continue;
        }
      }
    }

    buffer += ch;
    i++;
  }

  flush();
  return nodes;
}

function canOpenMarker(text: string, index: number, marker: string): boolean {
  const next = text.charAt(index + marker.length);
  if (!next || /\s/.test(next)) return false;
  if (marker.charAt(0) === "_") {
    const prev = text.charAt(index - 1);
    if (/[A-Za-z0-9]/.test(prev)) return false;
  }
  return true;
}

function findClosingMarker(text: string, from: number, marker: string): number {
  let i = from;
  while (i < text.length) {
    const ch = text.charAt(i);
    if (ch === "\\") {
      i += 2;
      continue;
    }
    if (text.startsWith(marker, i)) {
      const before = text.charAt(i - 1);
      const after = text.charAt(i + marker.length);
      if (before && !/\s/.test(before)) {
        if (marker.length === 1) {
          if (before !== marker && after !== marker) return i;
        } else if (after !== marker.charAt(0)) {
          if (marker.charAt(0) !== "_" || !/[A-Za-z0-9]/.test(after)) return i;
        }
      }
    }
    i++;
  }
  return -1;
}

function parseLink(text: string, start: number): LinkParts | null {
  if (text.charAt(start) !== "[") return null;
  let i = start + 1;
  let depth = 1;
  while (i < text.length && depth > 0) {
    const ch = text.charAt(i);
    if (ch === "\\") {
      i += 2;
      continue;
    }
    if (ch === "[") depth++;
    else if (ch === "]") depth--;
    if (depth === 0) break;
    i++;
  }
  if (depth !== 0) return null;

  const label = text.slice(start + 1, i);
  if (text.charAt(i + 1) !== "(") return null;

  let j = i + 2;
  let parens = 1;
  while (j < text.length && parens > 0) {
    const ch = text.charAt(j);
    if (ch === "\\") {
      j += 2;
      continue;
    }
    if (ch === "(") parens++;
    else if (ch === ")") parens--;
    if (parens === 0) break;
    j++;
  }
  if (parens !== 0) return null;

  const raw = text.slice(i + 2, j).trim();
  let url: string | null = null;
  if (raw) {
    let destination = raw;
    if (raw.startsWith("<")) {
      const close = raw.indexOf(">");
      destination = close === -1 ? raw.slice(1) : raw.slice(1, close);
    } else {
      destination = raw.split(/\s+/)[0] ?? "";
    }
    url = safeUrl(destination, true);
  }
  return { label, url, end: j + 1 };
}

function safeUrl(raw: string, allowRelative: boolean): string | null {
  const trimmed = raw.trim();
  if (!trimmed || /[\u0000-\u0020\u007f]/.test(trimmed)) return null;
  if (/^(https?:\/\/|mailto:)/i.test(trimmed)) return trimmed;
  if (allowRelative && trimmed.startsWith("#")) return trimmed;
  if (allowRelative && trimmed.startsWith("/") && !trimmed.startsWith("//")) {
    return trimmed;
  }
  return null;
}
