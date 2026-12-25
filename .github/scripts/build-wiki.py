#!/usr/bin/env python3
"""Turn docs/*.md into GitHub wiki pages: build-wiki.py <docs dir> <output dir>."""
import re
import sys
from pathlib import Path

REPO = "https://github.com/thbits/naviClaude"
NOTE = f"Generated from [docs/]({REPO}/tree/main/docs). Edit there: changes made in the wiki are overwritten."


def page(stem):
    return "Home" if stem == "README" else stem[:1].upper() + stem[1:]


def main(src, out):
    docs = sorted(src.glob("*.md"))
    if not docs:
        sys.exit(f"no pages in {src}")
    stems = {d.stem for d in docs}

    def link(m):
        target, _, anchor = m[1].partition("#")
        if not target or re.match(r"[a-z]+:", target):
            return m[0]
        anchor = f"#{anchor}" if anchor else ""
        if target.endswith(".md") and target[:-3] in stems:
            return f"]({REPO}/wiki/{page(target[:-3])}{anchor})"
        if target.startswith("../"):
            return f"]({REPO}/blob/main/{target[3:]}{anchor})"
        return f"]({REPO}/tree/main/docs/{target}{anchor})"

    out.mkdir(parents=True, exist_ok=True)
    for old in out.glob("*.md"):
        old.unlink()
    for d in docs:
        text = d.read_text(encoding="utf-8")
        # The wiki shows its own title and sidebar.
        text = re.sub(r"\A(\[Docs index\]\(README\.md\)\s+)?# .*\n+", "", text)
        text = re.sub(r"\]\(([^)\s]+)\)", link, text)
        (out / f"{page(d.stem)}.md").write_text(text, encoding="utf-8")

    order = re.findall(r"^- \[([^\]]+)\]\(([^)]+)\.md\)", (src / "README.md").read_text(encoding="utf-8"), re.M)
    nav = [f"- [Home]({REPO}/wiki)"] + [f"- [{t}]({REPO}/wiki/{page(s)})" for t, s in order]
    (out / "_Sidebar.md").write_text("\n".join(nav) + "\n", encoding="utf-8")
    (out / "_Footer.md").write_text(NOTE + "\n", encoding="utf-8")


main(Path(sys.argv[1]), Path(sys.argv[2]))
