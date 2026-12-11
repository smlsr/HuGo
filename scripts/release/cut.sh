#!/usr/bin/env bash
# Cuts a named release (R0..R5) from releases/<R>.yaml or prints release status.
#
# Cut mode (default):
#   1. Verifies every ticket listed in releases/<R>.yaml is merged on <ref>
#      via an exact whole-line commit trailer `Ticket: <ID>`.
#   2. Verifies every gate declared in releases/<R>.yaml has a passing JSON
#      evidence file (e.g., gates/G0.json).
#   3. Computes the 5-part commit-stamped version via scripts/buildinfo.sh.
#   4. Creates annotated git tag `v<version>` at <ref> (idempotent if already
#      pointing to the same commit; refuses to move an existing tag).
#   5. Atomically writes releases/<R>.lock.json.
#
# Status mode (--status):
#   Prints merged/remaining ticket counts and gate status across releases/R*.yaml.
#
# Usage:
#   scripts/release/cut.sh --release R1 [--repo DIR] [--manifests-dir DIR] [--ref HEAD] [--dry-run]
#   scripts/release/cut.sh --status [--release R1] [--repo DIR] [--manifests-dir DIR] [--ref HEAD]
set -euo pipefail
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

mode="cut"
release_id="${R:-}"
repo_dir="${RELEASE_REPO:-$REPO_ROOT}"
manifests_dir="${RELEASE_MANIFESTS_DIR:-}"
git_ref="${RELEASE_REF:-HEAD}"
dry_run=0

usage() {
  cat >&2 <<'EOF'
usage:
  scripts/release/cut.sh --release <R0..R5> [--repo DIR] [--manifests-dir DIR] [--ref REF] [--dry-run]
  scripts/release/cut.sh --status [--release <R0..R5>] [--repo DIR] [--manifests-dir DIR] [--ref REF]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --status)
      mode="status"
      shift
      ;;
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
    --ref)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      git_ref="$2"
      shift 2
      ;;
    --dry-run)
      dry_run=1
      shift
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

[ -d "$repo_dir" ] || { echo "error: repository directory not found: $repo_dir" >&2; exit 1; }
repo_dir="$(cd "$repo_dir" && pwd)"
if [ -z "$manifests_dir" ]; then
  manifests_dir="$repo_dir/releases"
else
  [ -d "$manifests_dir" ] || { echo "error: manifests directory not found: $manifests_dir" >&2; exit 1; }
  manifests_dir="$(cd "$manifests_dir" && pwd)"
fi

