#!/usr/bin/env bash
# Builds deterministic Markdown release notes for a named release (R0..R5)
# from releases/<R>.yaml and each ticket's `releaseNotes` in HUGO/tickets/HUGO_TICKETS.json.
#
# Usage:
#   scripts/release/notes.sh --release R1 [--repo DIR] [--manifests-dir DIR]
#     [--pack-json PATH] [--audience all|customer|internal]
#     [--visibility all|announce|silent] [--out FILE]
set -euo pipefail
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

release_id="${R:-}"
repo_dir="${RELEASE_REPO:-$REPO_ROOT}"
manifests_dir="${RELEASE_MANIFESTS_DIR:-}"
pack_json="${RELEASE_PACK_JSON:-}"
audience="${AUDIENCE:-all}"
visibility="${VISIBILITY:-all}"
out_file="${OUT:-}"

usage() {
  cat >&2 <<'EOF'
usage: scripts/release/notes.sh --release <R0..R5> [--repo DIR] [--manifests-dir DIR]
       [--pack-json PATH] [--audience all|customer|internal]
       [--visibility all|announce|silent] [--out FILE]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --release|-r)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      release_id="$2"
      shift 2
      ;;
    --repo)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      repo_dir="$2"
      shift 2
      ;;
    --manifests-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      manifests_dir="$2"
      shift 2
      ;;
    --pack-json)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      pack_json="$2"
      shift 2
      ;;
    --audience)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      audience="$2"
      shift 2
      ;;
    --visibility)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      visibility="$2"
      shift 2
      ;;
    --out)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      out_file="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
    *)
      if [ -z "$release_id" ]; then
        release_id="$1"
        shift
      else
        echo "error: unexpected argument '$1'" >&2
        usage
        exit 2
      fi
      ;;
  esac
done

if [ -z "$release_id" ]; then
  echo "error: --release <R0..R5> (or R=<id>) is required" >&2
  usage
  exit 2
fi
if [[ ! "$release_id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
  echo "error: invalid release id '$release_id'" >&2
  exit 2
fi

case "$audience" in
  all|customer|internal) ;;
  *) echo "error: invalid --audience '$audience' (expected all, customer, or internal)" >&2; exit 2 ;;
esac
case "$visibility" in
  all|announce|silent) ;;
  *) echo "error: invalid --visibility '$visibility' (expected all, announce, or silent)" >&2; exit 2 ;;
esac

[ -d "$repo_dir" ] || { echo "error: repository directory not found: $repo_dir" >&2; exit 1; }
repo_dir="$(cd "$repo_dir" && pwd)"
if [ -z "$manifests_dir" ]; then
  manifests_dir="$repo_dir/releases"
else
  [ -d "$manifests_dir" ] || { echo "error: manifests directory not found: $manifests_dir" >&2; exit 1; }
  manifests_dir="$(cd "$manifests_dir" && pwd)"
fi
if [ -z "$pack_json" ]; then
  if [ -r "$repo_dir/HUGO/tickets/HUGO_TICKETS.json" ]; then
    pack_json="$repo_dir/HUGO/tickets/HUGO_TICKETS.json"
  else
    pack_json="$REPO_ROOT/HUGO/tickets/HUGO_TICKETS.json"
  fi
fi

manifest_file="${manifests_dir}/${release_id}.yaml"
lock_file="${manifests_dir}/${release_id}.lock.json"

if [ ! -r "$manifest_file" ]; then
  echo "error: release manifest not found: $manifest_file" >&2
  exit 1
fi
if [ ! -r "$pack_json" ]; then
  echo "error: ticket pack JSON not found: $pack_json" >&2
  exit 1
fi

buildinfo_script="$repo_dir/scripts/buildinfo.sh"
if [ ! -x "$buildinfo_script" ]; then
  buildinfo_script="$REPO_ROOT/scripts/buildinfo.sh"
fi

# Compute fallback current version from scripts/buildinfo.sh when no lockfile exists.
fallback_version=""
if [ -x "$buildinfo_script" ]; then
  fallback_version="$(BUILDINFO_ROOT="$repo_dir" "$buildinfo_script" --version)"
fi

rendered="$(python3 - "$manifest_file" "$pack_json" "$lock_file" "$release_id" "$audience" "$visibility" "$fallback_version" <<'PY'
import json
import os
import sys
import yaml

manifest_file, pack_json, lock_file, release_id, audience_filter, vis_filter, fallback_version = sys.argv[1:8]

manifest = yaml.safe_load(open(manifest_file, encoding="utf-8"))
if not isinstance(manifest, dict) or str(manifest.get("id", "")).strip() != release_id:
    sys.exit(f"error: invalid manifest or id mismatch in {manifest_file}")

