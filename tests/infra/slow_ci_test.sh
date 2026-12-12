#!/usr/bin/env bash
# Acceptance tests for INF-CI-SLOW (Slow path: scheduled and on-demand full suites, never on merge).
#   - AC1: Given a merge to main, when workflows trigger, then no slow workflow starts and no deploy starts.
#   - AC2: Given slow-full.yml fails, when it finishes, then exactly one open issue `slow-path red`
#          exists with the failing version from `make version`, failing job, and first failing test
#          (with strict secret/PII redaction and duplicate consolidation).
#   - AC3: Clean-checkout act validation & dry-run checks, full-suite segment planner verification,
#          and 1:1 named AC test coverage.
set -euo pipefail

scrub_test_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
  unset VERSION GITHUB_WORKFLOW GITHUB_REPOSITORY GITHUB_RUN_ID GITHUB_REF_NAME GITHUB_SHA GITHUB_EVENT_NAME
}
scrub_test_env

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WF_DIR="${REPO_ROOT}/.github/workflows"
SLOW_FULL="${WF_DIR}/slow-full.yml"
SLOW_INSTALL="${WF_DIR}/slow-install.yml"
SLOW_CLIENTS="${WF_DIR}/slow-clients.yml"
REPORT_SH="${REPO_ROOT}/scripts/ci/report.sh"
MERGE_QUEUE_YML="${REPO_ROOT}/.github/merge-queue.yml"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  printf '=== RUN   %s\n' "$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf '%s\n' "--- PASS: ${name}"
    PASS=$((PASS + 1))
  else
    printf '%s\n' "--- FAIL: ${name}"
    FAIL=$((FAIL + 1))
  fi
}

