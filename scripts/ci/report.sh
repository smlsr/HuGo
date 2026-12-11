#!/usr/bin/env bash
# Slow-path failure reporter (INF-CI-SLOW; docs/spec/CICD.md §3).
# Idempotently opens or updates exactly ONE open GitHub issue titled `slow-path red`
# containing the failing 5-part version (from `make version` / `scripts/buildinfo.sh`),
# workflow run link, failing job, and first failing test (with strict secret/PII redaction).
#
# Usage:
#   scripts/ci/report.sh [options]
#
# Options:
#   --version VER             5-part version (default: $VERSION or `make version`)
#   --workflow NAME           Workflow name (default: $GITHUB_WORKFLOW or slow-path)
#   --job NAME                Failing job name (default: unknown)
#   --run-url URL             Workflow run URL (default: derived from GITHUB_* env vars)
#   --repo OWNER/NAME         GitHub repo slug (default: $GITHUB_REPOSITORY or git origin)
#   --ref REF                 Git ref (default: $GITHUB_REF_NAME or HEAD branch)
#   --sha SHA                 Git commit SHA (default: $GITHUB_SHA or git rev-parse HEAD)
#   --event EVENT             Workflow trigger event (default: $GITHUB_EVENT_NAME or manual)
#   --title TITLE             Issue title (default: "slow-path red")
#   --junit-dir DIR           Directory to scan recursively for *.xml JUnit reports (repeatable)
#   --junit-file PATH         Specific JUnit XML file to inspect (repeatable)
#   --log-file PATH           Log file to scan if no JUnit failure is found (repeatable)
#   --first-failing-test TXT  Explicit first failing test string (overrides auto-detection)
#   --jobs-summary TEXT       Optional job results summary (e.g. "segment=failure, full-stack-verify=success")
#   --dry-run                 Render redacted issue body to stdout without calling `gh`
#   -h, --help                Show this help
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

ISSUE_TITLE="slow-path red"
BUILD_VERSION="${VERSION:-}"
WORKFLOW_NAME="${GITHUB_WORKFLOW:-slow-path}"
FAILING_JOB=""
RUN_URL=""
REPO_SLUG="${GITHUB_REPOSITORY:-}"
GIT_REF="${GITHUB_REF_NAME:-}"
GIT_SHA="${GITHUB_SHA:-}"
EVENT_NAME="${GITHUB_EVENT_NAME:-manual}"
FIRST_FAILING_TEST=""
JOBS_SUMMARY=""
DRY_RUN=0
JUNIT_DIRS=()
JUNIT_FILES=()
LOG_FILES=()

usage() {
  sed -n '2,27p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      BUILD_VERSION="${2:?--version requires a value}"
      shift 2
      ;;
    --workflow)
      WORKFLOW_NAME="${2:?--workflow requires a value}"
      shift 2
      ;;
    --job)
      FAILING_JOB="${2:?--job requires a value}"
      shift 2
      ;;
    --run-url)
      RUN_URL="${2:?--run-url requires a value}"
      shift 2
      ;;
    --repo)
      REPO_SLUG="${2:?--repo requires owner/name}"
      shift 2
      ;;
    --ref)
      GIT_REF="${2:?--ref requires a value}"
      shift 2
      ;;
    --sha)
      GIT_SHA="${2:?--sha requires a value}"
      shift 2
      ;;
    --event)
      EVENT_NAME="${2:?--event requires a value}"
      shift 2
      ;;
    --title)
      ISSUE_TITLE="${2:?--title requires a value}"
      shift 2
      ;;
    --junit-dir)
      JUNIT_DIRS+=("${2:?--junit-dir requires a directory}")
      shift 2
      ;;
    --junit-file)
      JUNIT_FILES+=("${2:?--junit-file requires a file}")
      shift 2
      ;;
    --log-file)
      LOG_FILES+=("${2:?--log-file requires a file}")
      shift 2
      ;;
    --first-failing-test)
      FIRST_FAILING_TEST="${2:?--first-failing-test requires text}"
      shift 2
      ;;
    --jobs-summary)
      JOBS_SUMMARY="${2:?--jobs-summary requires text}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'report.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

