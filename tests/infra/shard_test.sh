#!/usr/bin/env bash
# Acceptance tests for INF-CI-CLOUD (Cloud CI fast path: segmented, sharded required checks).
# Covers AC1 (mcp-only PR schedules go-bot + spec only), AC2 (spec-sync fails with path-to-doc hint),
# AC3 (HUGO_SKIP_CI=1 posts local-CI skipped notice), and AC4 (shard.sh partitioning, determinism,
# merge-queue config, and workflow structural validation).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SHARD_SCRIPT="${REPO_ROOT}/scripts/ci/shard.sh"
FAST_YML="${REPO_ROOT}/.github/workflows/fast.yml"
SEGMENT_YML="${REPO_ROOT}/.github/workflows/_segment.yml"
CACHE_WARM_YML="${REPO_ROOT}/.github/workflows/cache-warm.yml"
MERGE_QUEUE_YML="${REPO_ROOT}/.github/merge-queue.yml"
FAST_PATH_DOC="${REPO_ROOT}/docs/ci/FAST-PATH.md"

make_temp_repo() {
  local dir
  dir="$(mktemp -d)"
  git -C "$dir" init -q -b main
  git -C "$dir" config user.email "test@acme.test"
  git -C "$dir" config user.name "HUGO Test"
  mkdir -p "$dir/scripts/ci"
  cp "${REPO_ROOT}/scripts/ci/segments.yaml" "$dir/scripts/ci/segments.yaml"
  cp "${REPO_ROOT}/scripts/ci/affected.sh" "$dir/scripts/ci/affected.sh"
  cp "${REPO_ROOT}/scripts/ci/plan.py" "$dir/scripts/ci/plan.py"
  cp "${REPO_ROOT}/scripts/ci/go-race-split.py" "$dir/scripts/ci/go-race-split.py"
  chmod +x "$dir/scripts/ci/affected.sh" "$dir/scripts/ci/plan.py" "$dir/scripts/ci/go-race-split.py"
  mkdir -p "$dir/internal/mcp" "$dir/docs/spec" "$dir/api/openapi" "$dir/HUGO/tickets"
  printf 'package mcp\n' > "$dir/internal/mcp/base.go"
  printf '# Domain Flows\n' > "$dir/docs/spec/DOMAIN-FLOWS.md"
  printf 'openapi: 3.1.0\n' > "$dir/api/openapi/hugo.yaml"
  printf '{}\n' > "$dir/HUGO/tickets/HUGO_TICKETS.json"
  git -C "$dir" add -A
  git -C "$dir" commit -q -m "initial"
  git -C "$dir" update-ref refs/remotes/origin/main HEAD
  printf '%s\n' "$dir"
}

# Extract a Python heredoc block from a workflow step by step name.
extract_step_python() {
  local yml_file="$1"
  local step_name="$2"
  python3 - "$yml_file" "$step_name" <<'PYEOF'
import re, sys, yaml

yml_path, wanted = sys.argv[1], sys.argv[2]
doc = yaml.safe_load(open(yml_path, encoding="utf-8"))
for job in (doc.get("jobs") or {}).values():
    for step in job.get("steps") or []:
        if step.get("name") == wanted:
            run_body = step.get("run", "")
            m = re.search(r"<<'PYEOF'\n(.*?)\nPYEOF", run_body, re.DOTALL)
            if not m:
                raise SystemExit(f"PYEOF block not found in step {wanted!r}")
            sys.stdout.write(m.group(1) + "\n")
            sys.exit(0)
raise SystemExit(f"step {wanted!r} not found in {yml_path}")
PYEOF
}

assert_eq() {
  local expected="$1"
  local actual="$2"
  local msg="$3"
  if [ "$expected" != "$actual" ]; then
    printf 'FAIL [%s]:\n  expected: %s\n  actual:   %s\n' "$msg" "$expected" "$actual" >&2
    exit 1
  fi
}

assert_contains() {
  local needle="$1"
  local haystack="$2"
  local msg="$3"
  if [[ "$haystack" != *"$needle"* ]]; then
    printf 'FAIL [%s]: expected output to contain %q\n--- output ---\n%s\n--------------\n' "$msg" "$needle" "$haystack" >&2
    exit 1
  fi
}