# AC1: Given a merge to main, when workflows trigger, then no slow workflow starts and no deploy starts.
test_AC1_merge_to_main_triggers_no_slow_workflow_or_deploy() {
  [ -f "$SLOW_FULL" ] || fail "missing ${SLOW_FULL}"
  [ -f "$SLOW_INSTALL" ] || fail "missing ${SLOW_INSTALL}"
  [ -f "$SLOW_CLIENTS" ] || fail "missing ${SLOW_CLIENTS}"

  python3 - "$WF_DIR" "$MERGE_QUEUE_YML" <<'PYEOF'
import glob, os, re, sys, yaml

wf_dir, mq_path = sys.argv[1], sys.argv[2]

def load_on(doc):
    # PyYAML 1.1 parses bare `on:` as boolean True.
    raw_on = doc.get("on") if "on" in doc else doc.get(True)
    if isinstance(raw_on, str):
        return {raw_on: None}
    if isinstance(raw_on, list):
        return {k: None for k in raw_on}
    if isinstance(raw_on, dict):
        return raw_on
    return {}

wf_files = sorted(glob.glob(os.path.join(wf_dir, "*.yml")) + glob.glob(os.path.join(wf_dir, "*.yaml")))
assert wf_files, "no workflows found"

untrusted_re = re.compile(r"\$\{\{\s*github\.event\.pull_request\.(body|title)\b")

for path in wf_files:
    base = os.path.basename(path)
    doc = yaml.safe_load(open(path, encoding="utf-8"))
    assert isinstance(doc, dict), f"{base} must be a YAML mapping"
    triggers = load_on(doc)

    # No slow-* or deploy* workflow may ever trigger on push or merge_group.
    if base.startswith("slow-") or base.startswith("deploy"):
        assert "push" not in triggers, f"{base} must NEVER trigger on push (merge to main)"
        assert "merge_group" not in triggers, f"{base} must NEVER trigger on merge_group"

        for jname, jdef in (doc.get("jobs") or {}).items():
            for step in jdef.get("steps") or []:
                run_body = str(step.get("run", ""))
                assert not untrusted_re.search(run_body), f"untrusted PR interpolation in {base} job {jname}"

    # Existing push-triggered workflows (fast.yml, images.yml) must never run `make deploy`.
    if "push" in triggers:
        all_text = open(path, encoding="utf-8").read()
        assert not re.search(r"(?m)^\s*make\s+deploy\b", all_text), f"push workflow {base} must never run deploy"

# Verify slow-full.yml contract
full = yaml.safe_load(open(os.path.join(wf_dir, "slow-full.yml"), encoding="utf-8"))
full_on = load_on(full)
assert set(full_on.keys()) == {"schedule", "workflow_dispatch"}, f"slow-full.yml unexpected triggers: {set(full_on.keys())}"
crons = [item.get("cron") for item in (full_on["schedule"] or []) if isinstance(item, dict)]
assert "0 */3 * * *" in crons, f"slow-full.yml must schedule every 3 hours ('0 */3 * * *'), got {crons}"
full_jobs = full["jobs"]

def eval_gh_expr(expr, *, event_name="schedule", cron_var="", inputs=None, needs=None, is_cancelled=False):
    s = str(expr).strip()
    if s.startswith("${{") and s.endswith("}}"):
        s = s[3:-2].strip()
    inputs = inputs or {}
    needs = needs or {}
    # Replace GitHub Actions tokens with Python equivalents (longest keys first).
    s = s.replace("!cancelled()", "True" if not is_cancelled else "False")
    s = s.replace("cancelled()", "True" if is_cancelled else "False")
    s = s.replace("always()", "True")
    s = s.replace("github.event_name", repr(event_name))
    s = s.replace("vars.HUGO_ENABLE_SLOW_CRON", repr(cron_var))
    for k, v in sorted(inputs.items(), key=lambda kv: -len(kv[0])):
        s = s.replace(f"inputs.{k}", repr(v))
    for jname, res in sorted(needs.items(), key=lambda kv: -len(kv[0])):
        s = s.replace(f"needs.{jname}.result", repr(res))
    s = re.sub(r"\btrue\b", "True", s)
    s = re.sub(r"\bfalse\b", "False", s)
    s = s.replace("&&", " and ").replace("||", " or ")
    return bool(eval(s, {"__builtins__": {}}, {}))

# CR-004: slow-full.yml gates scheduled ticks behind vars.HUGO_ENABLE_SLOW_CRON == 'true'
# with zero runner jobs spawned and zero false slow-path red issues when disabled.
full_ver_if = str(full_jobs["version"].get("if", ""))
assert full_ver_if == "github.event_name != 'schedule' || vars.HUGO_ENABLE_SLOW_CRON == 'true'", \
    f"slow-full.yml version job must gate schedule behind HUGO_ENABLE_SLOW_CRON: got {full_ver_if!r}"
assert eval_gh_expr(full_ver_if, event_name="schedule", cron_var="") is False
assert eval_gh_expr(full_ver_if, event_name="schedule", cron_var="false") is False
assert eval_gh_expr(full_ver_if, event_name="schedule", cron_var="true") is True
assert eval_gh_expr(full_ver_if, event_name="workflow_dispatch", cron_var="") is True

for jname, extra_inputs in (
    ("plan-all", {}),
    ("segment", {}),
    ("full-stack-verify", {"skip_stack": False}),
    ("clients", {"skip_clients": False}),
):
    jif = str(full_jobs[jname].get("if", ""))
    assert "needs.version.result == 'success'" in jif, \
        f"slow-full.yml job '{jname}' must check needs.version.result == 'success', got {jif!r}"
    skipped_needs = {"version": "skipped", "plan-all": "skipped"}
    ok_needs = {"version": "success", "plan-all": "success"}
    assert eval_gh_expr(jif, inputs=extra_inputs, needs=skipped_needs) is False, \
        f"slow-full.yml job '{jname}' must skip when version is skipped"
    assert eval_gh_expr(jif, inputs=extra_inputs, needs=ok_needs) is True, \
        f"slow-full.yml job '{jname}' must run when version succeeds"
assert eval_gh_expr(full_jobs["full-stack-verify"]["if"], inputs={"skip_stack": True}, needs={"version": "success"}) is False
assert eval_gh_expr(full_jobs["clients"]["if"], inputs={"skip_clients": True}, needs={"version": "success"}) is False
assert eval_gh_expr(full_jobs["segment"]["if"], needs={"version": "success", "plan-all": "skipped"}) is False

full_conc = full.get("concurrency") or {}
full_conc_group = str(full_conc.get("group", ""))
full_conc_cancel = str(full_conc.get("cancel-in-progress", ""))
assert "HUGO_ENABLE_SLOW_CRON" in full_conc_group and "github.run_id" in full_conc_group, \
    f"slow-full.yml concurrency.group must isolate disabled schedule ticks: {full_conc_group!r}"
assert eval_gh_expr(full_conc_cancel, event_name="schedule", cron_var="") is False, \
    "slow-full.yml must not cancel active runs on disabled schedule tick"
assert eval_gh_expr(full_conc_cancel, event_name="schedule", cron_var="true") is True, \
    "slow-full.yml should cancel superseded runs on enabled schedule tick"
assert eval_gh_expr(full_conc_cancel, event_name="workflow_dispatch", cron_var="") is True, \
    "slow-full.yml should cancel superseded runs on workflow_dispatch"

assert full_jobs["segment"]["uses"] == "./.github/workflows/_segment.yml"
matrix_expr = str(((full_jobs["segment"].get("strategy") or {}).get("matrix") or {}).get("include", ""))
assert "needs.plan-all.outputs.matrix != ''" in matrix_expr and "||" in matrix_expr, \
    f"slow-full.yml segment matrix.include must guard empty fromJSON input: {matrix_expr!r}"
assert full_jobs["clients"]["uses"] == "./.github/workflows/slow-clients.yml"
stack_steps = full_jobs["full-stack-verify"]["steps"]
stack_runs = "\n".join(str(s.get("run", "")) for s in stack_steps)
for cmd in ("make " + "up", "make seed", "make verify"):
    assert cmd in stack_runs, f"slow-full.yml full-stack-verify missing '{cmd}'"
assert any(s.get("if") == "always()" and "make down" in str(s.get("run", "")) for s in stack_steps), \
    "slow-full.yml full-stack-verify must tear down stack with if: always()"
report_job = full_jobs["report-failure"]
assert (report_job.get("permissions") or {}).get("issues") == "write"
report_if = str(report_job.get("if", ""))
assert "always()" in report_if and "!cancelled()" in report_if, \
    f"slow-full.yml report-failure must guard with always() && !cancelled(): {report_if!r}"
full_upstream = ("version", "plan-all", "segment", "full-stack-verify", "clients")
for up_job in full_upstream:
    assert f"needs.{up_job}.result == 'failure'" in report_if and f"needs.{up_job}.result == 'cancelled'" in report_if, \
        f"slow-full.yml report-failure must catch both failure and timeout (cancelled) for {up_job}"
assert eval_gh_expr(report_if, needs={j: "skipped" for j in full_upstream}, is_cancelled=False) is False, \
    "slow-full.yml report-failure must NEVER run when all jobs are skipped on a gated schedule tick"
assert eval_gh_expr(report_if, needs={**{j: "success" for j in full_upstream}, "segment": "failure"}, is_cancelled=False) is True
assert eval_gh_expr(report_if, needs={**{j: "success" for j in full_upstream}, "segment": "cancelled"}, is_cancelled=False) is True
assert eval_gh_expr(report_if, needs={**{j: "success" for j in full_upstream}, "segment": "cancelled"}, is_cancelled=True) is False
report_run = "\n".join(str(s.get("run", "")) for s in report_job["steps"])
assert "scripts/ci/report.sh" in report_run
assert '= "cancelled"' in report_run, "slow-full.yml report-failure must select FAILING_JOB for timed-out (cancelled) jobs"

# Verify slow-install.yml contract
inst = yaml.safe_load(open(os.path.join(wf_dir, "slow-install.yml"), encoding="utf-8"))
inst_on = load_on(inst)
assert set(inst_on.keys()) == {"schedule", "workflow_dispatch"}, f"slow-install.yml unexpected triggers: {set(inst_on.keys())}"
assert len(inst_on["schedule"] or []) >= 1, "slow-install.yml must have nightly cron schedule"
inst_jobs = inst["jobs"]

# CR-004: slow-install.yml gates nightly schedule behind vars.HUGO_ENABLE_SLOW_CRON == 'true'
# while keeping cancel-in-progress: false so cloud-install teardown is never aborted mid-provision.
inst_ver_if = str(inst_jobs["version"].get("if", ""))
assert inst_ver_if == "github.event_name != 'schedule' || vars.HUGO_ENABLE_SLOW_CRON == 'true'", \
    f"slow-install.yml version job must gate schedule behind HUGO_ENABLE_SLOW_CRON: got {inst_ver_if!r}"
assert eval_gh_expr(inst_ver_if, event_name="schedule", cron_var="") is False
assert eval_gh_expr(inst_ver_if, event_name="schedule", cron_var="false") is False
assert eval_gh_expr(inst_ver_if, event_name="schedule", cron_var="true") is True
assert eval_gh_expr(inst_ver_if, event_name="workflow_dispatch", cron_var="") is True

for jname, extra_inputs in (
    ("local-install", {}),
    ("cloud-install", {"run_cloud": True}),
):
    jif = str(inst_jobs[jname].get("if", ""))
    assert "needs.version.result == 'success'" in jif, \
        f"slow-install.yml job '{jname}' must check needs.version.result == 'success', got {jif!r}"
    assert eval_gh_expr(jif, inputs=extra_inputs, needs={"version": "skipped"}) is False, \
        f"slow-install.yml job '{jname}' must skip when version is skipped"
    assert eval_gh_expr(jif, inputs=extra_inputs, needs={"version": "success"}) is True, \
        f"slow-install.yml job '{jname}' must run when version succeeds"
assert eval_gh_expr(inst_jobs["cloud-install"]["if"], inputs={"run_cloud": False}, needs={"version": "success"}) is False
assert eval_gh_expr(inst_jobs["cloud-install"]["if"], inputs={"run_cloud": ""}, needs={"version": "success"}) is True

inst_conc = inst.get("concurrency") or {}
inst_conc_group = str(inst_conc.get("group", ""))
assert "HUGO_ENABLE_SLOW_CRON" in inst_conc_group and "github.run_id" in inst_conc_group, \
    f"slow-install.yml concurrency.group must isolate disabled schedule ticks: {inst_conc_group!r}"
assert inst_conc.get("cancel-in-progress") is False, \
    f"slow-install.yml must keep cancel-in-progress: false to protect cloud-install teardown, got {inst_conc.get('cancel-in-progress')!r}"

local_steps = inst_jobs["local-install"]["steps"]
local_runs = "\n".join(str(s.get("run", "")) for s in local_steps)
for cmd in ("make doctor", "make " + "up", "make seed", "make verify"):
    assert cmd in local_runs, f"slow-install.yml local-install missing '{cmd}'"
assert any(s.get("if") == "always()" and "make down" in str(s.get("run", "")) for s in local_steps), \
    "slow-install.yml local-install must tear down stack with if: always()"
cloud_steps = inst_jobs["cloud-install"]["steps"]
gcloud_step = next((s for s in cloud_steps if str(s.get("uses", "")).startswith("google-github-actions/setup-gcloud@")), None)
assert gcloud_step is not None, "slow-install.yml cloud-install missing setup-gcloud step"
assert "gke-gcloud-auth-plugin" in str((gcloud_step.get("with") or {}).get("install_components", "")), \
    "slow-install.yml setup-gcloud must install gke-gcloud-auth-plugin"
cloud_runs = "\n".join(str(s.get("run", "")) for s in cloud_steps)
for cmd in ("make tf-init ENV=ci", "make cloud-up ENV=ci", "make verify ENV=ci"):
    assert cmd in cloud_runs, f"slow-install.yml cloud-install missing '{cmd}'"
assert any(s.get("if") == "always()" and "make cloud-down ENV=ci" in str(s.get("run", "")) for s in cloud_steps), \
    "slow-install.yml cloud-install must tear down ENV=ci with if: always()"
inst_report = inst_jobs["report-failure"]
inst_report_if = str(inst_report.get("if", ""))
assert "always()" in inst_report_if and "!cancelled()" in inst_report_if, \
    f"slow-install.yml report-failure must guard with always() && !cancelled(): {inst_report_if!r}"
inst_upstream = ("version", "local-install", "cloud-install")
for up_job in inst_upstream:
    assert f"needs.{up_job}.result == 'failure'" in inst_report_if and f"needs.{up_job}.result == 'cancelled'" in inst_report_if, \
        f"slow-install.yml report-failure must catch both failure and timeout (cancelled) for {up_job}"
assert eval_gh_expr(inst_report_if, needs={j: "skipped" for j in inst_upstream}, is_cancelled=False) is False, \
    "slow-install.yml report-failure must NEVER run when all jobs are skipped on a gated schedule tick"
assert eval_gh_expr(inst_report_if, needs={**{j: "success" for j in inst_upstream}, "cloud-install": "failure"}, is_cancelled=False) is True
assert eval_gh_expr(inst_report_if, needs={**{j: "success" for j in inst_upstream}, "local-install": "cancelled"}, is_cancelled=False) is True
assert eval_gh_expr(inst_report_if, needs={**{j: "success" for j in inst_upstream}, "local-install": "cancelled"}, is_cancelled=True) is False
inst_report_run = "\n".join(str(s.get("run", "")) for s in inst_report["steps"])
assert "scripts/ci/report.sh" in inst_report_run
assert '= "cancelled"' in inst_report_run, "slow-install.yml report-failure must select FAILING_JOB for timed-out (cancelled) jobs"

# Verify slow-clients.yml contract: ONLY labeled build:clients, workflow_dispatch, or workflow_call
clients = yaml.safe_load(open(os.path.join(wf_dir, "slow-clients.yml"), encoding="utf-8"))
clients_on = load_on(clients)
assert set(clients_on.keys()) == {"pull_request", "workflow_dispatch", "workflow_call"}, \
    f"slow-clients.yml unexpected triggers: {set(clients_on.keys())}"
pr_types = (clients_on["pull_request"] or {}).get("types") or []
assert pr_types == ["labeled"], f"slow-clients.yml pull_request types must be ['labeled'] only, got {pr_types}"
clients_conc = clients.get("concurrency") or {}
conc_group = str(clients_conc.get("group", ""))
conc_cancel = str(clients_conc.get("cancel-in-progress", ""))
assert "build:clients" in conc_group and "github.run_id" in conc_group, \
    f"slow-clients.yml concurrency.group must isolate non-build:clients PR labels: {conc_group!r}"
assert "build:clients" in conc_cancel, \
    f"slow-clients.yml cancel-in-progress must only cancel for build:clients PR labels: {conc_cancel!r}"
for jname, jdef in (clients.get("jobs") or {}).items():
    cond = str(jdef.get("if", ""))
    assert "build:clients" in cond and "github.event_name != 'pull_request'" in cond, \
        f"slow-clients.yml job '{jname}' must guard pull_request with label 'build:clients', got if={cond!r}"
assert "platforms" in ((clients_on["workflow_call"] or {}).get("inputs") or {}), \
    "slow-clients.yml workflow_call must accept platforms input so slow-full workflow_dispatch calls build clients"

# Verify merge queue only requires fast-required (never any slow-* job)
mq = yaml.safe_load(open(mq_path, encoding="utf-8"))
contexts = (mq.get("required_status_checks") or {}).get("contexts") or []
assert contexts == ["fast-required"], f"merge-queue required checks must stay ['fast-required'], got {contexts}"
PYEOF
}