# Resolve failing version dynamically via `make version` (never hard-coded; VERSIONING.md).
if [ -z "$BUILD_VERSION" ]; then
  if command -v make >/dev/null 2>&1 && [ -f "${REPO_ROOT}/Makefile" ]; then
    BUILD_VERSION="$(cd "$REPO_ROOT" && make --no-print-directory version 2>/dev/null || true)"
  fi
  if [ -z "$BUILD_VERSION" ] && [ -x "${REPO_ROOT}/scripts/buildinfo.sh" ]; then
    BUILD_VERSION="$(cd "$REPO_ROOT" && bash scripts/buildinfo.sh --version 2>/dev/null || true)"
  fi
  BUILD_VERSION="${BUILD_VERSION:-unknown}"
fi

# Resolve repository slug if not supplied.
if [ -z "$REPO_SLUG" ]; then
  remote_url="$(git -C "$REPO_ROOT" remote get-url origin 2>/dev/null || true)"
  if [[ "$remote_url" =~ github\.com[:/]([^/]+/[^/.]+)(\.git)?$ ]]; then
    REPO_SLUG="${BASH_REMATCH[1]}"
  fi
fi

if [ -z "$GIT_SHA" ]; then
  GIT_SHA="$(git -C "$REPO_ROOT" rev-parse --short=12 HEAD 2>/dev/null || printf 'unknown')"
fi
if [ -z "$GIT_REF" ]; then
  GIT_REF="$(git -C "$REPO_ROOT" rev-parse --abbrev-ref HEAD 2>/dev/null || printf 'main')"
fi
if [ -z "$FAILING_JOB" ]; then
  FAILING_JOB="unknown"
fi
if [ -z "$RUN_URL" ] && [ -n "$REPO_SLUG" ] && [ -n "${GITHUB_RUN_ID:-}" ]; then
  RUN_URL="${GITHUB_SERVER_URL:-https://github.com}/${REPO_SLUG}/actions/runs/${GITHUB_RUN_ID}"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

BODY_FILE="${TMP_DIR}/issue-body.md"
META_FILE="${TMP_DIR}/meta.json"

python3 - "$BODY_FILE" "$META_FILE" \
  "$BUILD_VERSION" "$WORKFLOW_NAME" "$FAILING_JOB" "$RUN_URL" \
  "$GIT_REF" "$GIT_SHA" "$EVENT_NAME" "$FIRST_FAILING_TEST" "$JOBS_SUMMARY" \
  --junit-dirs ${JUNIT_DIRS[@]+"${JUNIT_DIRS[@]}"} \
  --junit-files ${JUNIT_FILES[@]+"${JUNIT_FILES[@]}"} \
  --log-files ${LOG_FILES[@]+"${LOG_FILES[@]}"} <<'PYEOF'
import datetime
import json
import os
import re
import sys
import xml.etree.ElementTree as ET