list_expected_non_docker_infra_tests() {
  local repo_dir="$1"
  (
    cd "$repo_dir"
    for t in tests/infra/*_test.sh; do
      [ -f "$t" ] || continue
      base="$(basename "$t")"
      is_docker=0
      case "$base" in
        stack_*_test.sh|computer_image_test.sh|*_local_test.sh) is_docker=1 ;;
      esac
      if [ "$is_docker" -eq 0 ] && grep -Eq '(^|[[:space:]])(make([[:space:]]+[^;|&]+)?[[:space:]]+up([[:space:]]|$)|docker[[:space:]]+(compose|build|run|ps|exec|stop|rm))' "$t"; then
        is_docker=1
      fi
      if [ "$is_docker" -eq 0 ]; then
        printf '%s\n' "$t"
      fi
    done
  ) | LC_ALL=C sort
}

PASS_COUNT=0
FAIL_COUNT=0

run_test() {
  local name="$1"
  local rc=0
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL %s (exit %d)\n' "$name" "$rc" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

# AC1: Given a PR touching only internal/mcp/, when fast.yml runs, then only go-bot and spec
# segment jobs run and fast-required is the single required check under the 10-minute budget.
test_AC1_mcp_only_pr_schedules_go_bot_and_spec_only() {
  local repo py_script out_file segs_json
  repo="$(make_temp_repo)"
  trap "rm -rf '$repo'" EXIT
  py_script="${repo}/plan_step.py"
  out_file="${repo}/github_output.txt"
  extract_step_python "$FAST_YML" "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI" > "$py_script"

  git -C "$repo" checkout -q -b pr/mcp-only
  printf 'package mcp\nfunc Ping() bool { return true }\n' > "$repo/internal/mcp/ping.go"
  git -C "$repo" add internal/mcp/ping.go
  git -C "$repo" commit -q -m "feat(mcp): add ping helper"

  segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --base origin/main --committed-only --json)"
  # Run once under default Cloud Build backend (<=16 unpacked/sharded lanes) AND once under
  # GitHub fallback backend (<=4 combined lanes).
  local out_file_gh="${repo}/github_output_gh.txt"
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null
  )
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$segs_json" "$out_file_gh" >/dev/null
  )

  python3 - "$out_file" "$out_file_gh" "$FAST_YML" "$SEGMENT_YML" "$MERGE_QUEUE_YML" <<'PYEOF'
import json, sys, yaml
import re

out_path, out_gh_path, fast_path, seg_path, mq_path = sys.argv[1:6]
kv = {}
for line in open(out_path, encoding="utf-8"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        kv[k] = v
kv_gh = {}
for line in open(out_gh_path, encoding="utf-8"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        kv_gh[k] = v

segments = json.loads(kv["segments"])
assert segments == ["go-bot", "spec"], f"expected ['go-bot', 'spec'], got {segments}"
assert kv["run_spec"] == "true", f"expected inline spec execution, got {kv.get('run_spec')!r}"
assert kv["ci_backend"] == "cloudbuild", f"expected default ci_backend=cloudbuild, got {kv.get('ci_backend')!r}"
assert json.loads(kv["changed_go_dirs"]) == ["internal/mcp"], f"unexpected changed_go_dirs: {kv.get('changed_go_dirs')!r}"

# Cloud Build mode (CR-025): single heavy segment scales to 4 parallel shards across 32 vCPUs.
matrix_cb = json.loads(kv["matrix"])
assert len(matrix_cb) == 4, f"mcp-only PR on cloudbuild must scale to 4 go-bot shards, got {len(matrix_cb)}: {matrix_cb}"
cb_entries = [e for lane in matrix_cb for e in json.loads(lane["segments_json"])]
assert sorted(e["shard"] for e in cb_entries) == [1, 2, 3, 4]
assert all(e["segment"] == "go-bot" and e["kind"] == "go" and e["total_shards"] == 4 for e in cb_entries)
assert kv["has_segments"] == "true"

# GitHub fallback mode: single shardable segment still adapts to 2 go-bot shards (<=4 runner lanes).
assert kv_gh["ci_backend"] == "github"
matrix = json.loads(kv_gh["matrix"])
assert len(matrix) == 2, f"mcp-only PR on github fallback must adaptively scale to 2 go-bot shards, got {len(matrix)}: {matrix}"
lane_entries = [e for lane in matrix for e in json.loads(lane["segments_json"])]
assert sorted(e["shard"] for e in lane_entries) == [1, 2]
assert all(e["segment"] == "go-bot" and e["kind"] == "go" and e["total_shards"] == 2 for e in lane_entries)
assert all(lane["kinds_csv"] == ",go," and lane["segments_csv"] == ",go-bot," and lane["timeout_minutes"] == 18 for lane in matrix)
assert kv_gh["has_segments"] == "true"

fast = yaml.safe_load(open(fast_path, encoding="utf-8"))
fast_on = fast.get("on") if "on" in fast else fast.get(True)
pr_types = ((fast_on or {}).get("pull_request") or {}).get("types") or []
assert pr_types == ["opened", "synchronize", "reopened", "ready_for_review"], (
    f"fast.yml pull_request.types must include ready_for_review: got {pr_types!r}"
)
jobs = fast["jobs"]
assert set(jobs.keys()) == {"plan", "cloud-build", "segment", "fast-required"}, f"unexpected fast.yml jobs: {set(jobs.keys())}"
assert jobs["plan"]["runs-on"] == "ubuntu-slim"
# cloud-build waits on up to 60m Cloud Build runs (timeout-minutes: 65); ubuntu-slim hard-caps jobs at 15m.
assert jobs["cloud-build"]["runs-on"] == "ubuntu-latest"
assert "plan" in jobs["cloud-build"]["needs"]
assert "plan" in jobs["segment"]["needs"]
assert jobs["segment"]["uses"] == "./.github/workflows/_segment.yml"
assert jobs["fast-required"]["name"] == "fast-required"
assert jobs["fast-required"]["runs-on"] == "ubuntu-slim"
assert set(jobs["fast-required"]["needs"]) == {"plan", "cloud-build", "segment"}

# Verify push to main is gated behind vars.HUGO_MAIN_CI_ENABLED == 'true' (0 runners on default push),
# draft PRs skip plan/cloud-build/segment (0 Cloud Build jobs, 0 segment VMs) while running
# fast-required on ubuntu-slim with exit 1 (failure, never skipped), and ready PRs route to
# cloud-build when ci_backend == 'cloudbuild' and _segment.yml only when ci_backend == 'github'.
def _eval_fast_if(
    expr,
    *,
    event_name="pull_request",
    main_ci="",
    draft=False,
    plan_res="success",
    has_segs="true",
    ci_backend="cloudbuild",
):
    s = str(expr).strip()
    if s.startswith("${{") and s.endswith("}}"):
        s = s[3:-2].strip()
    s = s.replace("always()", "True")
    s = s.replace("github.event.pull_request.draft", repr(draft))
    s = s.replace("github.event_name", repr(event_name))
    s = s.replace("vars.HUGO_MAIN_CI_ENABLED", repr(main_ci))
    s = s.replace("needs.plan.result", repr(plan_res))
    s = s.replace("needs.plan.outputs.has_segments", repr(has_segs))
    s = s.replace("needs.plan.outputs.ci_backend", repr(ci_backend))
    s = re.sub(r"!\s*\(", " not (", s)
    s = re.sub(r"\btrue\b", "True", s)
    s = re.sub(r"\bfalse\b", "False", s)
    s = s.replace("&&", " and ").replace("||", " or ")
    return bool(eval(s, {"__builtins__": {}}, {}))

plan_if = jobs["plan"].get("if", "")
cb_if = jobs["cloud-build"].get("if", "")
req_if = jobs["fast-required"].get("if", "")
seg_if = jobs["segment"].get("if", "")
assert "vars.HUGO_MAIN_CI_ENABLED == 'true'" in plan_if, f"plan job must gate push behind HUGO_MAIN_CI_ENABLED: {plan_if!r}"
assert "always()" in req_if and "vars.HUGO_MAIN_CI_ENABLED == 'true'" in req_if, f"fast-required must keep always() and gate push: {req_if!r}"
for ev in ("pull_request", "merge_group", "workflow_dispatch"):
    assert _eval_fast_if(plan_if, event_name=ev) is True
    assert _eval_fast_if(req_if, event_name=ev) is True
    assert _eval_fast_if(cb_if, event_name=ev, ci_backend="cloudbuild") is True
    assert _eval_fast_if(seg_if, event_name=ev, ci_backend="cloudbuild") is False, "segment must NOT run when ci_backend=cloudbuild"
    assert _eval_fast_if(cb_if, event_name=ev, ci_backend="github") is False, "cloud-build must NOT run when ci_backend=github"
    assert _eval_fast_if(seg_if, event_name=ev, ci_backend="github") is True
assert _eval_fast_if(plan_if, event_name="push", main_ci="") is False, "push to main must skip plan when HUGO_MAIN_CI_ENABLED unset"
assert _eval_fast_if(req_if, event_name="push", main_ci="") is False, "push to main must skip fast-required when HUGO_MAIN_CI_ENABLED unset"
assert _eval_fast_if(cb_if, event_name="push", main_ci="", plan_res="skipped") is False, "cloud-build must skip when plan is skipped"
assert _eval_fast_if(seg_if, event_name="push", main_ci="", plan_res="skipped") is False, "segment must skip when plan is skipped"
assert _eval_fast_if(plan_if, event_name="push", main_ci="true") is True
assert _eval_fast_if(req_if, event_name="push", main_ci="true") is True
assert _eval_fast_if(plan_if, event_name="pull_request", draft=True) is False, "draft PR must skip plan"
assert _eval_fast_if(cb_if, event_name="pull_request", draft=True, plan_res="skipped") is False, "draft PR must skip cloud-build (0 Cloud Build jobs)"
assert _eval_fast_if(seg_if, event_name="pull_request", draft=True, plan_res="skipped") is False, "draft PR must skip segment (0 segment VMs)"
assert _eval_fast_if(req_if, event_name="pull_request", draft=True) is True, "draft PR must run fast-required on ubuntu-slim and fail closed (not skipped)"
assert _eval_fast_if(req_if, event_name="pull_request", draft=False) is True, "ready PR must run fast-required"
req_step_run = "\n".join(str(s.get("run", "")) for s in jobs["fast-required"]["steps"])
assert "Draft PR: segment VMs deferred until ready_for_review or Integration Train" in req_step_run, (
    "fast-required step must emit clear deferred notice and exit 1 on draft PRs"
)
assert "exit 1" in req_step_run, "fast-required step must exit 1 on draft PRs"

for jname, jdef in jobs.items():
    if "timeout-minutes" in jdef:
        if jname == "cloud-build":
            assert 60 <= int(jdef["timeout-minutes"]) <= 75, f"cloud-build timeout out of expected 60..75m range: {jdef['timeout-minutes']}"
        else:
            assert int(jdef["timeout-minutes"]) < 10, f"fast.yml job {jname} timeout >= 10m"

seg_wf = yaml.safe_load(open(seg_path, encoding="utf-8"))
seg_inputs = (((seg_wf.get("on") or seg_wf.get(True)) or {}).get("workflow_call") or {}).get("inputs") or {}
assert "caller_event_name" in seg_inputs, "reusable segment workflow must accept caller_event_name"
assert str(seg_wf["jobs"]["run"]["timeout-minutes"]).strip() == "${{ inputs.timeout_minutes }}"

mq = yaml.safe_load(open(mq_path, encoding="utf-8"))
assert mq["merge_queue"]["max_entries_to_build"] == 10
assert mq["merge_queue"]["max_entries_to_merge"] == 10
assert mq["required_status_checks"]["contexts"] == ["fast-required"]
PYEOF

  # Also verify BOTH backends:
  #  - GitHub fallback (`VAR_CI_BACKEND=github`): <=4 lanes (docs=0, infra=1, flutter=1, go.mod=2, go.mod+infra=3, all-10<=4)
  #  - Cloud Build default (`CR-025`): <=16 unpacked/sharded concurrent lanes (docs=0, flutter=1, infra=4, go.mod=14, all-10=16)
  local docs_segs_json docs_out="${repo}/github_output_docs.txt"
  docs_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files docs/spec/DOMAIN-FLOWS.md)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$docs_segs_json" "$docs_out" >/dev/null
  )

  local infra_segs_json infra_out_file="${repo}/github_output_infra.txt" infra_out_cb="${repo}/github_output_infra_cb.txt"
  infra_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files scripts/ci/infra-segment.sh)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$infra_segs_json" "$infra_out_file" >/dev/null
  )
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$infra_segs_json" "$infra_out_cb" >/dev/null
  )

  local all_segs_json all_out_file="${repo}/github_output_all.txt" all_out_cb="${repo}/github_output_all_cb.txt"
  all_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --all --json)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$all_segs_json" "$all_out_file" >/dev/null
  )
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$all_segs_json" "$all_out_cb" >/dev/null
  )

  local flutter_segs_json flutter_out="${repo}/github_output_flutter.txt"
  flutter_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files apps/hugo_app/lib/main.dart)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$flutter_segs_json" "$flutter_out" >/dev/null
  )

  local gomod_segs_json gomod_out="${repo}/github_output_gomod.txt" gomod_out_cb="${repo}/github_output_gomod_cb.txt"
  gomod_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files go.mod)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$gomod_segs_json" "$gomod_out" >/dev/null
  )
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$gomod_segs_json" "$gomod_out_cb" >/dev/null
  )

  local gomod_infra_segs_json gomod_infra_out="${repo}/github_output_gomod_infra.txt"
  gomod_infra_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files go.mod scripts/ci/infra-segment.sh)"
  (
    cd "$repo"
    VAR_CI_BACKEND="github" HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$gomod_infra_segs_json" "$gomod_infra_out" >/dev/null
  )

  python3 - "$docs_out" "$infra_out_file" "$all_out_file" "$flutter_out" "$gomod_out" "$gomod_infra_out" "${REPO_ROOT}/scripts/ci/plan.py" "$infra_out_cb" "$all_out_cb" "$gomod_out_cb" <<'PYEOF'
import json, sys

def load_kv(path):
    kv = {}
    for line in open(path, encoding="utf-8"):
        if "=" in line:
            k, v = line.rstrip("\n").split("=", 1)
            kv[k] = v
    return kv

docs_kv = load_kv(sys.argv[1])
assert json.loads(docs_kv["segments"]) == ["spec"]
assert docs_kv["run_spec"] == "true"
assert docs_kv["has_segments"] == "false"
assert json.loads(docs_kv["matrix"]) == []

infra_kv = load_kv(sys.argv[2])
assert json.loads(infra_kv["segments"]) == ["infra", "spec"]
assert infra_kv["run_spec"] == "true"
infra_matrix = json.loads(infra_kv["matrix"])
assert len(infra_matrix) == 1, f"expected single-shard infra lane on github fallback, got {len(infra_matrix)}: {infra_matrix}"
infra_entries = [e for lane in infra_matrix for e in json.loads(lane["segments_json"])]
assert infra_entries == [{"segment": "infra", "kind": "infra", "shard": 1, "total_shards": 1}], infra_entries
assert infra_matrix[0]["timeout_minutes"] == 25

all_kv = load_kv(sys.argv[3])
all_segs = json.loads(all_kv["segments"])
assert len(all_segs) == 10 and all_kv["run_spec"] == "true"
all_matrix = json.loads(all_kv["matrix"])
assert 1 <= len(all_matrix) <= 4, f"all-10-segments PR on github fallback must cap at <=4 runner lanes, got {len(all_matrix)}: {all_matrix}"
covered = []
all_timeouts = {}
for lane in all_matrix:
    assert lane["lane_slug"] and "/" not in lane["lane_slug"] and " " not in lane["lane_slug"]
    all_timeouts[lane["lane"]] = lane["timeout_minutes"]
    for e in json.loads(lane["segments_json"]):
        covered.append(e["segment"])
assert sorted(covered) == sorted(s for s in all_segs if s != "spec"), (
    f"4-lane plan must cover every non-spec segment exactly once: got {sorted(covered)}"
)
assert all_timeouts == {"go": 45, "clients": 25, "openapi": 25, "infra": 25}, (
    f"unexpected all-segments lane timeouts: {all_timeouts}"
)

flutter_kv = load_kv(sys.argv[4])
flutter_matrix = json.loads(flutter_kv["matrix"])
assert len(flutter_matrix) == 1 and flutter_matrix[0]["lane"] == "flutter" and flutter_matrix[0]["timeout_minutes"] == 18, f"unexpected flutter matrix: {flutter_matrix}"

gomod_kv = load_kv(sys.argv[5])
gomod_matrix = json.loads(gomod_kv["matrix"])
assert len(gomod_matrix) == 2, f"go.mod on github fallback must pack into 2 pure-Go lanes, got {gomod_matrix}"
assert all(lane["kinds_csv"] == ",go," and lane["timeout_minutes"] == 35 for lane in gomod_matrix), f"go.mod lanes must be pure Go with 35m timeout: {gomod_matrix}"

gomod_infra_kv = load_kv(sys.argv[6])
gomod_infra_matrix = json.loads(gomod_infra_kv["matrix"])
assert len(gomod_infra_matrix) == 3, f"go.mod + infra on github fallback must use 3 lanes (2 Go + 1 infra), got {gomod_infra_matrix}"
gi_go = [l for l in gomod_infra_matrix if l["kinds_csv"] == ",go,"]
gi_infra = [l for l in gomod_infra_matrix if l["kinds_csv"] == ",infra,"]
assert len(gi_go) == 2 and all(l["timeout_minutes"] == 35 for l in gi_go), f"expected 2 Go lanes @35m: {gi_go}"
assert len(gi_infra) == 1 and gi_infra[0]["timeout_minutes"] == 25, f"expected 1 infra lane @25m: {gi_infra}"

# CR-025 Cloud Build 16-lane unpacked/sharded plans:
infra_cb = json.loads(load_kv(sys.argv[8])["matrix"])
assert len(infra_cb) == 4, f"infra-only PR on cloudbuild must emit 4 shards, got {len(infra_cb)}: {infra_cb}"
assert sorted(json.loads(l["segments_json"])[0]["shard"] for l in infra_cb) == [1, 2, 3, 4]

all_cb = json.loads(load_kv(sys.argv[9])["matrix"])
assert len(all_cb) == 16, f"all-10-segments PR on cloudbuild must unpack & shard into 16 lanes, got {len(all_cb)}: {all_cb}"
# Every Cloud Build lane holds exactly 1 segment entry (zero multi-segment sequential packing).
assert all(len(json.loads(l["segments_json"])) == 1 for l in all_cb), f"expected zero multi-segment packing on cloudbuild: {all_cb}"
cb_by_seg = {}
for l in all_cb:
    e = json.loads(l["segments_json"])[0]
    cb_by_seg.setdefault(e["segment"], []).append((e["shard"], e["total_shards"]))
assert set(cb_by_seg.keys()) == {s for s in all_segs if s != "spec"}, f"cloudbuild plan missing segments: {cb_by_seg}"
for seg, shards in cb_by_seg.items():
    tot = shards[0][1]
    assert sorted(s for s, _ in shards) == list(range(1, tot + 1)), f"broken shard coverage for {seg}: {shards}"
assert len(cb_by_seg["go-cloud"]) == 4 and len(cb_by_seg["go-bot"]) == 2 and len(cb_by_seg["web"]) == 2 and len(cb_by_seg["infra"]) == 2 and len(cb_by_seg["go-core"]) == 2, cb_by_seg

gomod_cb = json.loads(load_kv(sys.argv[10])["matrix"])
assert len(gomod_cb) == 14, f"go.mod on cloudbuild must unpack & shard into 14 pure-Go lanes, got {len(gomod_cb)}: {gomod_cb}"
assert all(len(json.loads(l["segments_json"])) == 1 and l["kinds_csv"] == ",go," for l in gomod_cb)

import importlib.util
_plan_spec = importlib.util.spec_from_file_location("ci_plan", sys.argv[7])
_ci_plan = importlib.util.module_from_spec(_plan_spec)
_plan_spec.loader.exec_module(_ci_plan)
assert _ci_plan.compute_timeout([
    {"segment": "go-core", "kind": "go", "shard": 1, "total_shards": 1},
    {"segment": "go-cloud", "kind": "go", "shard": 1, "total_shards": 1},
    {"segment": "go-bot", "kind": "go", "shard": 1, "total_shards": 1},
]) == 45, "3-segment combined Go lane must get 45m timeout"
assert _ci_plan.compute_timeout([
    {"segment": "go-core", "kind": "go", "shard": 1, "total_shards": 1},
    {"segment": "go-cloud", "kind": "go", "shard": 1, "total_shards": 1},
]) == 35, "2-segment combined Go lane must get 35m timeout"
PYEOF
}

# AC2: Given a PR that changes code without docs/spec/** and without a Spec-Impact trailer,
# the spec segment fails with the path-to-doc map hint (and enforces API + HUGO/** rules).
test_AC2_code_change_without_spec_or_trailer_fails_with_doc_hint() {
  local repo py_script out rc
  repo="$(make_temp_repo)"
  trap "rm -rf '$repo'" EXIT
  py_script="${repo}/spec_sync.py"
  extract_step_python "$SEGMENT_YML" "Enforce spec-sync gate (bootstrap until CON-SPEC-SYNC)" > "$py_script"

  # Case 1: Code change without docs/spec/** or Spec-Impact trailer -> must fail with path-to-doc hint.
  git -C "$repo" checkout -q -b pr/no-spec
  printf 'package mcp\nfunc Server() {}\n' > "$repo/internal/mcp/server.go"
  git -C "$repo" add internal/mcp/server.go
  git -C "$repo" commit -q -m "feat(mcp): add server stub"

  rc=0
  out="$(cd "$repo" && PR_BODY="" python3 "$py_script" "origin/main" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || { printf 'FAIL [AC2 case1]: expected failure when docs/spec/** and trailer missing\n' >&2; return 1; }
  assert_contains "Path-to-doc map hint" "$out" "AC2 case1 hint header"
  assert_contains "internal/mcp/server.go -> docs/spec/DOMAIN-FLOWS.md" "$out" "AC2 case1 doc mapping"

  # Case 2: Spec-Impact trailer with fewer than 10 words -> must still fail.
  rc=0
  out="$(cd "$repo" && PR_BODY="Spec-Impact: none — too short reason" python3 "$py_script" "origin/main" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || { printf 'FAIL [AC2 case2]: expected failure for <10 word Spec-Impact reason\n' >&2; return 1; }

  # Case 3: Non-API code change with valid 10+ word Spec-Impact trailer -> must pass.
  out="$(cd "$repo" && PR_BODY="Spec-Impact: none — internal helper rename with zero API or spec behavior changes" python3 "$py_script" "origin/main" 2>&1)"
  assert_contains "[spec-sync] OK" "$out" "AC2 case3 valid trailer"

  # Case 3b: merge_group event with empty PR_BODY resolves PR #42 via gh-readonly-queue ref.
  local stub_bin="${repo}/stub_bin"
  mkdir -p "$stub_bin"
  cat > "${stub_bin}/gh" <<'GHEOF'
#!/usr/bin/env bash
if [ "${1:-}" = "api" ] && [ "${2:-}" = "repos/smlsr/HuGo/pulls/42" ]; then
  if [ "${STUB_PR_HAS_TRAILER:-0}" = "1" ]; then
    printf 'PR #42 title\n\nSpec-Impact: none — merge queue PR body with ten or more words explaining zero spec change\n'
  else
    printf 'PR #42 title\n\nNo spec impact trailer here.\n'
  fi
  exit 0
fi
exit 1
GHEOF
  chmod +x "${stub_bin}/gh"

  out="$(cd "$repo" && PATH="${stub_bin}:${PATH}" PR_BODY="" GH_TOKEN="stub" GITHUB_REPOSITORY="smlsr/HuGo" \
    GITHUB_EVENT_NAME="merge_group" GITHUB_REF="refs/heads/gh-readonly-queue/main/pr-42-deadbeef" \
    MERGE_GROUP_HEAD_REF="refs/heads/gh-readonly-queue/main/pr-42-deadbeef" STUB_PR_HAS_TRAILER=1 \
    python3 "$py_script" "origin/main" 2>&1)"
  assert_contains "[spec-sync] OK" "$out" "AC2 case3b merge_group PR #42 body lookup passes"

  rc=0
  out="$(cd "$repo" && PATH="${stub_bin}:${PATH}" PR_BODY="" GH_TOKEN="stub" GITHUB_REPOSITORY="smlsr/HuGo" \
    GITHUB_EVENT_NAME="merge_group" GITHUB_REF="refs/heads/gh-readonly-queue/main/pr-42-deadbeef" \
    MERGE_GROUP_HEAD_REF="refs/heads/gh-readonly-queue/main/pr-42-deadbeef" STUB_PR_HAS_TRAILER=0 \
    python3 "$py_script" "origin/main" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || { printf 'FAIL [AC2 case3b]: merge_group PR without Spec-Impact trailer must fail\n' >&2; exit 1; }

  # Case 4: API change can NEVER use Spec-Impact: none trailer -> must fail with docs/spec/API.md hint.
  git -C "$repo" checkout -q main
  git -C "$repo" checkout -q -b pr/api-no-spec
  printf 'openapi: 3.1.0\ninfo:\n  title: HUGO\n' > "$repo/api/openapi/hugo.yaml"
  git -C "$repo" add api/openapi/hugo.yaml
  git -C "$repo" commit -q -m "feat(api): update openapi spec"
  rc=0
  out="$(cd "$repo" && PR_BODY="Spec-Impact: none — attempting to skip spec update on an OpenAPI document change" python3 "$py_script" "origin/main" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || { printf 'FAIL [AC2 case4]: API change must never pass with Spec-Impact: none\n' >&2; return 1; }
  assert_contains "api/openapi/hugo.yaml -> docs/spec/API.md" "$out" "AC2 case4 API doc hint"

  # Case 5: Code change WITH docs/spec/** updated -> must pass.
  git -C "$repo" checkout -q pr/no-spec
  printf '\n- Added MCP server flow.\n' >> "$repo/docs/spec/DOMAIN-FLOWS.md"
  git -C "$repo" add docs/spec/DOMAIN-FLOWS.md
  git -C "$repo" commit -q -m "docs(spec): document MCP server flow"
  out="$(cd "$repo" && PR_BODY="" python3 "$py_script" "origin/main" 2>&1)"
  assert_contains "[spec-sync] OK" "$out" "AC2 case5 spec updated"

  # Case 6: HUGO/** edit -> must fail even if docs/spec/** was also updated.
  printf '{"tampered": true}\n' > "$repo/HUGO/tickets/HUGO_TICKETS.json"
  git -C "$repo" add HUGO/tickets/HUGO_TICKETS.json
  git -C "$repo" commit -q -m "bad: edit HUGO pack"
  rc=0
  out="$(cd "$repo" && PR_BODY="" python3 "$py_script" "origin/main" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || { printf 'FAIL [AC2 case6]: HUGO/** edit must fail\n' >&2; return 1; }
  assert_contains "HUGO/** is read-only" "$out" "AC2 case6 HUGO read-only"
}

# AC3: Given a PR pushed with HUGO_SKIP_CI=1, fast.yml detects it and posts a notice
# that local CI was skipped.
test_AC3_hugo_skip_ci_posts_local_ci_skipped_notice() {
  local repo py_script out_file segs_json
  repo="$(make_temp_repo)"
  trap "rm -rf '$repo'" EXIT
  py_script="${repo}/plan_step.py"
  out_file="${repo}/github_output.txt"
  extract_step_python "$FAST_YML" "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI" > "$py_script"

  git -C "$repo" checkout -q -b pr/skip-check
  printf 'package mcp\nfunc SkipTest() {}\n' > "$repo/internal/mcp/skip.go"
  git -C "$repo" add internal/mcp/skip.go
  git -C "$repo" commit -q -m "feat(mcp): normal commit without skip flag"
  segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --base origin/main --committed-only --json)"

  # 1. Clean PR (even mentioning HUGO_SKIP_CI=1 in prose) -> local_ci_skipped=false
  : > "$out_file"
  (cd "$repo" && HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="Documents HUGO_SKIP_CI=1 detection behavior." PR_LABELS_JSON="[]" python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null)
  assert_contains "local_ci_skipped=false" "$(cat "$out_file")" "AC3 clean PR not skipped (prose mention ignored)"

  # 2. Env HUGO_SKIP_CI=1 -> local_ci_skipped=true
  : > "$out_file"
  (cd "$repo" && HUGO_SKIP_CI="1" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null)
  assert_contains "local_ci_skipped=true" "$(cat "$out_file")" "AC3 env HUGO_SKIP_CI=1"

  # 3. PR body with HUGO_SKIP_CI=1 -> local_ci_skipped=true
  : > "$out_file"
  (cd "$repo" && HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY=$'Summary\nHUGO_SKIP_CI=1\n' PR_LABELS_JSON="[]" python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null)
  assert_contains "local_ci_skipped=true" "$(cat "$out_file")" "AC3 PR body HUGO_SKIP_CI=1"

  # 4. PR label skip-local-ci -> local_ci_skipped=true
  : > "$out_file"
  (cd "$repo" && HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON='["skip-local-ci"]' python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null)
  assert_contains "local_ci_skipped=true" "$(cat "$out_file")" "AC3 PR label skip-local-ci"

  # 5. Commit message trailer HUGO_SKIP_CI=1 -> local_ci_skipped=true
  printf '// pushed with skip\n' >> "$repo/internal/mcp/skip.go"
  git -C "$repo" add internal/mcp/skip.go
  git -C "$repo" commit -q -m $'chore(mcp): emergency push\n\nHUGO_SKIP_CI=1'
  : > "$out_file"
  (cd "$repo" && HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null)
  assert_contains "local_ci_skipped=true" "$(cat "$out_file")" "AC3 commit trailer HUGO_SKIP_CI=1"

  # 6. Verify inline HUGO_SKIP_CI notice steps in fast.yml's `plan` job (no separate VM).
  python3 - "$FAST_YML" <<'PYEOF'
import sys, yaml

fast = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
job = fast["jobs"]["plan"]
assert job["permissions"]["pull-requests"] == "write"
emit_step = next(s for s in job["steps"] if s.get("name") == "Emit local CI skip notice")
comment_step = next(s for s in job["steps"] if s.get("name") == "Post or update PR notice comment")
assert emit_step["if"] == "steps.plan.outputs.local_ci_skipped == 'true'"
assert "steps.plan.outputs.local_ci_skipped == 'true'" in comment_step["if"]
runs = str(emit_step.get("run", "")) + "\n" + str((comment_step.get("with") or {}).get("script", ""))
assert "::notice title=Local CI skipped (HUGO_SKIP_CI=1)" in runs
assert "<!-- hugo-skip-ci-notice -->" in runs
assert "GITHUB_STEP_SUMMARY" in runs
PYEOF
}

# AC4: shard.sh partitioning, determinism, stability, Go + Vitest modes, error handling,
# workflow YAML safety (no untrusted direct interpolation), and documentation presence.
test_AC4_shard_sh_partitioning_determinism_and_workflow_lint() {
  local tmp_dir items_file all_out sorted_items run1 run2 rc err_out
  tmp_dir="$(mktemp -d)"
  trap "rm -rf '$tmp_dir'" EXIT

  # 1. Pipe mode: 40 packages across 8 shards -> exact disjoint union + deterministic + hash-stable.
  items_file="${tmp_dir}/pkgs.txt"
  for i in $(seq -w 1 40); do
    printf 'github.com/hugo-ai/hugo/internal/pkg%s\n' "$i"
  done > "$items_file"

  all_out="${tmp_dir}/union.txt"
  : > "$all_out"
  for s in $(seq 1 8); do
    bash "$SHARD_SCRIPT" "${s}/8" < "$items_file" >> "$all_out"
  done
  sorted_items="$(sort "$items_file")"
  assert_eq "$sorted_items" "$(sort "$all_out")" "AC4 8-shard pipe mode disjoint union"
  assert_eq "40" "$(wc -l < "$all_out" | tr -d ' ')" "AC4 8-shard total line count (no duplicates)"

  run1="$(bash "$SHARD_SCRIPT" 3/8 < "$items_file")"
  run2="$(bash "$SHARD_SCRIPT" 3/8 < "$items_file")"
  assert_eq "$run1" "$run2" "AC4 hash sharding determinism"

  # Hash stability: adding a 41st package must not reassign any existing package out of shard 3/8.
  cp "$items_file" "${tmp_dir}/pkgs41.txt"
  printf 'github.com/hugo-ai/hugo/internal/pkg41\n' >> "${tmp_dir}/pkgs41.txt"
  local run1_41
  run1_41="$(bash "$SHARD_SCRIPT" 3/8 < "${tmp_dir}/pkgs41.txt" | grep -v 'pkg41$' || true)"
  assert_eq "$run1" "$run1_41" "AC4 consistent hash stability on package addition"

  # 2. --json and --count modes.
  local json_out count_out
  json_out="$(bash "$SHARD_SCRIPT" --json 1/8 < "$items_file")"
  count_out="$(bash "$SHARD_SCRIPT" --count 1/8 < "$items_file")"
  python3 - "$json_out" "$count_out" <<'PYEOF'
import json, sys
arr = json.loads(sys.argv[1])
assert isinstance(arr, list)
assert len(arr) == int(sys.argv[2])
PYEOF

  # 3. Go mode against real repository packages (internal/ and pkg/).
  local go_expected go_union
  go_expected="$(cd "$REPO_ROOT" && go list ./internal/... ./pkg/... | sort)"
  : > "${tmp_dir}/go_union.txt"
  for s in $(seq 1 8); do
    (cd "$REPO_ROOT" && bash "$SHARD_SCRIPT" go "${s}/8" internal pkg) >> "${tmp_dir}/go_union.txt"
  done
  go_union="$(sort "${tmp_dir}/go_union.txt")"
  assert_eq "$go_expected" "$go_union" "AC4 go mode 8-shard disjoint union"

  # 4. Vitest mode across 4 shards with --relative (ignoring node_modules and dist).
  local web_dir="${tmp_dir}/web"
  mkdir -p "$web_dir/src/a" "$web_dir/src/b" "$web_dir/node_modules/pkg" "$web_dir/dist"
  for i in 1 2 3 4 5 6 7 8; do
    touch "$web_dir/src/a/comp${i}.test.tsx"
    touch "$web_dir/src/b/util${i}.spec.ts"
  done
  touch "$web_dir/node_modules/pkg/ignored.test.ts"
  touch "$web_dir/dist/ignored.spec.js"

  : > "${tmp_dir}/vitest_union.txt"
  for s in 1 2 3 4; do
    bash "$SHARD_SCRIPT" vitest "${s}/4" --relative "$web_dir" >> "${tmp_dir}/vitest_union.txt"
  done
  assert_eq "16" "$(wc -l < "${tmp_dir}/vitest_union.txt" | tr -d ' ')" "AC4 vitest 4-shard total count"
  assert_eq "16" "$(sort -u "${tmp_dir}/vitest_union.txt" | wc -l | tr -d ' ')" "AC4 vitest 4-shard disjoint unique count"
  if grep -qE '(node_modules|dist)' "${tmp_dir}/vitest_union.txt"; then
    printf 'FAIL [AC4 vitest ignores node_modules/dist]: leaked ignored directory\n' >&2
    return 1
  fi

  # 4b. Infra mode across 4 shards against real tests/infra/: exact disjoint union with 0 omissions.
  local infra_all_expected infra_non_docker_expected infra_union_nd infra_union_all
  infra_all_expected="$(cd "$REPO_ROOT" && find tests/infra -maxdepth 1 -type f -name '*_test.sh' | sed 's|^\./||' | LC_ALL=C sort)"
  infra_non_docker_expected="$(list_expected_non_docker_infra_tests "$REPO_ROOT")"
  : > "${tmp_dir}/infra_nd_union.txt"
  : > "${tmp_dir}/infra_all_union.txt"
  for s in 1 2 3 4; do
    (cd "$REPO_ROOT" && bash "$SHARD_SCRIPT" infra "${s}/4" tests/infra) >> "${tmp_dir}/infra_nd_union.txt"
    (cd "$REPO_ROOT" && bash "$SHARD_SCRIPT" infra "${s}/4" --include-docker tests/infra) >> "${tmp_dir}/infra_all_union.txt"
  done
  infra_union_nd="$(LC_ALL=C sort "${tmp_dir}/infra_nd_union.txt")"
  infra_union_all="$(LC_ALL=C sort "${tmp_dir}/infra_all_union.txt")"
  assert_eq "$infra_non_docker_expected" "$infra_union_nd" "AC4 infra mode 4-shard non-Docker disjoint union"
  assert_contains "tests/infra/shard_test.sh" "$infra_union_nd" "AC4 shard_test.sh itself must not be classified as a Docker test"
  assert_contains "tests/infra/slow_ci_test.sh" "$infra_union_nd" "AC4 slow_ci_test.sh must not be classified as a Docker test"
  assert_eq "$(printf '%s\n' "$infra_non_docker_expected" | wc -l | tr -d ' ')" "$(wc -l < "${tmp_dir}/infra_nd_union.txt" | tr -d ' ')" "AC4 infra mode 4-shard non-Docker no duplicates"
  assert_eq "$infra_all_expected" "$infra_union_all" "AC4 infra mode 4-shard --include-docker disjoint union"
  assert_eq "$(printf '%s\n' "$infra_all_expected" | wc -l | tr -d ' ')" "$(wc -l < "${tmp_dir}/infra_all_union.txt" | tr -d ' ')" "AC4 infra mode 4-shard --include-docker no duplicates"

  # 4c. infra-segment.sh unit sharded execution: all non-Docker tests run exactly once across 4 shards,
  #     Docker tests skipped & logged on shard 1 only, child tests receive unset SHARD_* vars, invalid shards fail closed.
  local infra_repo="${tmp_dir}/infra_repo"
  local ran_log="${tmp_dir}/infra_ran.log"
  mkdir -p "${infra_repo}/scripts/ci" "${infra_repo}/tests/infra"
  cp "${REPO_ROOT}/scripts/ci/infra-segment.sh" "${infra_repo}/scripts/ci/infra-segment.sh"
  cp "${REPO_ROOT}/scripts/ci/shard.sh" "${infra_repo}/scripts/ci/shard.sh"
  chmod +x "${infra_repo}/scripts/ci/infra-segment.sh" "${infra_repo}/scripts/ci/shard.sh"
  : > "$ran_log"

  for n in 1 2 3 4 5 6; do
    cat > "${infra_repo}/tests/infra/unit_${n}_test.sh" <<SHEOF
#!/usr/bin/env bash
set -euo pipefail
if [ -n "\${SHARD_INDEX:-}" ] || [ -n "\${SHARD_TOTAL:-}" ]; then
  echo "leaked shard env: \${SHARD_INDEX:-}/\${SHARD_TOTAL:-}" >&2
  exit 1
fi
printf 'unit_${n}_test.sh\n' >> "${ran_log}"
SHEOF
    chmod +x "${infra_repo}/tests/infra/unit_${n}_test.sh"
  done
  cat > "${infra_repo}/tests/infra/stack_fake_test.sh" <<SHEOF
#!/usr/bin/env bash
printf 'stack_fake_test.sh\n' >> "${ran_log}"
exit 1
SHEOF
  {
    printf '#!/usr/bin/env bash\n'
    printf '%s %s\n' "make" "up"
    printf "printf 'make_up_test.sh\\\\n' >> '%s'\n" "${ran_log}"
    printf 'exit 1\n'
  } > "${infra_repo}/tests/infra/make_up_test.sh"
  {
    printf '#!/usr/bin/env bash\n'
    printf '%s %s\n' "make" "up"
    printf "printf 'z_stack_test.sh\\\\n' >> '%s'\n" "${ran_log}"
    printf 'exit 1\n'
  } > "${infra_repo}/tests/infra/z_stack_test.sh"
  chmod +x "${infra_repo}/tests/infra/stack_fake_test.sh" "${infra_repo}/tests/infra/make_up_test.sh" "${infra_repo}/tests/infra/z_stack_test.sh"

  # Verify the non-Docker classifier loop succeeds under pipefail even when the alphabetically last file is a Docker test.
  local z_fixture_expected z_fixture_actual
  z_fixture_expected="$(list_expected_non_docker_infra_tests "$infra_repo")"
  z_fixture_actual="$(cd "$infra_repo" && bash scripts/ci/shard.sh infra 1/1 tests/infra)"
  assert_eq "$z_fixture_expected" "$z_fixture_actual" "AC4 classifier loop handles alphabetically last Docker test z_stack_test.sh"

  local shard1_out shard2_out
  shard1_out="$(cd "$infra_repo" && env -u HUGO_CI_SKIP_INFRA_TESTS -u HUGO_CI_DOCKER_TESTS SHARD_INDEX=1 SHARD_TOTAL=4 bash scripts/ci/infra-segment.sh unit 2>&1)"
  assert_contains "skipping Docker stack test tests/infra/stack_fake_test.sh" "$shard1_out" "AC4 infra-segment shard 1 logs skipped stack test"
  assert_contains "skipping Docker stack test tests/infra/make_up_test.sh" "$shard1_out" "AC4 infra-segment shard 1 logs skipped make_up_test"
  assert_contains "skipping Docker stack test tests/infra/z_stack_test.sh" "$shard1_out" "AC4 infra-segment shard 1 logs skipped z_stack_test"
  for s in 2 3 4; do
    shard2_out="$(cd "$infra_repo" && env -u HUGO_CI_SKIP_INFRA_TESTS -u HUGO_CI_DOCKER_TESTS SHARD_INDEX="$s" SHARD_TOTAL=4 bash scripts/ci/infra-segment.sh unit 2>&1)"
    if [[ "$shard2_out" == *"skipping Docker stack test"* ]]; then
      printf 'FAIL [AC4 infra-segment shard %s]: Docker skip notice should only print on shard 1\n' "$s" >&2
      return 1
    fi
  done
  assert_eq "$(printf 'unit_1_test.sh\nunit_2_test.sh\nunit_3_test.sh\nunit_4_test.sh\nunit_5_test.sh\nunit_6_test.sh')" \
    "$(LC_ALL=C sort "$ran_log")" "AC4 infra-segment 4 shards ran every non-Docker test exactly once"
  assert_eq "6" "$(wc -l < "$ran_log" | tr -d ' ')" "AC4 infra-segment 4 shards total executions = 6"

  # Fail-closed validation on malformed SHARD_INDEX / SHARD_TOTAL combinations.
  for pair in "1:" ":4" "0:4" "5:4" "01:4" "abc:4"; do
    local si="${pair%%:*}"
    local st="${pair#*:}"
    rc=0
    (cd "$infra_repo" && env -u HUGO_CI_SKIP_INFRA_TESTS SHARD_INDEX="$si" SHARD_TOTAL="$st" bash scripts/ci/infra-segment.sh unit >/dev/null 2>&1) || rc=$?
    assert_eq "2" "$rc" "AC4 infra-segment rejects invalid SHARD_INDEX=${si} SHARD_TOTAL=${st}"
  done

  # 5. Invalid shard spec must fail cleanly.
  for bad in "0/8" "9/8" "1/0" "bad"; do
    rc=0
    err_out="$(bash "$SHARD_SCRIPT" "$bad" < "$items_file" 2>&1)" || rc=$?
    [ "$rc" -ne 0 ] || { printf 'FAIL [AC4 invalid spec %s]: expected non-zero exit\n' "$bad" >&2; return 1; }
  done

  # 6. Workflow YAML validity, security check, BASE_REF isolation, pinned OpenAPI tools,
  #    merge_group squash config, JUnit phase merging, and doc check.
  [ -f "$FAST_PATH_DOC" ] || { printf 'FAIL [AC4 docs]: missing %s\n' "$FAST_PATH_DOC" >&2; exit 1; }
  python3 - "$FAST_YML" "$SEGMENT_YML" "$CACHE_WARM_YML" "$MERGE_QUEUE_YML" "$FAST_PATH_DOC" "$tmp_dir" <<'PYEOF'
import os, re, subprocess, sys, xml.etree.ElementTree as ET, yaml

fast_path, seg_path, cache_warm_path, mq_path, doc_path, tmp_dir = sys.argv[1:7]
for p in (fast_path, seg_path, cache_warm_path, mq_path):
    doc = yaml.safe_load(open(p, encoding="utf-8"))
    assert isinstance(doc, dict), f"{p} is not a YAML mapping"

untrusted_re = re.compile(r"\$\{\{\s*github\.event\.pull_request\.(body|title)\b")
for p in (fast_path, seg_path):
    wf = yaml.safe_load(open(p, encoding="utf-8"))
    for jname, jdef in (wf.get("jobs") or {}).items():
        for step in jdef.get("steps") or []:
            run_text = str(step.get("run", ""))
            assert not untrusted_re.search(run_text), f"untrusted interpolation in {p} job={jname}"

seg_wf = yaml.safe_load(open(seg_path, encoding="utf-8"))
fast_wf = yaml.safe_load(open(fast_path, encoding="utf-8"))
cache_warm_wf = yaml.safe_load(open(cache_warm_path, encoding="utf-8"))
assert (fast_wf.get("permissions") or {}).get("pull-requests") == "read", "fast.yml must grant pull-requests: read"
assert (seg_wf.get("permissions") or {}).get("pull-requests") == "read", "_segment.yml must grant pull-requests: read"
assert fast_wf["jobs"]["plan"]["runs-on"] == "ubuntu-slim", "plan must run on ubuntu-slim"
assert fast_wf["jobs"]["fast-required"]["runs-on"] == "ubuntu-slim", "fast-required must run on ubuntu-slim"

# CR-004 + CR-013: fast.yml cancels superseded PR and main push runs while never cancelling
# merge_group runs, and isolates draft vs ready PRs into distinct concurrency groups so an
# out-of-order draft synchronize event can never cancel a ready_for_review run.
fast_conc = fast_wf.get("concurrency") or {}
assert fast_conc.get("cancel-in-progress") == "${{ github.event_name != 'merge_group' }}", (
    f"fast.yml cancel-in-progress mismatch: got {fast_conc.get('cancel-in-progress')!r}"
)
conc_group = str(fast_conc.get("group", ""))
assert "github.event.pull_request.draft == true" in conc_group and "'draft'" in conc_group and "'ready'" in conc_group, (
    f"fast.yml concurrency.group must isolate draft vs ready PR runs: got {conc_group!r}"
)

steps = seg_wf["jobs"]["run"]["steps"]
go_step = next(s for s in steps if s.get("name") == "Set up Go 1.26.12")
go_restore_step = next(s for s in steps if s.get("name") == "Restore main Go build cache")
node_idx, node_step = next((i, s) for i, s in enumerate(steps) if s.get("name") == "Set up Node.js 22")
pnpm_idx, pnpm_step = next((i, s) for i, s in enumerate(steps) if s.get("name") == "Set up pnpm")
store_idx, store_step = next((i, s) for i, s in enumerate(steps) if s.get("name") == "Ensure pnpm store directory exists")
assert pnpm_idx < store_idx < node_idx, (
    f"Ensure pnpm store directory exists must run between Set up pnpm ({pnpm_idx}) and Set up Node.js 22 ({node_idx}), got {store_idx}"
)
assert store_step.get("if") == pnpm_step.get("if"), (
    f"Ensure pnpm store directory exists condition mismatch: got {store_step.get('if')!r}, expected {pnpm_step.get('if')!r}"
)
assert 'mkdir -p "$(pnpm store path --silent)"' in str(store_step.get("run", "")), (
    f"Ensure pnpm store directory exists missing mkdir guard: {store_step.get('run')!r}"
)
assert str(go_step["with"]["cache"]).strip() == "${{ inputs.caller_event_name != 'pull_request' }}"
assert go_restore_step["uses"] == "actions/cache/restore@v4"
assert "inputs.caller_event_name == 'pull_request'" in str(go_restore_step.get("if", ""))
go_restore_prefix = "${{ runner.os }}-${{ runner.arch }}-go-warm-1.26.12-${{ hashFiles('go.sum') }}-"
assert go_restore_prefix in str((go_restore_step.get("with") or {}).get("key", ""))
assert go_restore_prefix in str((go_restore_step.get("with") or {}).get("restore-keys", ""))

def _eval_gh_cond(expr, kinds_csv, segs_csv, kind="", segment=""):
    py = (
        expr.replace("&&", " and ")
        .replace("||", " or ")
        .replace("!(", "not (")
        .replace("inputs.kinds_csv", repr(kinds_csv))
        .replace("inputs.segments_csv", repr(segs_csv))
        .replace("inputs.kind", repr(kind))
        .replace("inputs.segment", repr(segment))
    )
    return eval(py, {"__builtins__": {}, "contains": lambda hay, needle: needle in hay}, {})

pnpm_if_expr = str(pnpm_step.get("if", ""))
node_cache_expr = str(node_step["with"].get("cache", ""))
flutter_step = next(s for s in steps if s.get("name") == "Set up Flutter and Dart SDK")
openapi_step = next(s for s in steps if s.get("name") == "Restore OpenAPI codegen tools cache")
checkout_step = next(s for s in steps if s.get("name") == "Checkout repository")
fetch_depth_expr = str((checkout_step.get("with") or {}).get("fetch-depth", ""))
assert fetch_depth_expr.startswith("${{") and fetch_depth_expr.endswith("}}")
fetch_depth_inner = fetch_depth_expr[3:-2].strip()

assert node_cache_expr.startswith("${{") and node_cache_expr.endswith("}}")
node_cache_inner = node_cache_expr[3:-2].strip()
for lane_desc, kinds_csv, segs_csv, want_pnpm, want_cache, want_flutter, want_openapi, want_depth in (
    ("clients", ",node,flutter,", ",web,extension,flutter,", True, True, True, False, 1),
    ("web", ",node,", ",web,", True, True, False, False, 1),
    ("extension", ",node,", ",extension,", True, True, False, False, 1),
    ("openapi", ",contract,", ",openapi,", True, False, True, True, 0),
    ("go-core", ",go,", ",go-core,", False, False, False, False, 1),
    ("go", ",go,", ",go-core,go-cloud,go-bot,go-box,", False, False, False, False, 1),
    ("infra", ",infra,", ",infra,", False, False, False, False, 1),
    ("go-bot", ",go,", ",go-bot,", False, False, False, False, 1),
    ("flutter", ",flutter,", ",flutter,", False, False, True, False, 1),
    ("spec", ",spec,", ",spec,", False, False, False, False, 0),
):
    got_pnpm = bool(_eval_gh_cond(pnpm_if_expr, kinds_csv, segs_csv))
    got_cache = _eval_gh_cond(node_cache_inner, kinds_csv, segs_csv)
    got_flutter = bool(_eval_gh_cond(str(flutter_step.get("if", "")), kinds_csv, segs_csv))
    got_openapi = bool(_eval_gh_cond(str(openapi_step.get("if", "")), kinds_csv, segs_csv))
    got_depth = int(_eval_gh_cond(fetch_depth_inner, kinds_csv, segs_csv))
    assert got_pnpm is want_pnpm, f"Set up pnpm eval mismatch for {lane_desc}: got {got_pnpm}"
    assert got_cache == ("pnpm" if want_cache else ""), (
        f"setup-node cache eval mismatch for {lane_desc}: got {got_cache!r}"
    )
    assert got_flutter is want_flutter, f"Flutter eval mismatch for {lane_desc}: got {got_flutter}"
    assert got_openapi is want_openapi, f"OpenAPI eval mismatch for {lane_desc}: got {got_openapi}"
    assert got_depth == want_depth, f"fetch-depth mismatch for {lane_desc}: got {got_depth}, want {want_depth}"

segs_cfg = yaml.safe_load(open("scripts/ci/segments.yaml", encoding="utf-8"))["segments"]
go_core_cmds = " ".join((segs_cfg["go-core"]["commands"] or {}).values())
assert "tests/contract" not in go_core_cmds, (
    f"go-core must stay pure Go (no tests/contract redocly dependency): {go_core_cmds}"
)
assert "tests/contract/**" in (segs_cfg["openapi"]["paths"] or []), (
    "openapi segment must own tests/contract/**"
)

job_env = seg_wf["jobs"]["run"].get("env") or {}
assert "BASE_REF" not in job_env and "CI_BASE" not in job_env, (
    f"_segment.yml must not export BASE_REF/CI_BASE at job level (leaks into go-core/infra sub-repo tests): {job_env}"
)
assert "HUGO_CI_BASE_REF" in job_env

install_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Install OpenAPI codegen tools")
install_run = install_step["run"]
for pinned in (
    "oapi-codegen@v2.9.0",
    "oasdiff@v1.43.0",
    "@redocly/cli@2.90.0",
    "openapi-typescript@7.13.0",
    "@openapitools/openapi-generator-cli@2.44.1",
    "version-manager set 7.28.0",
    "--openapitools",
):
    assert pinned in install_run, f"_segment.yml OpenAPI install missing pinned version/shim: {pinned}"

mq = yaml.safe_load(open(mq_path, encoding="utf-8"))
assert mq["merge_queue"]["squash_commit_message"] == "PR_TITLE_AND_BODY"

spec_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Enforce spec-sync gate (bootstrap until CON-SPEC-SYNC)")
assert "commits/{sha}/pulls" in spec_step["run"], "spec-sync must query associated PR bodies on push"
assert "pulls/{pr_num}" in spec_step["run"], "spec-sync must query PR numbers on merge_group"

cache_on = cache_warm_wf.get("on") if "on" in cache_warm_wf else cache_warm_wf.get(True)
assert "push" in cache_on and "schedule" in cache_on and "workflow_dispatch" in cache_on
push_cfg = cache_on["push"] or {}
assert push_cfg.get("branches") == ["main"]
assert push_cfg.get("paths") == ["go.mod", "go.sum", ".github/workflows/cache-warm.yml"]
warm_job = cache_warm_wf["jobs"]["warm-go-cache"]
warm_steps = warm_job["steps"]
assert warm_job["runs-on"] == "ubuntu-latest"
warm_restore = next(s for s in warm_steps if s.get("uses") == "actions/cache/restore@v4")
warm_save = next(s for s in warm_steps if s.get("uses") == "actions/cache/save@v4")
assert warm_save.get("if") == "success()", f"cache-warm save must use if: success(), got {warm_save.get('if')!r}"
warm_save_key = str((warm_save.get("with") or {}).get("key", ""))
assert warm_save_key.startswith(go_restore_prefix), f"cache-warm save key must share prefix with _segment.yml: {warm_save_key!r}"
assert "${{ github.sha }}" in warm_save_key and "${{ github.run_id }}" in warm_save_key, (
    f"cache-warm save key must be unique per run to avoid immutable key collisions: {warm_save_key!r}"
)
assert go_restore_prefix in str((warm_restore.get("with") or {}).get("restore-keys", ""))
warm_run = "\n".join(str(s.get("run", "")) for s in warm_steps)
for token in ("go mod download", "go build ./...", "go test -run '^$' ./..."):
    assert token in warm_run, f"cache-warm missing {token}"

# Exercise BOTH the real Go `go test -json` JUnit writer AND `merge_phase_junit` with ANSI + NUL/BEL control bytes.
run_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Run segment checks and emit JUnit XML")
m_go = re.search(r'"\$go_json_log" "\$JUNIT_FILE" <<\x27PYEOF\x27\n(.*?)\nPYEOF', run_step["run"], re.DOTALL)
assert m_go, "go test -json JUnit converter block not found in _segment.yml"
go_junit_py = os.path.join(tmp_dir, "go_junit.py")
open(go_junit_py, "w", encoding="utf-8").write(m_go.group(1) + "\n")

m = re.search(r"merge_phase_junit\(\).*?<<'PYEOF'\n(.*?)\nPYEOF", run_step["run"], re.DOTALL)
assert m, "merge_phase_junit Python block not found in _segment.yml"
merger_py = os.path.join(tmp_dir, "merge_junit.py")
open(merger_py, "w", encoding="utf-8").write(m.group(1) + "\n")

import json as _json
go_jsonl = os.path.join(tmp_dir, "go-core.jsonl")
with open(go_jsonl, "w", encoding="utf-8") as fh:
    fh.write(_json.dumps({"Action": "pass", "Package": "pkg/a", "Test": "TestPass", "Elapsed": 0.5}) + "\n")
    fh.write(_json.dumps({"Action": "output", "Package": "pkg/a", "Test": "TestFailCtrl", "Output": "\x1b[31mFAIL\x1b[0m: bad\x00byte\x07here\n"}) + "\n")
    fh.write(_json.dumps({"Action": "fail", "Package": "pkg/a", "Test": "TestFailCtrl", "Elapsed": 1.0}) + "\n")

junit_xml = os.path.join(tmp_dir, "go-core-shard-1.xml")
subprocess.run([sys.executable, go_junit_py, "go-core", "1", go_jsonl, junit_xml], check=True, stdout=subprocess.DEVNULL)
# Confirm Go JUnit XML parses cleanly with ET.parse after control-byte sanitization.
go_root = ET.parse(junit_xml).getroot()
assert go_root.get("tests") == "2" and go_root.get("failures") == "1"

fail_log = os.path.join(tmp_dir, "contract.log")
open(fail_log, "w", encoding="utf-8").write("\x1b[31mcontract check failed\x1b[0m: \x00openapi\x07 breaking change\n")
phases_tsv = os.path.join(tmp_dir, "phases.tsv")
open(phases_tsv, "w", encoding="utf-8").write(
    f"lint\t0\t2\t{fail_log}\ncontract\t1\t3\t{fail_log}\n"
)
subprocess.run([sys.executable, merger_py, "go-core", "1", junit_xml, phases_tsv], check=True)
merged = ET.parse(junit_xml).getroot()
assert merged.tag == "testsuites"
assert merged.get("tests") == "4", f"expected merged tests=4, got {merged.get('tests')}"
assert merged.get("failures") == "2", f"expected merged failures=2, got {merged.get('failures')}"
fail_nodes = merged.findall(".//failure")
assert len(fail_nodes) == 2
assert any("badbytehere" in (n.text or "") for n in fail_nodes), "Go failure text not sanitized/preserved"
assert any("contract check failed: openapi breaking change" in (n.text or "") for n in fail_nodes), "contract failure text not sanitized/preserved"

fast_doc = open(doc_path, encoding="utf-8").read()
for token in ("fast.yml", "_segment.yml", "cache-warm.yml", "shard.sh", "shard.sh infra", "ubuntu-slim", "CR-001", "CR-004", "CR-013", "HUGO_SKIP_CI=1", "fast-required", "merge-queue.yml", "PR_TITLE_AND_BODY"):
    assert token in fast_doc, f"docs/ci/FAST-PATH.md missing reference to {token}"
PYEOF

  # 7. Verify scoped `-race` partitioning via scripts/ci/go-race-split.py on real repo packages.
  local race_pkgs_in="${tmp_dir}/race_in.pkgs"
  local race_out="${tmp_dir}/race.pkgs"
  local std_out="${tmp_dir}/std.pkgs"
  (cd "$REPO_ROOT" && go list ./internal/buildinfo/... ./cmd/hugo-healthshim/... ./pkg/ports/...) > "$race_pkgs_in"

  # On pull_request touching internal/buildinfo: buildinfo + reverse-dependent cmd/hugo-healthshim are selected,
  # and untouched pkg/ports is skipped entirely.
  (cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
    --event-name pull_request \
    --changed-dirs-json '["internal/buildinfo"]' \
    --shard-pkgs-file "$race_pkgs_in" \
    --race-out "$race_out" \
    --std-out "$std_out")
  assert_contains "internal/buildinfo" "$(cat "$race_out")" "AC4 pull_request changed pkg gets -race"
  assert_contains "cmd/hugo-healthshim" "$(cat "$race_out")" "AC4 pull_request reverse-dependent gets -race"
  assert_eq "" "$(cat "$std_out")" "AC4 pull_request skips untouched packages instead of running standard go test"

  # On merge_group, workflow_dispatch, and slow-full: ALL shard packages run with -race.
  for full_ev in merge_group workflow_dispatch slow-full; do
    (cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
      --event-name "$full_ev" \
      --changed-dirs-json '["internal/buildinfo"]' \
      --shard-pkgs-file "$race_pkgs_in" \
      --race-out "$race_out" \
      --std-out "$std_out")
    assert_eq "$(cat "$race_pkgs_in")" "$(cat "$race_out")" "AC4 ${full_ev} runs full -race on all shard packages"
    assert_eq "" "$(cat "$std_out")" "AC4 ${full_ev} leaves zero packages out of -race"
  done

  # `--print-changed-dirs` resolves package-local asset/testdata changes and fails safe to full
  # on all_triggers, go-bot asset dirs, deleted .go files, and shared inputs.
  local changed_dirs_json
  changed_dirs_json="$(cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
    --event-name pull_request \
    --changed-files-json '["internal/buildinfo/testdata/sample.txt"]' \
    --print-changed-dirs)"
  assert_eq '["internal/buildinfo"]' "$changed_dirs_json" "AC4 package-local testdata change maps back to package dir"

  changed_dirs_json="$(cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
    --event-name pull_request \
    --changed-files-json '["internal/buildinfo/testdata/fixture.go"]' \
    --print-changed-dirs)"
  assert_eq '["*"]' "$changed_dirs_json" "AC4 deleted/missing .go path falls back to full Go execution"

  for full_path in \
    "Makefile" \
    "make/ci/ci.mk" \
    "scripts/ci/go-segment.sh" \
    "examples/skills/demo/manifest.yaml" \
    "plugins/demo/plugin.yaml" \
    "seed/manifests/001-accounts.yaml" \
    "internal/buildinfo/deleted_nonexistent.go"; do
    changed_dirs_json="$(cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
      --event-name pull_request \
      --changed-files-json "[\"${full_path}\"]" \
      --print-changed-dirs)"
    assert_eq '["*"]' "$changed_dirs_json" "AC4 ${full_path} falls back to full Go execution"
  done

  # Verify fail-safe partition_packages behavior: empty changed_dirs, missing dir, non-Go dir,
  # and go list failures fall back safely to ALL shard_pkgs (never fail open with []).
  for bad_dirs in '[]' '["internal/does-not-exist"]' '["docs/spec"]'; do
    (cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
      --event-name pull_request \
      --changed-dirs-json "$bad_dirs" \
      --shard-pkgs-file "$race_pkgs_in" \
      --race-out "$race_out" \
      --std-out "$std_out" 2>/dev/null)
    assert_eq "$(cat "$race_pkgs_in")" "$(cat "$race_out")" "AC4 fail-safe fallback to full shard on ${bad_dirs}"
    assert_eq "" "$(cat "$std_out")" "AC4 fail-safe fallback keeps std empty on ${bad_dirs}"
  done

  # Positively resolved package in another unrelated segment legitimately yields 0 packages for this shard.
  (cd "$REPO_ROOT" && python3 scripts/ci/go-race-split.py \
    --event-name pull_request \
    --changed-dirs-json '["cmd/hugo-healthshim"]' \
    --shard-pkgs-file <(cd "$REPO_ROOT" && go list ./pkg/ports/...) \
    --race-out "$race_out" \
    --std-out "$std_out")
  assert_eq "" "$(cat "$race_out")" "AC4 positively resolved unrelated package skips untouched shard"

  # Build-constrained dir alongside a real Go package must not poison resolution,
  # while a build-constrained-only change or testdata/.go file inside a real package behaves safely.
  local bt_repo="${tmp_dir}/bt_go_repo"
  mkdir -p "${bt_repo}/pkg/a/testdata" "${bt_repo}/pkg/b" "${bt_repo}/pkg/winonly"
  printf 'module example.com/bt\n\ngo 1.26.12\n' > "${bt_repo}/go.mod"
  printf 'package a\nfunc A() int { return 1 }\n' > "${bt_repo}/pkg/a/a.go"
  printf 'package testdata\n' > "${bt_repo}/pkg/a/testdata/fix.go"
  printf 'package b\nfunc B() int { return 2 }\n' > "${bt_repo}/pkg/b/b.go"
  printf '//go:build windows\n\npackage winonly\nfunc W() int { return 3 }\n' > "${bt_repo}/pkg/winonly/w.go"
  (cd "$bt_repo" && go list ./pkg/a ./pkg/b) > "${bt_repo}/shard.pkgs"

  changed_dirs_json="$(cd "$bt_repo" && python3 "${REPO_ROOT}/scripts/ci/go-race-split.py" \
    --event-name pull_request \
    --changed-files-json '["pkg/a/testdata/fix.go"]' \
    --print-changed-dirs)"
  assert_eq '["pkg/a"]' "$changed_dirs_json" "AC4 existing .go inside testdata maps to enclosing Go package, not testdata"

  (cd "$bt_repo" && python3 "${REPO_ROOT}/scripts/ci/go-race-split.py" \
    --event-name pull_request \
    --changed-dirs-json '["pkg/a","pkg/winonly"]' \
    --shard-pkgs-file "${bt_repo}/shard.pkgs" \
    --race-out "$race_out" \
    --std-out "$std_out" 2>/dev/null)
  assert_eq "example.com/bt/pkg/a" "$(cat "$race_out")" "AC4 build-constrained dir does not poison sibling Go package resolution"

  (cd "$bt_repo" && python3 "${REPO_ROOT}/scripts/ci/go-race-split.py" \
    --event-name pull_request \
    --changed-dirs-json '["pkg/winonly"]' \
    --shard-pkgs-file "${bt_repo}/shard.pkgs" \
    --race-out "$race_out" \
    --std-out "$std_out" 2>/dev/null)
  assert_eq "$(cat "${bt_repo}/shard.pkgs")" "$(cat "$race_out")" "AC4 build-constrained-only dir falls back safely to full shard"
}

run_test test_AC1_mcp_only_pr_schedules_go_bot_and_spec_only
run_test test_AC2_code_change_without_spec_or_trailer_fails_with_doc_hint
run_test test_AC3_hugo_skip_ci_posts_local_ci_skipped_notice
run_test test_AC4_shard_sh_partitioning_determinism_and_workflow_lint

printf '\nResults: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