if [ -n "$release_id" ] && [[ ! "$release_id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
  echo "error: invalid release id '$release_id'" >&2
  exit 2
fi

if ! git -C "$repo_dir" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "error: not a git repository: $repo_dir" >&2
  exit 1
fi

target_commit="$(git -C "$repo_dir" rev-parse --verify "${git_ref}^{commit}" 2>/dev/null || true)"
if [ -z "$target_commit" ]; then
  echo "error: unable to resolve git ref '$git_ref' in $repo_dir" >&2
  exit 1
fi

if [ "$mode" = "status" ]; then
  python3 - "$repo_dir" "$manifests_dir" "$target_commit" "$release_id" <<'PY'
import glob
import json
import os
import re
import subprocess
import sys
import yaml

repo_dir, manifests_dir, target_commit, only_rel = sys.argv[1:5]

def load_merged_tickets(repo: str, commit: str) -> dict[str, str]:
    out = subprocess.check_output(
        ["git", "-C", repo, "log", "--format=%H%x00%B%x1e", commit],
        text=True,
        errors="replace",
    )
    merged: dict[str, str] = {}
    for rec in out.split("\x1e"):
        if not rec.strip():
            continue
        if "\x00" not in rec:
            continue
        sha, body = rec.split("\x00", 1)
        sha = sha.strip()
        for line in body.splitlines():
            m = re.fullmatch(r"Ticket:[ \t]+([A-Za-z0-9][A-Za-z0-9._-]*)[ \t]*", line, re.IGNORECASE)
            if m:
                tid = m.group(1)
                if tid not in merged:
                    merged[tid] = sha
    return merged

def gate_passes(repo: str, gate: dict) -> tuple[bool, str]:
    gid = str(gate.get("id", ""))
    ev = str(gate.get("evidence", ""))
    if not ev or os.path.isabs(ev) or ".." in ev.replace("\\", "/").split("/"):
        return False, f"{gid}: invalid evidence path"
    full = os.path.realpath(os.path.join(repo, ev))
    repo_real = os.path.realpath(repo)
    if not (full == repo_real or full.startswith(repo_real + os.sep)):
        return False, f"{gid}: evidence escapes repo"
    if not os.path.isfile(full):
        return False, f"{gid}: missing ({ev})"
    try:
        doc = json.load(open(full, encoding="utf-8"))
    except Exception as exc:
        return False, f"{gid}: invalid JSON ({exc})"
    if not isinstance(doc, dict):
        return False, f"{gid}: evidence JSON must be object"
    ev_id = doc.get("gate") or doc.get("id")
    if ev_id is not None and str(ev_id) != gid:
        return False, f"{gid}: evidence id mismatch ({ev_id!r})"
    has_verdict = False
    if "ok" in doc:
        has_verdict = True
        if doc["ok"] is not True:
            return False, f"{gid}: ok={doc['ok']!r}"
    if "status" in doc:
        has_verdict = True
        st = str(doc["status"]).strip().lower()
        if st not in {"pass", "passed", "green", "ok"}:
            return False, f"{gid}: status={doc['status']!r}"
    if not has_verdict:
        return False, f"{gid}: missing ok/status field"
    return True, f"{gid}: pass"

if only_rel:
    paths = [os.path.join(manifests_dir, f"{only_rel}.yaml")]
    if not os.path.isfile(paths[0]):
        sys.exit(f"error: release manifest not found: {paths[0]}")
else:
    paths = sorted(glob.glob(os.path.join(manifests_dir, "*.yaml")))
    if not paths:
        sys.exit(f"error: no release manifests found in {manifests_dir}")

merged = load_merged_tickets(repo_dir, target_commit)

print(f"{'RELEASE':<8} {'TITLE':<18} {'MERGED':<10} {'REMAINING':<10} {'GATES':<16} {'LOCK'}")
total_merged = 0
total_all = 0
detail_missing: list[str] = []
detail_gates: list[str] = []

for path in paths:
    doc = yaml.safe_load(open(path, encoding="utf-8"))
    if not isinstance(doc, dict) or not doc.get("id"):
        sys.exit(f"error: invalid release manifest: {path}")
    rid = str(doc["id"])
    title = str(doc.get("title", rid))
    tickets = doc.get("tickets") or []
    tids = [str(t["id"] if isinstance(t, dict) else t) for t in tickets]
    missing = [tid for tid in tids if tid not in merged]
    done = len(tids) - len(missing)
    total_merged += done
    total_all += len(tids)

    gates = doc.get("gates") or []
    passed_gates = 0
    for g in gates:
        ok, msg = gate_passes(repo_dir, g)
        if ok:
            passed_gates += 1
        if only_rel:
            detail_gates.append(msg)
    gate_col = "-" if not gates else f"{passed_gates}/{len(gates)} ({','.join(str(g['id']) for g in gates)})"

    lock_path = os.path.join(manifests_dir, f"{rid}.lock.json")
    lock_col = "-"
    if os.path.isfile(lock_path):
        try:
            lock_doc = json.load(open(lock_path, encoding="utf-8"))
            lock_col = str(lock_doc.get("version", "locked"))
        except Exception:
            lock_col = "invalid"

    print(f"{rid:<8} {title:<18} {f'{done}/{len(tids)}':<10} {len(missing):<10} {gate_col:<16} {lock_col}")
    if only_rel:
        detail_missing = missing

if not only_rel:
    print(f"{'TOTAL':<8} {'':<18} {f'{total_merged}/{total_all}':<10} {total_all - total_merged:<10}")
else:
    if detail_gates:
        print("\nGates:")
        for line in detail_gates:
            print(f"  - {line}")
    if detail_missing:
        print(f"\nRemaining tickets ({len(detail_missing)}):")
        for tid in detail_missing:
            print(f"  - {tid}")
PY
  exit 0
fi

# Cut mode requires a release id.
if [ -z "$release_id" ]; then
  echo "error: --release <R0..R5> (or R=<id>) is required" >&2
  usage
  exit 2
fi

manifest_file="${manifests_dir}/${release_id}.yaml"
if [ ! -r "$manifest_file" ]; then
  echo "error: release manifest not found: $manifest_file" >&2
  exit 1
fi

buildinfo_script="$repo_dir/scripts/buildinfo.sh"
if [ ! -x "$buildinfo_script" ]; then
  buildinfo_script="$REPO_ROOT/scripts/buildinfo.sh"
fi
if [ ! -x "$buildinfo_script" ]; then
  echo "error: buildinfo script not found or not executable: $buildinfo_script" >&2
  exit 1
fi

# Compute version once via scripts/buildinfo.sh (never hard-code versions).
# Always stamp target_commit so inherited CI vars (GITHUB_SHA / GITHUB_RUN_NUMBER)
# never break cutting an explicit --ref or a commit that differs from GITHUB_SHA.
explicit_build_date=0
if [ -n "${BUILD_DATE:-}" ]; then
  explicit_build_date=1
fi

gh_sha_lower="$(printf '%s' "${GITHUB_SHA:-}" | tr '[:upper:]' '[:lower:]')"
gh_matches_target=0
if [[ "$gh_sha_lower" =~ ^[0-9a-f]{9,40}$ ]] && [[ "$target_commit" == "${gh_sha_lower}"* ]]; then
  gh_matches_target=1
fi

build_env_unset=(-u GITHUB_SHA -u RELEASE_SHA)
build_env_vars=("BUILDINFO_ROOT=$repo_dir" "COMMIT_HASH=$target_commit")
if [ -z "${BUILD_NUMBER:-}" ]; then
  if [ "$gh_matches_target" = "1" ] && [ -n "${GITHUB_RUN_NUMBER:-}" ]; then
    build_env_vars+=("BUILD_NUMBER=$GITHUB_RUN_NUMBER")
  else
    ref_build_num="$(git -C "$repo_dir" rev-list --count "$target_commit")"
    build_env_unset+=(-u GITHUB_RUN_NUMBER)
    build_env_vars+=("BUILD_NUMBER=$ref_build_num")
  fi
fi
build_env="$(env "${build_env_unset[@]}" "${build_env_vars[@]}" "$buildinfo_script" --env)"

version=""
build_date=""
commit_from_env=""
while IFS='=' read -r k v; do
  case "$k" in
    VERSION) version="$v" ;;
    BUILD_DATE) build_date="$v" ;;
    COMMIT_HASH) commit_from_env="$v" ;;
  esac