def redact(text: str) -> str:
    if not text:
        return ""
    s = str(text)
    # Strip ANSI escape sequences and non-printable control chars (except \n, \t).
    s = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", s)
    s = "".join(ch for ch in s if ch in ("\n", "\t") or ord(ch) >= 0x20)

    # PEM private key blocks (complete or truncated)
    s = re.sub(
        r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----",
        "[REDACTED_PRIVATE_KEY]",
        s,
    )
    s = re.sub(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*", "[REDACTED_PRIVATE_KEY]", s)
    # Any URL scheme with embedded credentials (postgres://, postgresql://, redis://, rediss://, http://, https://, :pass@)
    s = re.sub(r"([A-Za-z][A-Za-z0-9+.-]*://)([^/\s@]+)@", r"\1[REDACTED]@", s)
    # 3-part JWTs
    s = re.sub(r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*", "[REDACTED_JWT]", s)
    # Well-known token formats (GitHub, OpenAI/Anthropic, Google API, AWS, Slack)
    s = re.sub(r"\b(?:gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,})\b", "[REDACTED_TOKEN]", s)
    s = re.sub(r"\bsk-[A-Za-z0-9_-]{16,}\b", "[REDACTED_TOKEN]", s)
    s = re.sub(r"\bAIza[0-9A-Za-z_-]{20,}\b", "[REDACTED_KEY]", s)
    s = re.sub(r"\bAKIA[0-9A-Z]{16}\b", "[REDACTED_KEY]", s)
    s = re.sub(r"\bxox[baprs]-[0-9A-Za-z-]{10,}\b", "[REDACTED_TOKEN]", s)
    # Authorization / Bearer headers (plain or JSON-quoted)
    s = re.sub(
        r'(?i)(["\']?authorization["\']?\s*[:=]\s*["\']?(?:bearer|basic)\s+)[^\s"\',}\]]+',
        r"\1[REDACTED]",
        s,
    )
    s = re.sub(r"(?i)(\bbearer\s+)[A-Za-z0-9._~+/=-]{8,}", r"\1[REDACTED]", s)
    # Key=Value / Key: Value secrets (including JSON single/double-quoted keys and values)
    def _redact_kv(m: re.Match[str]) -> str:
        q, key, sep, val = m.group(1), m.group(2), m.group(3), m.group(4)
        if val.startswith('"') and val.endswith('"'):
            return f'{q}{key}{q}{sep}"[REDACTED]"'
        if val.startswith("'") and val.endswith("'"):
            return f"{q}{key}{q}{sep}'[REDACTED]'"
        return f"{q}{key}{q}{sep}[REDACTED]"

    s = re.sub(
        r'(?i)(["\']?)(password|passwd|secret|token|api[_-]?key|private[_-]?key|client[_-]?secret|access[_-]?token|id[_-]?token|refresh[_-]?token|authorization|database_url|dsn)\1(\s*[:=]\s*)("[^"]*"|\'[^\']*\'|[^\s,}\]]+)',
        _redact_kv,
        s,
    )
    # Emails (never leak user/test emails on auth/CI refusals)
    s = re.sub(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b", "[REDACTED_EMAIL]", s)
    return s


def truncate_redacted(text: str, limit: int = 240) -> str:
    # Always redact BEFORE truncating so truncation can never split a secret/JWT/PEM boundary.
    cleaned = redact(text).strip()
    if len(cleaned) > limit:
        return cleaned[: limit - 3] + "..."
    return cleaned


def first_failure_from_junit(paths: list[str]) -> tuple[str, str]:
    for path in sorted(paths):
        if not os.path.isfile(path):
            continue
        try:
            tree = ET.parse(path)
            root = tree.getroot()
        except Exception:
            continue
        for tc in root.iter("testcase"):
            fail_node = tc.find("failure")
            if fail_node is None:
                fail_node = tc.find("error")
            if fail_node is None:
                continue
            cls = (tc.get("classname") or "").strip()
            name = (tc.get("name") or "unnamed-test").strip()
            label = redact(f"{cls}::{name}" if cls else name)
            msg = (fail_node.get("message") or "").strip()
            body_text = (fail_node.text or "").strip()
            redacted_msg = redact(msg) if msg else ""
            redacted_body = redact(body_text) if body_text else ""
            detail_src = redacted_msg or (redacted_body.splitlines()[0].strip() if redacted_body else "")
            return label, truncate_redacted(detail_src, 240)
    return "", ""


def first_failure_from_verify_reports(paths: list[str]) -> tuple[str, str]:
    for path in sorted(paths):
        if not os.path.isfile(path):
            continue
        try:
            doc = json.load(open(path, encoding="utf-8"))
        except Exception:
            continue
        if not isinstance(doc, dict):
            continue
        for c in doc.get("cases") or []:
            if isinstance(c, dict) and str(c.get("status", "")).lower() == "fail":
                src = str(c.get("source") or "verify").strip()
                name = str(c.get("name") or c.get("id") or "unnamed-case").strip()
                err = str(c.get("error") or "").strip()
                return redact(f"{src}::{name}"), truncate_redacted(err, 240)
    return "", ""


def first_failure_from_logs(paths: list[str]) -> tuple[str, str]:
    patterns = [
        re.compile(r"^\s*---\s+FAIL:\s+(\S+)"),
        re.compile(r"^\s*FAIL\s+(\S+)"),
        re.compile(r"^\s*×\s+(.+)$"),
        re.compile(r"^\s*\[FAIL\]\s+(.+)$"),
        re.compile(r"^\s*Error:\s+(.+)$"),
    ]
    for path in sorted(paths):
        if not os.path.isfile(path):
            continue
        try:
            with open(path, "r", encoding="utf-8", errors="replace") as fh:
                content = redact(fh.read())
            for raw in content.splitlines():
                line = raw.strip()
                for rx in patterns:
                    m = rx.match(line)
                    if m:
                        return m.group(1).strip(), truncate_redacted(line, 240)
        except Exception:
            continue
    return "", ""


def main() -> None:
    args = sys.argv[1:]
    body_path, meta_path = args[0], args[1]
    build_ver, wf_name, failing_job, run_url = args[2], args[3], args[4], args[5]
    git_ref, git_sha, event_name, explicit_test, jobs_summary = args[6], args[7], args[8], args[9], args[10]
    rest = args[11:]

    junit_dirs: list[str] = []
    junit_files: list[str] = []
    log_files: list[str] = []
    mode = None
    for tok in rest:
        if tok == "--junit-dirs":
            mode = "jd"
        elif tok == "--junit-files":
            mode = "jf"
        elif tok == "--log-files":
            mode = "lf"
        elif mode == "jd":
            junit_dirs.append(tok)
        elif mode == "jf":
            junit_files.append(tok)
        elif mode == "lf":
            log_files.append(tok)

    all_xmls = list(junit_files)
    all_verify_jsons: list[str] = []
    for d in junit_dirs:
        if os.path.isdir(d):
            for root_dir, _dirs, files in os.walk(d):
                for fn in files:
                    low = fn.lower()
                    if low.endswith(".xml"):
                        all_xmls.append(os.path.join(root_dir, fn))
                    elif low == "report.json":
                        all_verify_jsons.append(os.path.join(root_dir, fn))

    first_test = explicit_test.strip()
    first_detail = ""
    if not first_test:
        first_test, first_detail = first_failure_from_junit(all_xmls)
    if not first_test:
        first_test, first_detail = first_failure_from_verify_reports(all_verify_jsons)
    if not first_test:
        first_test, first_detail = first_failure_from_logs(log_files)
    if not first_test:
        first_test = "(not detected in JUnit XML or logs — inspect workflow run)"

    build_ver_clean = redact(build_ver)
    wf_clean = redact(wf_name)
    job_clean = redact(failing_job)
    run_url_clean = redact(run_url) or "(run URL unavailable)"
    ref_clean = redact(git_ref)
    sha_clean = redact(git_sha)
    event_clean = redact(event_name)
    test_clean = redact(first_test)
    detail_clean = redact(first_detail)
    summary_clean = redact(jobs_summary)

    ts_utc = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    lines = [
        "<!-- hugo-slow-path-red -->",
        "## Slow-path CI failure (`slow-path red`)",
        "",
        "A slow-path workflow failed. This issue is maintained automatically by `scripts/ci/report.sh` and does **not** block PR merges by itself (`docs/spec/CICD.md` §3).",
        "",
        "| Field | Value |",
        "| --- | --- |",
        f"| **Failing version** | `{build_ver_clean}` |",
        f"| **Workflow** | `{wf_clean}` |",
        f"| **Failing job** | `{job_clean}` |",
        f"| **First failing test** | `{test_clean}` |",
        f"| **Trigger / Ref / SHA** | `{event_clean}` / `{ref_clean}` / `{sha_clean}` |",
        f"| **Run URL** | {run_url_clean} |",
        f"| **Updated (UTC)** | `{ts_utc}` |",
    ]

    if detail_clean:
        lines.extend([
            "",
            "### First failure excerpt (redacted)",
            "",
            "```text",
            detail_clean,
            "```",
        ])

    if summary_clean:
        lines.extend([
            "",
            "### Job results",
            "",
            f"{summary_clean}",
        ])

    lines.extend([
        "",
        "### Reproducing locally",
        "",
        "```bash",
        "make up && make seed && make verify",
        "make ci-local ALL=1",
        "```",
    ])

    body = "\n".join(lines) + "\n"
    with open(body_path, "w", encoding="utf-8") as fh:
        fh.write(body)

    with open(meta_path, "w", encoding="utf-8") as fh:
        json.dump(
            {
                "version": build_ver_clean,
                "workflow": wf_clean,
                "job": job_clean,
                "first_failing_test": test_clean,
            },
            fh,
        )


if __name__ == "__main__":
    main()
PYEOF

if [ "$DRY_RUN" -eq 1 ]; then
  printf 'TITLE: %s\n' "$ISSUE_TITLE"
  cat "$BODY_FILE"
  exit 0
fi

if [ -z "$REPO_SLUG" ]; then
  printf 'report.sh: unable to determine repository slug (pass --repo owner/name or set GITHUB_REPOSITORY)\n' >&2
  exit 1
fi

if ! command -v gh >/dev/null 2>&1; then
  printf 'report.sh: gh CLI not found on PATH\n' >&2
  exit 1
fi

ISSUES_JSON="${TMP_DIR}/issues.json"
gh issue list \
  --repo "$REPO_SLUG" \
  --state open \
  --search "\"${ISSUE_TITLE}\" in:title" \
  --json number,title,url \
  --limit 100 > "$ISSUES_JSON"

PLAN_JSON="${TMP_DIR}/plan.json"
python3 - "$ISSUES_JSON" "$ISSUE_TITLE" "$PLAN_JSON" <<'PYEOF'
import json, sys

issues_path, title, out_path = sys.argv[1], sys.argv[2], sys.argv[3]
raw = open(issues_path, encoding="utf-8").read().strip()
issues = json.loads(raw) if raw else []
matching = [i for i in issues if isinstance(i, dict) and str(i.get("title", "")).strip() == title]
matching.sort(key=lambda i: int(i["number"]))

if not matching:
    plan = {"action": "create", "canonical": None, "duplicates": []}
else:
    plan = {
        "action": "update",
        "canonical": int(matching[0]["number"]),
        "duplicates": [int(i["number"]) for i in matching[1:]],
    }

with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(plan, fh)
PYEOF

ACTION="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["action"])' "$PLAN_JSON")"
CANONICAL="$(python3 -c 'import json,sys; v=json.load(open(sys.argv[1]))["canonical"]; print("" if v is None else v)' "$PLAN_JSON")"
DUPLICATES="$(python3 -c 'import json,sys; print(" ".join(str(x) for x in json.load(open(sys.argv[1]))["duplicates"]))' "$PLAN_JSON")"

if [ "$ACTION" = "create" ]; then
  created_url="$(gh issue create \
    --repo "$REPO_SLUG" \
    --title "$ISSUE_TITLE" \
    --body-file "$BODY_FILE")"
  printf '[slow-report] created issue %s (%s, version=%s, job=%s)\n' \
    "$created_url" "$ISSUE_TITLE" "$BUILD_VERSION" "$FAILING_JOB"
else
  gh issue edit "$CANONICAL" \
    --repo "$REPO_SLUG" \
    --body-file "$BODY_FILE" >/dev/null
  printf '[slow-report] updated open issue #%s (%s, version=%s, job=%s)\n' \
    "$CANONICAL" "$ISSUE_TITLE" "$BUILD_VERSION" "$FAILING_JOB"

  if [ -n "$DUPLICATES" ]; then
    for dup in $DUPLICATES; do
      gh issue close "$dup" \
        --repo "$REPO_SLUG" \
        --comment "Closing duplicate \`${ISSUE_TITLE}\` issue; consolidated into #${CANONICAL}." >/dev/null
      printf '[slow-report] closed duplicate issue #%s (consolidated into #%s)\n' "$dup" "$CANONICAL"
    done
  fi
fi