# AC2: Given slow-full.yml fails, when it finishes, then exactly one open issue `slow-path red`
# exists with the failing version from `make version`, failing job, and first failing test.
test_AC2_slow_full_failure_opens_or_updates_single_issue_with_version() {
  local work="${TMPDIR_BASE}/ac2"
  local bin_dir="${work}/bin"
  local store="${work}/issues.json"
  local junit_dir="${work}/junit"
  mkdir -p "$bin_dir" "$junit_dir"
  printf '{"next_number": 100, "issues": []}\n' > "$store"

  # Hermetic stateful mock `gh` CLI implementing issue list/create/edit/close.
  cat > "${bin_dir}/gh" <<'GHEOF'
#!/usr/bin/env bash
set -euo pipefail
python3 - "$MOCK_GH_STORE" "$@" <<'PYEOF'
import json, sys

store_path = sys.argv[1]
args = sys.argv[2:]
state = json.load(open(store_path, encoding="utf-8"))

def save():
    with open(store_path, "w", encoding="utf-8") as fh:
        json.dump(state, fh, indent=2)

def flag_val(flag, default=""):
    if flag in args:
        idx = args.index(flag)
        if idx + 1 < len(args):
            return args[idx + 1]
    return default

assert args[0] == "issue", f"unexpected gh subcommand: {args}"
sub = args[1]

if sub == "list":
    want_state = flag_val("--state", "open")
    res = [
        {"number": i["number"], "title": i["title"], "url": i["url"]}
        for i in state["issues"]
        if i["state"] == want_state
    ]
    print(json.dumps(res))
elif sub == "create":
    title = flag_val("--title")
    body_file = flag_val("--body-file")
    body = open(body_file, encoding="utf-8").read() if body_file else flag_val("--body")
    num = state["next_number"]
    state["next_number"] = num + 1
    url = f"https://github.com/smlsr/HuGo/issues/{num}"
    state["issues"].append({
        "number": num,
        "title": title,
        "body": body,
        "state": "open",
        "url": url,
        "comments": [],
    })
    save()
    print(url)
elif sub == "edit":
    num = int(args[2])
    body_file = flag_val("--body-file")
    body = open(body_file, encoding="utf-8").read() if body_file else flag_val("--body")
    found = False
    for i in state["issues"]:
        if i["number"] == num:
            i["body"] = body
            found = True
            break
    assert found, f"issue #{num} not found"
    save()
elif sub == "close":
    num = int(args[2])
    comment = flag_val("--comment")
    found = False
    for i in state["issues"]:
        if i["number"] == num:
            i["state"] = "closed"
            if comment:
                i["comments"].append(comment)
            found = True
            break
    assert found, f"issue #{num} not found"
    save()
else:
    raise SystemExit(f"unsupported mock gh issue subcommand: {sub}")
PYEOF
GHEOF
  chmod +x "${bin_dir}/gh"

  # Fixture JUnit XML containing secrets/emails that MUST be redacted before posting.
  cat > "${junit_dir}/go-bot-shard-3.xml" <<'XMLEOF'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="2" failures="1" errors="0" time="1.2">
  <testsuite name="go-bot" tests="2" failures="1" errors="0" time="1.2">
    <testcase classname="pkg/policy" name="TestAC1Allow" time="0.2"/>
    <testcase classname="pkg/policy" name="TestAC2DenyUntrusted" time="1.0">
      <failure message="auth refusal for owner@acme.test with token=supersecret123 ghp_1234567890abcdef1234567890 password=hunter2 Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig">stack trace</failure>
    </testcase>
  </testsuite>
</testsuites>
XMLEOF

  local expected_ver
  expected_ver="$(cd "$REPO_ROOT" && make --no-print-directory version)"
  [ -n "$expected_ver" ] || fail "make version returned empty"

  # (a) First failure -> creates exactly 1 open `slow-path red` issue with make version, job, first failing test, redacted secrets.
  local out1
  out1="$(cd "$REPO_ROOT" && PATH="${bin_dir}:${PATH}" MOCK_GH_STORE="$store" \
    bash "$REPORT_SH" \
      --repo "smlsr/HuGo" \
      --workflow "slow-full" \
      --job "segment" \
      --run-url "https://github.com/smlsr/HuGo/actions/runs/9001" \
      --junit-dir "$junit_dir")"
  assert_contains "$out1" "created issue" "AC2 first failure output"

  python3 - "$store" "$expected_ver" <<'PYEOF'