done <<<"$build_env"

if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
  echo "error: release cut requires a 5-part commit-stamped version matching ^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9a-f]{9}$ (got '$version')" >&2
  exit 1
fi

expected_short="${target_commit:0:9}"
actual_short="${version##*.}"
if [ "$actual_short" != "$expected_short" ]; then
  echo "error: buildinfo version short hash '$actual_short' disagrees with target commit '$target_commit'" >&2
  exit 1
fi
if [ -n "$commit_from_env" ] && [[ "$target_commit" != "${commit_from_env}"* ]]; then
  echo "error: buildinfo COMMIT_HASH '$commit_from_env' disagrees with target commit '$target_commit'" >&2
  exit 1
fi

tag_name="v${version}"
lock_file="${manifests_dir}/${release_id}.lock.json"

existing_tag_type="$(git -C "$repo_dir" cat-file -t "refs/tags/${tag_name}" 2>/dev/null || true)"
existing_tag_commit="$(git -C "$repo_dir" rev-parse --verify --quiet "refs/tags/${tag_name}^{commit}" 2>/dev/null || true)"
existing_tag_unix=""
if [ "$existing_tag_type" = "tag" ] && [ "$existing_tag_commit" = "$target_commit" ]; then
  existing_tag_unix="$(git -C "$repo_dir" for-each-ref --format='%(taggerdate:unix)' "refs/tags/${tag_name}" 2>/dev/null || true)"
fi

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-release-cut.XXXXXX")"
tmp_lock=""
trap 'rm -rf "$work_dir" ${tmp_lock:+"$tmp_lock"}' EXIT
staged_lock="$work_dir/lock.json"

# Validate all tickets are merged via exact Ticket: <ID> trailers, validate all gates
# are green, and render the candidate lockfile JSON before creating any git tag.
python3 - "$repo_dir" "$manifest_file" "$release_id" "$target_commit" "$version" "$tag_name" "$build_date" "$staged_lock" "$lock_file" "$explicit_build_date" "$existing_tag_type" "$existing_tag_commit" "$existing_tag_unix" <<'PY'
import datetime
import json
import os
import re
import subprocess
import sys
import yaml