pack_data = json.load(open(pack_json, encoding="utf-8"))
pack_list = pack_data["tickets"] if isinstance(pack_data, dict) and "tickets" in pack_data else pack_data
pack_by_id = {t["tempId"]: t for t in pack_list if isinstance(t, dict) and t.get("tempId")}

title = str(manifest.get("title", release_id)).strip()
description = str(manifest.get("description", "")).strip()
gates = manifest.get("gates") or []
raw_tickets = manifest.get("tickets") or []

version_display = fallback_version
cut_state = "unreleased"
lock_commit = ""
if os.path.isfile(lock_file):
    with open(lock_file, encoding="utf-8") as lf:
        lock_doc = json.load(lf)
    if isinstance(lock_doc, dict) and lock_doc.get("version"):
        version_display = str(lock_doc["version"])
        cut_state = "cut"
        lock_commit = str(lock_doc.get("commit", ""))
if not version_display:
    sys.exit("error: unable to resolve version from lockfile or scripts/buildinfo.sh")

entries = []
for item in raw_tickets:
    if isinstance(item, dict):
        tid = str(item.get("id", "")).strip()
        fallback_summary = str(item.get("summary", "")).strip()
    else:
        tid = str(item).strip()
        fallback_summary = ""
    if not tid:
        continue
    ticket_obj = pack_by_id.get(tid, {})
    rn = ticket_obj.get("releaseNotes") if isinstance(ticket_obj, dict) else None
    if not isinstance(rn, dict):
        rn = {}
    rn_title = str(rn.get("title") or fallback_summary or tid).strip()
    rn_desc = str(rn.get("description") or "").strip()
    rn_aud = str(rn.get("audience") or "internal").strip().lower()
    rn_vis = str(rn.get("visibility") or "announce").strip().lower()
    impacts = rn.get("impacts")
    if isinstance(impacts, list) and impacts:
        primary_impact = str(impacts[0]).strip()
    elif isinstance(impacts, str) and impacts.strip():
        primary_impact = impacts.strip()
    else:
        primary_impact = "General"

    if audience_filter != "all" and rn_aud != audience_filter:
        continue
    if vis_filter != "all" and rn_vis != vis_filter:
        continue
    entries.append({
        "id": tid,
        "title": rn_title,
        "description": rn_desc,
        "audience": rn_aud,
        "visibility": rn_vis,
        "impact": primary_impact,
    })

announce_entries = [e for e in entries if e["visibility"] != "silent"]
silent_entries = [e for e in entries if e["visibility"] == "silent"]

def render_grouped(section_title: str, items: list[dict]) -> list[str]:
    if not items:
        return []
    order: list[str] = []
    buckets: dict[str, list[dict]] = {}
    for e in items:
        imp = e["impact"]
        if imp not in buckets:
            order.append(imp)
            buckets[imp] = []
        buckets[imp].append(e)
    out = [f"## {section_title}", ""]
    for imp in order:
        out.append(f"### {imp}")
        out.append("")
        for e in buckets[imp]:
            desc = f": {e['description']}" if e["description"] else ""
            out.append(f"- **{e['id']}** — **{e['title']}** (`audience: {e['audience']}`){desc}")
        out.append("")
    return out

lines = [f"# {title} ({release_id})", ""]
if description:
    lines.extend([description, ""])
lines.append(f"- **Release**: `{release_id}`")
if lock_commit:
    lines.append(f"- **Version**: `{version_display}` (`{cut_state}`, commit `{lock_commit[:9]}`)")
else:
    lines.append(f"- **Version**: `{version_display}` (`{cut_state}`)")
lines.append(
    f"- **Tickets**: {len(entries)} shown of {len(raw_tickets)} total "
    f"({len(announce_entries)} announce, {len(silent_entries)} silent)"
)
if gates:
    gate_str = ", ".join(f"`{g['id']}` (`{g['evidence']}`)" for g in gates if isinstance(g, dict))
    lines.append(f"- **Gates**: {gate_str}")
else:
    lines.append("- **Gates**: none")
lines.append("")

if not entries:
    lines.append("_No release notes match the selected filters._")
    lines.append("")
else:
    lines.extend(render_grouped("Highlights", announce_entries))
    lines.extend(render_grouped("Internal & Maintenance", silent_entries))

sys.stdout.write("\n".join(lines).rstrip() + "\n")
PY
)"

if [ -n "$out_file" ]; then
  out_parent="$(dirname "$out_file")"
  mkdir -p "$out_parent"
  tmp_out="$(mktemp "${out_parent}/.release-notes.XXXXXX")"
  trap 'rm -f "${tmp_out:-}"' EXIT
  printf '%s\n' "$rendered" > "$tmp_out"
  chmod 0644 "$tmp_out"
  mv -f "$tmp_out" "$out_file"
  tmp_out=""
  printf 'wrote %s\n' "$out_file"
else
  printf '%s\n' "$rendered"
fi