import json, sys
state = json.load(open(sys.argv[1], encoding="utf-8"))
expected_ver = sys.argv[2]
open_red = [i for i in state["issues"] if i["state"] == "open" and i["title"] == "slow-path red"]
assert len(open_red) == 1, f"expected 1 open slow-path red issue, got {len(open_red)}"
body = open_red[0]["body"]
assert expected_ver in body, f"issue body missing make version {expected_ver!r}"
assert "segment" in body, "issue body missing failing job"
assert "pkg/policy::TestAC2DenyUntrusted" in body, "issue body missing first failing test"
assert "https://github.com/smlsr/HuGo/actions/runs/9001" in body, "issue body missing run URL"
for secret in ("owner@acme.test", "supersecret123", "ghp_1234567890abcdef1234567890", "hunter2", "eyJhbGciOiJIUzI1NiJ9"):
    assert secret not in body, f"secret/PII leaked into issue body: {secret!r}"
assert "[REDACTED" in body, "expected redaction markers in issue body"
PYEOF

  # (b) Second failure -> updates the exact same open issue in place (still 1 open issue!) and falls back to log scan.
  local log_file="${work}/stack.log"
  cat > "$log_file" <<'LOGEOF'
Running verification suite...
--- FAIL: TestVerifyIngressSmoke (4.20s)
    smoke_test.go:42: unexpected 503
