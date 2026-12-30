import { copyButton, el, icon } from "./ui.js";

// markdown turns Claude's Markdown into DOM nodes, never HTML text. Unknown syntax stays as written.
export function markdown(src) {
  const lines = src.replace(/\r/g, "").split("\n");
  const out = [];
  let i = 0;
  let para = [];
  const flush = () => { if (para.length) out.push(el("p", { dir: "auto" }, inline(para.join("\n")))); para = []; };
  while (i < lines.length) {
    const line = lines[i];
    const fence = line.match(/^\s*(`{3,}|~{3,})/);
    if (fence) {
      flush();
      const body = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith(fence[1]); i++) body.push(lines[i]);
      i++;
      const code = body.join("\n");
      out.push(el("div.code", null, el("pre", { tabIndex: 0 }, el("code", null, code)), copyButton(() => code)));
      continue;
    }
    const head = line.match(/^(#{1,6})\s+(.*)$/);
    if (head) { flush(); out.push(el(head[1].length < 3 ? "h3" : "h4", { dir: "auto" }, inline(head[2]))); i++; continue; }
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { flush(); out.push(el("hr")); i++; continue; }
    if (/^\s*\|.*\|\s*$/.test(line) && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(lines[i + 1] ?? "")) {
      flush();
      const cells = (l) => l.trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
      const header = cells(line);
      const rows = [];
      for (i += 2; i < lines.length && /^\s*\|/.test(lines[i]); i++) rows.push(cells(lines[i]));
      out.push(el("div.table", { tabIndex: 0 }, el("table", null,
        el("thead", null, el("tr", null, header.map((c) => el("th", { dir: "auto" }, inline(c))))),
        el("tbody", null, rows.map((r) => el("tr", null, r.map((c) => el("td", { dir: "auto" }, inline(c)))))))));
      continue;
    }
    if (/^\s*>/.test(line)) {
      flush();
      const body = [];
      for (; i < lines.length && /^\s*>/.test(lines[i]); i++) body.push(lines[i].replace(/^\s*>\s?/, ""));
      out.push(el("blockquote", null, markdown(body.join("\n"))));
      continue;
    }
    if (item(line)) { flush(); const [list, next] = parseList(lines, i); out.push(list); i = next; continue; }
    if (!line.trim()) { flush(); i++; continue; }
    para.push(line);
    i++;
  }
  flush();
  return out;
}

const item = (l) => l.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)$/);

function parseList(lines, i) {
  const first = item(lines[i]);
  const indent = first[1].length;
  const ordered = /\d/.test(first[2]);
  const list = el(ordered ? "ol" : "ul", ordered ? { dir: "auto", start: parseInt(first[2], 10) } : { dir: "auto" });
  while (i < lines.length) {
    const m = item(lines[i]);
    if (!m || m[1].length < indent || (m[1].length === indent && /\d/.test(m[2]) !== ordered)) break;
    if (m[1].length > indent) {
      const [sub, next] = parseList(lines, i);
      (list.lastElementChild ?? list).append(sub);
      i = next;
      continue;
    }
    const box = m[3].match(/^\[([ xX])\]\s+(.*)$/);
    const text = [box ? box[2] : m[3]];
    // Indented lines belong to the item; a blank line ends it unless more of the list follows.
    for (i++; i < lines.length && !item(lines[i]) && /^\s+\S/.test(lines[i]); i++) text.push(lines[i].trim());
    list.append(el(box ? "li.todo" : "li", null, box && icon(box[1] === " " ? "todo" : "todone", box[1] === " " ? "dim" : "ok"), inline(text.join("\n"))));
    if (!lines[i]?.trim() && item(lines[i + 1] ?? "")) i++;
  }
  return [list, i];
}

const TOKEN = /(`+)([\s\S]*?[^`])\1(?!`)|\*\*(\S(?:[\s\S]*?\S)?)\*\*|(?<![\w*])\*(\S(?:[^*\n]*?\S)?)\*(?![\w*])|~~(\S[\s\S]*?)~~|\[([^\]\n]+)\]\((\S+?)\)|(https?:\/\/[^\s<>)\]"'`]*[^\s<>)\]"'`.,;:!?])/g;

function inline(text) {
  const out = [];
  let last = 0;
  for (const m of text.matchAll(TOKEN)) {
    if (m.index > last) out.push(text.slice(last, m.index));
    last = m.index + m[0].length;
    if (m[2] !== undefined) out.push(el("code", { dir: "ltr" }, m[2].trim() || m[2]));
    else if (m[3] !== undefined) out.push(el("strong", null, inline(m[3])));
    else if (m[4] !== undefined) out.push(el("em", null, inline(m[4])));
    else if (m[5] !== undefined) out.push(el("s", null, inline(m[5])));
    else if (m[6] !== undefined) out.push(link(m[7], inline(m[6])) ?? m[0]);
    else out.push(link(m[8], [m[8]]) ?? m[0]);
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}
// link allows web addresses only; a file path or another scheme shows as plain text.
function link(href, kids) {
  if (!/^https?:\/\//i.test(href)) return el("span.path", null, kids);
  return el("a", { href, target: "_blank", rel: "noopener noreferrer" }, kids);
}
