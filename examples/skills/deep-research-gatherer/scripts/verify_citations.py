#!/usr/bin/env python3
"""Verify citation integrity and contradiction reporting in a compiled Research Gatherer report.

Read-only verification helper for the `deep-research-gatherer` reference skill
(CAP-RESEARCH-GATHERER). Reads a compiled Markdown deliverable and optional JSON
bundle metadata and verifies:
  1. Every inline citation `[N]` emitted in synthesized findings resolves to a
     numbered `[N]` entry in `## References` (without false-positiving on
     bracketed numbers inside user queries, sub-questions, contradictions tables,
     code spans, or quoted claim bodies).
  2. Every reference entry records `tainted: true` and a non-empty `snapshot:`.
  3. When contradictions exist in metadata (or the report flags contradictions),
     a non-empty `## Contradictions` section is present.

Usage:
  python3 scripts/verify_citations.py --report <report.md> [--metadata <bundle.json>]
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path

SECTION_HEADING_RE = re.compile(r"^##\s+(.+?)\s*$", re.MULTILINE)
INLINE_CODE_RE = re.compile(r"`[^`]*`")
MD_LINK_RE = re.compile(r"\[[^\]]+\]\([^)]+\)")
# Strip double-quoted raw claim snippets (`"..."`) while leaving numeric inch marks (`32"`) intact.
QUOTED_TEXT_RE = re.compile(r'(?:^|(?<=[\s(]))"[^"\n]+"(?=$|[\s.,;:!?)\[])')
CONFIDENCE_SUFFIX_RE = re.compile(r"\s+\*\(confidence:\s*(?:high|medium|low)\)\*\s*$")
# Matches numeric inline citations `[N]` across single (`[1]`), adjacent (`[1][2]`),
# comma/space-separated (`[1], [2]`, `[1],[2]`, `[1] [2]`), parenthesized (`([1])`,
# `([1], [2])`), wrapped line-start (`^[1]`), and mid-bullet positions while ignoring
# identifier-attached array subscripts such as `arr[0]`.
PROSE_CITE_RE = re.compile(
    r"(?:^|(?<=[\s(\],;:\u2014\u2013/]))\[(\d+)\](?=$|[\s)\[,.;:!?/\u2014\u2013])"
)
REF_ENTRY_RE = re.compile(
    r"^\[(\d+)\]\s+.+?\(`kind:\s*[^`,]+`,\s*`snapshot:\s*([^`,]+)`,\s*`tainted:\s*(true|false)`\)\s*$"
)


def _split_sections(report_text: str) -> dict[str, str]:
    sections: dict[str, str] = {}
    matches = list(SECTION_HEADING_RE.finditer(report_text))
    if not matches:
        return sections
    for idx, match in enumerate(matches):
        name = match.group(1).strip().lower()
        start = match.end()
        end = matches[idx + 1].start() if idx + 1 < len(matches) else len(report_text)
        sections[name] = report_text[start:end]
    return sections


def _extract_inline_citations(report_text: str) -> list[int]:
    sections = _split_sections(report_text)
    prose_blocks: list[str] = []
    for key in ("findings by sub-question", "synthesis"):
        if key in sections:
            prose_blocks.append(sections[key])
    if not prose_blocks:
        # Exclude header metadata, Contradictions table, and References when parsing custom reports.
        excluded = {"contradictions", "references"}
        prose_blocks = [
            body for name, body in sections.items() if name not in excluded
        ]
        if not prose_blocks:
            ref_idx = report_text.find("## References")
            prose_blocks = [report_text[:ref_idx] if ref_idx >= 0 else report_text]

    cites: set[int] = set()
    for block in prose_blocks:
        in_fence = False
        for raw_line in block.splitlines():
            stripped = raw_line.strip()
            if stripped.startswith("```"):
                in_fence = not in_fence
                continue
            if in_fence or not stripped or stripped.startswith("#") or stripped.startswith("|") or stripped.startswith(">"):
                continue
            cleaned = CONFIDENCE_SUFFIX_RE.sub("", raw_line)
            cleaned = INLINE_CODE_RE.sub(" ", cleaned)
            cleaned = MD_LINK_RE.sub(" ", cleaned)
            cleaned = QUOTED_TEXT_RE.sub(" ", cleaned)
            for num in PROSE_CITE_RE.findall(cleaned):
                cites.add(int(num))
    return sorted(cites)


def verify_report(report_text: str, metadata: dict | None = None) -> dict:
    errors: list[str] = []

    sections = _split_sections(report_text)
    ref_text = sections.get("references")

    inline_cites = _extract_inline_citations(report_text)

    references: dict[int, dict[str, object]] = {}
    if ref_text is None:
        errors.append("missing '## References' section")
    else:
        for raw_line in ref_text.splitlines():
            line = raw_line.strip()
            if not line.startswith("["):
                continue
            m = REF_ENTRY_RE.match(line)
            if not m:
                errors.append(f"malformed reference line: {line}")
                continue
            num = int(m.group(1))
            snapshot = m.group(2).strip()
            tainted = m.group(3).strip().lower() == "true"
            references[num] = {"snapshot": snapshot, "tainted": tainted}
            if not snapshot:
                errors.append(f"reference [{num}] is missing snapshot blob SHA")
            if not tainted:
                errors.append(f"reference [{num}] must be marked tainted: true")

    for cite in inline_cites:
        if cite not in references:
            errors.append(f"dangling inline citation [{cite}] not found in References")

    expected_contradictions = 0
    if isinstance(metadata, dict):
        contras = metadata.get("contradictions") or []
        if isinstance(contras, list):
            expected_contradictions = len(contras)

    has_contra_heading = "contradictions" in sections
    if expected_contradictions > 0:
        if not has_contra_heading:
            errors.append("missing '## Contradictions' section despite flagged contradictions")
        else:
            for item in metadata.get("contradictions", []):
                topic = str(item.get("topic", "")).strip()
                if topic and topic not in report_text:
                    errors.append(f"contradiction topic {topic!r} missing from report")

    return {
        "ok": len(errors) == 0,
        "inline_citations": inline_cites,
        "references_count": len(references),
        "expected_contradictions": expected_contradictions,
        "errors": errors,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Verify citations in a Research Gatherer deliverable.")
    parser.add_argument("--report", required=True, help="Path to compiled Markdown deliverable")
    parser.add_argument("--metadata", help="Optional path to ResearchBundleView JSON metadata")
    args = parser.parse_args(argv)

    report_path = Path(args.report)
    if not report_path.is_file():
        print(json.dumps({"ok": False, "errors": [f"report not found: {report_path}"]}))
        return 2

    report_text = report_path.read_text(encoding="utf-8")
    metadata = None
    if args.metadata:
        meta_path = Path(args.metadata)
        if not meta_path.is_file():
            print(json.dumps({"ok": False, "errors": [f"metadata not found: {meta_path}"]}))
            return 2
        metadata = json.loads(meta_path.read_text(encoding="utf-8"))

    result = verify_report(report_text, metadata)
    print(json.dumps(result, indent=2, sort_keys=True))
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