LOGEOF

  local out2
  out2="$(cd "$REPO_ROOT" && PATH="${bin_dir}:${PATH}" MOCK_GH_STORE="$store" \
    bash "$REPORT_SH" \
      --repo "smlsr/HuGo" \
      --workflow "slow-full" \
      --job "full-stack-verify" \
      --run-url "https://github.com/smlsr/HuGo/actions/runs/9002" \
      --log-file "$log_file")"
  assert_contains "$out2" "updated open issue #100" "AC2 second failure output"

  python3 - "$store" "$expected_ver" <<'PYEOF'
import json, sys
state = json.load(open(sys.argv[1], encoding="utf-8"))
expected_ver = sys.argv[2]
open_red = [i for i in state["issues"] if i["state"] == "open" and i["title"] == "slow-path red"]
assert len(open_red) == 1 and open_red[0]["number"] == 100, f"expected single updated issue #100, got {open_red}"
body = open_red[0]["body"]
assert expected_ver in body
assert "full-stack-verify" in body
assert "TestVerifyIngressSmoke" in body
assert "https://github.com/smlsr/HuGo/actions/runs/9002" in body
PYEOF

  # (c) Duplicate consolidation: 3 pre-existing open `slow-path red` issues + 1 unrelated open issue ->
  #     keeps lowest-numbered open `slow-path red` issue, closes duplicates, leaves unrelated issue open.
  cat > "$store" <<'JSONEOF'
{
  "next_number": 20,
  "issues": [
    {"number": 10, "title": "slow-path red", "body": "old1", "state": "open", "url": "https://github.com/smlsr/HuGo/issues/10", "comments": []},
    {"number": 11, "title": "slow-path red", "body": "old2", "state": "open", "url": "https://github.com/smlsr/HuGo/issues/11", "comments": []},
    {"number": 12, "title": "slow-path red", "body": "old3", "state": "open", "url": "https://github.com/smlsr/HuGo/issues/12", "comments": []},
    {"number": 13, "title": "unrelated bug", "body": "keep", "state": "open", "url": "https://github.com/smlsr/HuGo/issues/13", "comments": []}
  ]
}
JSONEOF

  local out3
  out3="$(cd "$REPO_ROOT" && PATH="${bin_dir}:${PATH}" MOCK_GH_STORE="$store" \
    bash "$REPORT_SH" \
      --repo "smlsr/HuGo" \
      --workflow "slow-install" \
      --job "cloud-install" \
      --first-failing-test "TestCloudVerifyCI")"
  assert_contains "$out3" "updated open issue #10" "AC2 dedup update output"
  assert_contains "$out3" "closed duplicate issue #11" "AC2 dedup close #11"
  assert_contains "$out3" "closed duplicate issue #12" "AC2 dedup close #12"

  python3 - "$store" <<'PYEOF'