(
    repo_dir,
    manifest_file,
    release_id,
    target_commit,
    version,
    tag_name,
    build_date,
    out_lock,
    existing_lock_file,
    explicit_build_date_str,
    existing_tag_type,
    existing_tag_commit,
    existing_tag_unix,
) = sys.argv[1:14]
explicit_build_date = explicit_build_date_str == "1"

try:
    manifest = yaml.safe_load(open(manifest_file, encoding="utf-8"))
except Exception as exc:
    sys.exit(f"error: failed to parse manifest {manifest_file}: {exc}")

if not isinstance(manifest, dict):
    sys.exit(f"error: manifest {manifest_file} must be a YAML mapping")

manifest_id = str(manifest.get("id", "")).strip()
if manifest_id != release_id:
    sys.exit(f"error: manifest id {manifest_id!r} disagrees with requested release {release_id!r}")

title = str(manifest.get("title", release_id)).strip()
raw_tickets = manifest.get("tickets")
if not isinstance(raw_tickets, list) or not raw_tickets:
    sys.exit(f"error: manifest {manifest_file} must list at least one ticket")

tickets = []
seen = set()
for item in raw_tickets:
    if isinstance(item, dict):
        tid = str(item.get("id", "")).strip()
        summary = str(item.get("summary", "")).strip()
    else:
        tid = str(item).strip()
        summary = ""
    if not tid:
        sys.exit(f"error: empty ticket id in {manifest_file}")
    if tid in seen:
        sys.exit(f"error: duplicate ticket id {tid!r} in {manifest_file}")
    seen.add(tid)
    tickets.append({"id": tid, "summary": summary})

log_out = subprocess.check_output(
    ["git", "-C", repo_dir, "log", "--format=%H%x00%B%x1e", target_commit],
    text=True,
    errors="replace",
)

merged: dict[str, str] = {}
for rec in log_out.split("\x1e"):
    if not rec.strip() or "\x00" not in rec:
        continue
    sha, body = rec.split("\x00", 1)
    sha = sha.strip()
    for line in body.splitlines():
        m = re.fullmatch(r"Ticket:[ \t]+([A-Za-z0-9][A-Za-z0-9._-]*)[ \t]*", line, re.IGNORECASE)
        if m:
            tid = m.group(1)
            if tid not in merged:
                merged[tid] = sha

missing_tickets = [t["id"] for t in tickets if t["id"] not in merged]

raw_gates = manifest.get("gates") or []
if not isinstance(raw_gates, list):
    sys.exit(f"error: gates in {manifest_file} must be a list")

gate_errors: list[str] = []
gate_records: list[dict] = []
repo_real = os.path.realpath(repo_dir)

for g in raw_gates:
    if not isinstance(g, dict) or not g.get("id") or not g.get("evidence"):
        gate_errors.append(f"invalid gate entry in {manifest_file}: {g!r}")
        continue
    gid = str(g["id"]).strip()
    gticket = str(g.get("ticket", "")).strip()
    ev = str(g["evidence"]).strip()
    if os.path.isabs(ev) or ".." in ev.replace("\\", "/").split("/"):
        gate_errors.append(f"{gid}: invalid evidence path {ev!r}")
        continue
    full = os.path.realpath(os.path.join(repo_dir, ev))
    if not (full == repo_real or full.startswith(repo_real + os.sep)):
        gate_errors.append(f"{gid}: evidence path {ev!r} escapes repository")
        continue
    if not os.path.isfile(full):
        gate_errors.append(f"{gid}: evidence file missing ({ev})")
        continue
    try:
        ev_doc = json.load(open(full, encoding="utf-8"))
    except Exception as exc:
        gate_errors.append(f"{gid}: invalid JSON in {ev}: {exc}")
        continue
    if not isinstance(ev_doc, dict):
        gate_errors.append(f"{gid}: evidence {ev} must be a JSON object")
        continue
    ev_id = ev_doc.get("gate") or ev_doc.get("id")
    if ev_id is not None and str(ev_id).strip() != gid:
        gate_errors.append(f"{gid}: evidence {ev} reports gate {ev_id!r}")
        continue
    has_verdict = False
    ok_flag = True
    if "ok" in ev_doc:
        has_verdict = True
        if ev_doc["ok"] is not True:
            ok_flag = False
            gate_errors.append(f"{gid}: evidence {ev} has ok={ev_doc['ok']!r}")
    if "status" in ev_doc:
        has_verdict = True
        st = str(ev_doc["status"]).strip().lower()
        if st not in {"pass", "passed", "green", "ok"}:
            ok_flag = False
            gate_errors.append(f"{gid}: evidence {ev} has status={ev_doc['status']!r}")
    if not has_verdict:
        ok_flag = False
        gate_errors.append(f"{gid}: evidence {ev} missing 'ok' or 'status' field")
    if ok_flag:
        gate_records.append({
            "id": gid,
            "ticket": gticket,
            "evidence": ev,
            "status": "pass",
        })

