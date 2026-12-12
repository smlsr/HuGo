#!/usr/bin/env python3
"""Verify citation integrity and contradiction reporting in a compiled Research Gatherer report.

Read-only verification helper for the `deep-research-gatherer` reference skill
(CAP-RESEARCH-GATHERER). Reads a compiled Markdown deliverable and optional JSON
bundle metadata and verifies:
  1. Every inline citation `[N]` resolves to a numbered `[N]` entry in `## References`.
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

INLINE_CITE_RE = re.compile(r"(?<!^)\[(\d+)\]")
REF_ENTRY_RE = re.compile(
    r"^\[(\d+)\]\s+.+?\(`kind:\s*[^`,]+`,\s*`snapshot:\s*([^`,]+)`,\s*`tainted:\s*(true|false)`\)\s*$"
)


def verify_report(report_text: str, metadata: dict | None = None) -> dict:
    errors: list[str] = []

    ref_section_idx = report_text.find("## References")
    body_text = report_text[:ref_section_idx] if ref_section_idx >= 0 else report_text
    ref_text = report_text[ref_section_idx:] if ref_section_idx >= 0 else ""

    inline_cites = sorted({int(m.group(1)) for m in INLINE_CITE_RE.finditer(body_text)})

    references: dict[int, dict[str, object]] = {}
    if ref_section_idx < 0:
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

    has_contra_heading = "## Contradictions" in report_text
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