import json, sys
state = json.load(open(sys.argv[1], encoding="utf-8"))
by_num = {i["number"]: i for i in state["issues"]}
open_red = [i for i in state["issues"] if i["state"] == "open" and i["title"] == "slow-path red"]
assert len(open_red) == 1 and open_red[0]["number"] == 10
assert by_num[11]["state"] == "closed" and "#10" in " ".join(by_num[11]["comments"])
assert by_num[12]["state"] == "closed" and "#10" in " ".join(by_num[12]["comments"])
assert by_num[13]["state"] == "open"
PYEOF

  # (d) verification/report.json extraction + --dry-run redaction of JSON keys, postgres/redis URLs,
  #     3-part JWTs, and secrets straddling the 240-char truncation boundary (redacted BEFORE truncating!).
  local verify_dir="${work}/verify-out"
  mkdir -p "$verify_dir"
  python3 - "${verify_dir}/report.json" <<'PYEOF'
import json, sys
padding = "x" * 215
err = (
    f'{padding} postgres://admin:pg_secret_42@db.internal:5432/hugo '
    f'redis://:redis_secret_99@cache.local:6379/0 '
    f'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.jwt_sig_secret_777 '
    f'{{"access_token": "tok_json_secret_111", "id_token": "idt_json_secret_222", "client_secret": "cs_secret_333"}} '
    f'viewer@acme.test'
)
doc = {
    "passed": False,
    "cases": [
        {"id": "ok-1", "name": "login", "source": "playwright", "status": "pass"},
        {"id": "api-42", "name": "GET /api/v1/bots", "source": "api", "status": "fail", "error": err},
    ],
}
json.dump(doc, open(sys.argv[1], "w", encoding="utf-8"))
PYEOF
  local out_dry
  out_dry="$(cd "$REPO_ROOT" && PATH="/usr/bin:/bin" bash "$REPORT_SH" \
    --dry-run --version "$expected_ver" --workflow "slow-full" --job "full-stack-verify" \
    --junit-dir "$verify_dir")"
  assert_contains "$out_dry" "TITLE: slow-path red" "AC2 dry-run title"
  assert_contains "$out_dry" "$expected_ver" "AC2 dry-run version"
  assert_contains "$out_dry" "api::GET /api/v1/bots" "AC2 report.json failing test"
  assert_contains "$out_dry" "postgres://[REDACTED]" "AC2 postgres URL redacted before 240-char truncation boundary"
  for leaked in "pg_secret_42" "admin:pg_" "redis_secret_99" "jwt_sig_secret_777" "eyJhbGciOiJIUzI1NiJ9" "tok_json_secret_111" "idt_json_secret_222" "cs_secret_333" "viewer@acme.test"; do
    assert_not_contains "$out_dry" "$leaked" "AC2 redaction before truncation (${leaked})"
  done

  # (e) Explicit JSON-quoted keys + redis://:pass@ + standalone 3-part JWT + PEM straddling 240 chars in JUnit XML.
  local boundary_xml="${work}/boundary.xml"
  python3 - "$boundary_xml" <<'PYEOF'