if missing_tickets or gate_errors:
    if missing_tickets:
        print(f"error: release {release_id} has {len(missing_tickets)} unmerged ticket(s):", file=sys.stderr)
        for tid in missing_tickets:
            print(f"  - {tid}", file=sys.stderr)
    if gate_errors:
        print(f"error: release {release_id} has {len(gate_errors)} failing/missing gate(s):", file=sys.stderr)
        for ge in gate_errors:
            print(f"  - {ge}", file=sys.stderr)
    sys.exit(1)

effective_cut_at = build_date
if not explicit_build_date and existing_tag_type == "tag" and existing_tag_commit == target_commit:
    preserved = ""
    if os.path.isfile(existing_lock_file):
        try:
            with open(existing_lock_file, encoding="utf-8") as ef:
                prev_doc = json.load(ef)
            if (
                isinstance(prev_doc, dict)
                and prev_doc.get("release") == release_id
                and prev_doc.get("version") == version
                and prev_doc.get("tag") == tag_name
                and prev_doc.get("commit") == target_commit
                and isinstance(prev_doc.get("cutAt"), str)
                and prev_doc["cutAt"].strip()
            ):
                preserved = prev_doc["cutAt"].strip()
        except Exception:
            preserved = ""
    if not preserved and existing_tag_unix.isdigit():
        preserved = datetime.datetime.fromtimestamp(
            int(existing_tag_unix), tz=datetime.timezone.utc
        ).strftime("%Y-%m-%dT%H:%M:%SZ")
    if preserved:
        effective_cut_at = preserved

lock_payload = {
    "release": release_id,
    "title": title,
    "version": version,
    "tag": tag_name,
    "commit": target_commit,
    "cutAt": effective_cut_at,
    "gates": gate_records,
    "tickets": [
        {
            "id": t["id"],
            "commit": merged[t["id"]],
            "summary": t["summary"],
        }
        for t in tickets
    ],
}

with open(out_lock, "w", encoding="utf-8") as f:
    json.dump(lock_payload, f, indent=2)
    f.write("\n")
PY

# Verify existing tag (if any) points to target_commit and is an annotated tag object.
if [ -n "$existing_tag_type" ]; then
  if [ "$existing_tag_commit" != "$target_commit" ]; then
    echo "error: tag ${tag_name} already exists at ${existing_tag_commit:-<non-commit>}, refusing to move to ${target_commit}" >&2
    exit 1
  fi
  if [ "$existing_tag_type" != "tag" ]; then
    echo "error: tag ${tag_name} exists as lightweight/non-annotated ${existing_tag_type} object; expected annotated tag" >&2
    exit 1
  fi
fi

if [ "$dry_run" = "1" ]; then
  printf 'dry-run ok: release=%s version=%s tag=%s commit=%s lock=%s\n' \
    "$release_id" "$version" "$tag_name" "$target_commit" "$lock_file"
  exit 0
fi

if [ -z "$existing_tag_type" ]; then
  git_tag_args=()
  if ! git -C "$repo_dir" config --get user.name >/dev/null 2>&1; then
    git_tag_args+=(-c "user.name=HUGO Release")
  fi
  if ! git -C "$repo_dir" config --get user.email >/dev/null 2>&1; then
    git_tag_args+=(-c "user.email=release@hugo.local")
  fi
  git -C "$repo_dir" "${git_tag_args[@]+"${git_tag_args[@]}"}" \
    tag -a "$tag_name" -m "Release ${release_id} (${version})" "$target_commit"
fi

mkdir -p "$manifests_dir"
if [ ! -f "$lock_file" ] || ! cmp -s "$staged_lock" "$lock_file"; then
  tmp_lock="$(mktemp "${manifests_dir}/.${release_id}.lock.json.XXXXXX")"
  cp "$staged_lock" "$tmp_lock"
  chmod 0644 "$tmp_lock"
  mv -f "$tmp_lock" "$lock_file"
  tmp_lock=""
fi

printf 'cut release %s: tag=%s commit=%s lock=%s\n' \
  "$release_id" "$tag_name" "$target_commit" "$lock_file"