import sys, xml.etree.ElementTree as ET
msg = (
    '{"access_token": "acc_secret_aaa", "refresh_token": "ref_secret_bbb", '
    '"authorization": "Bearer hdr_secret_ccc"} '
    'postgresql://u:p_secret_ddd@pg:5432/db redis://:r_secret_eee@r:6379 '
    'eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJodWdvIn0.sig_secret_fff '
    + ("z" * 100)
    + " -----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcw\n-----END PRIVATE KEY-----"
)
ts = ET.Element("testsuite", name="boundary", tests="1", failures="1")
tc = ET.SubElement(ts, "testcase", classname="pkg/auth", name="TestBoundary")
f = ET.SubElement(tc, "failure", message=msg)
f.text = msg
ET.ElementTree(ts).write(sys.argv[1], encoding="utf-8", xml_declaration=True)
PYEOF
  local out_boundary
  out_boundary="$(cd "$REPO_ROOT" && PATH="/usr/bin:/bin" bash "$REPORT_SH" \
    --dry-run --version "$expected_ver" --workflow "slow-full" --job "segment" \
    --junit-file "$boundary_xml")"
  assert_contains "$out_boundary" "pkg/auth::TestBoundary" "AC2 boundary test name"
  assert_contains "$out_boundary" '"access_token": "[REDACTED]"' "AC2 JSON double-quoted key redacted"
  assert_contains "$out_boundary" "postgresql://[REDACTED]@pg:5432/db" "AC2 postgresql URL redacted"
  assert_contains "$out_boundary" "redis://[REDACTED]@r:6379" "AC2 redis empty-user URL redacted"
  assert_contains "$out_boundary" "[REDACTED_JWT]" "AC2 3-part JWT redacted"
  for leaked in "acc_secret_aaa" "ref_secret_bbb" "hdr_secret_ccc" "p_secret_ddd" "r_secret_eee" "sig_secret_fff" "MIIEvQIBADAN"; do
    assert_not_contains "$out_boundary" "$leaked" "AC2 boundary leak check (${leaked})"
  done
}

# AC3: Clean-checkout act validation/dry-run, full-suite segment planner verification, and AC coverage.
test_AC3_act_dryrun_and_named_ac_tests() {
  [ -x "$REPORT_SH" ] || fail "${REPORT_SH} must exist and be executable"
  bash -n "$REPORT_SH"

  # 1. Verify 1:1 named AC tests exist in this file (AC1, AC2, AC3).
  local self_path="${BASH_SOURCE[0]}"
  for ac in AC1 AC2 AC3; do
    grep -qE "^test_${ac}_" "$self_path" || fail "missing named test for ${ac} in ${self_path}"
  done

  # 2. Exercise slow-full.yml's `plan-all` Python block to confirm all 10 segments expand into shards.
  local plan_py="${TMPDIR_BASE}/plan_all.py"
  local plan_out="${TMPDIR_BASE}/plan_out.txt"
  python3 - "$SLOW_FULL" "$plan_py" <<'PYEOF'
import re, sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
step = next(s for s in doc["jobs"]["plan-all"]["steps"] if s.get("name") == "Build full-suite segment shard matrix")
m = re.search(r"<<'PYEOF'\n(.*?)\nPYEOF", step["run"], re.DOTALL)
assert m, "PYEOF block not found in slow-full.yml plan-all step"
open(sys.argv[2], "w", encoding="utf-8").write(m.group(1) + "\n")
PYEOF

  local all_segs_json
  all_segs_json="$(cd "$REPO_ROOT" && bash scripts/ci/affected.sh --all --json)"
  (cd "$REPO_ROOT" && python3 "$plan_py" "origin/main" "$all_segs_json" "$plan_out" >/dev/null)

  python3 - "$plan_out" <<'PYEOF'
import json, sys
kv = {}
for line in open(sys.argv[1], encoding="utf-8"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        kv[k] = v
segs = json.loads(kv["segments"])
matrix = json.loads(kv["matrix"])
assert len(segs) == 10, f"expected all 10 segments, got {len(segs)}: {segs}"
counts = {}
for entry in matrix:
    counts[entry["segment"]] = counts.get(entry["segment"], 0) + 1
for go_seg in ("go-core", "go-cloud", "go-bot", "go-box"):
    assert counts[go_seg] == 8, f"expected 8 shards for {go_seg}, got {counts.get(go_seg)}"
assert counts["web"] == 4, f"expected 4 shards for web, got {counts.get('web')}"
assert counts["infra"] == 4, f"expected 4 shards for infra, got {counts.get('infra')}"
for single_seg in ("extension", "flutter", "openapi", "spec"):
    assert counts[single_seg] == 1, f"expected 1 shard for {single_seg}, got {counts.get(single_seg)}"
PYEOF

  # 3. Validate and dry-run (`-n`) all three slow-* workflows with `act` when available on PATH.
  if command -v act >/dev/null 2>&1; then
    (
      cd "$REPO_ROOT"
      act -W .github/workflows/slow-full.yml -n --validate --detect-event >/dev/null
      act -W .github/workflows/slow-full.yml --validate -l workflow_dispatch >/dev/null
      act -W .github/workflows/slow-full.yml --validate -l schedule >/dev/null
      act -W .github/workflows/slow-install.yml -n --validate --detect-event >/dev/null
      act -W .github/workflows/slow-install.yml --validate -l workflow_dispatch >/dev/null
      act -W .github/workflows/slow-install.yml --validate -l schedule >/dev/null
      act -W .github/workflows/slow-clients.yml -n --validate --detect-event >/dev/null
      act -W .github/workflows/slow-clients.yml --validate -l workflow_dispatch >/dev/null
      act -W .github/workflows/slow-clients.yml --validate -l pull_request >/dev/null

      # Execute real `act -n` dry-run for slow-full.yml version + plan-all jobs.
      local act_out
      act_out="$(act -W .github/workflows/slow-full.yml workflow_dispatch -n -P ubuntu-latest=-self-hosted -j plan-all 2>&1)"
      assert_contains "$act_out" "[slow-full:version] version=" "AC3 act -n version job output"
      assert_contains "$act_out" "[slow-full:plan-all]" "AC3 act -n plan-all job output"
      assert_contains "$act_out" "segments=10" "AC3 act -n planned all 10 segments"

      # Confirm via act itself that push and merge_group trigger ZERO slow-* jobs.
      for wf in slow-full.yml slow-install.yml slow-clients.yml; do
        for ev in push merge_group; do
          local list_out
          list_out="$(act -W ".github/workflows/${wf}" -l "$ev" 2>/dev/null | grep -E '^[0-9]+[[:space:]]+' || true)"
          [ -z "$list_out" ] || fail "act listed unexpected jobs for ${wf} on ${ev}: ${list_out}"
        done
      done
    )
  fi
}

run_test test_AC1_merge_to_main_triggers_no_slow_workflow_or_deploy
run_test test_AC2_slow_full_failure_opens_or_updates_single_issue_with_version
run_test test_AC3_act_dryrun_and_named_ac_tests

printf '\nSUMMARY: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
