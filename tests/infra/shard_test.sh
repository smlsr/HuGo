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
  chmod +x "$dir/scripts/ci/affected.sh"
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
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$segs_json" "$out_file" >/dev/null
  )

  python3 - "$out_file" "$FAST_YML" "$SEGMENT_YML" "$MERGE_QUEUE_YML" <<'PYEOF'
import json, sys, yaml

out_path, fast_path, seg_path, mq_path = sys.argv[1:5]
kv = {}
for line in open(out_path, encoding="utf-8"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        kv[k] = v

segments = json.loads(kv["segments"])
assert segments == ["go-bot", "spec"], f"expected ['go-bot', 'spec'], got {segments}"

matrix = json.loads(kv["matrix"])
seg_counts = {}
for entry in matrix:
    seg_counts[entry["segment"]] = seg_counts.get(entry["segment"], 0) + 1
assert seg_counts == {"go-bot": 8, "spec": 1}, f"unexpected shard counts: {seg_counts}"
assert sorted(e["shard"] for e in matrix if e["segment"] == "go-bot") == list(range(1, 9))
assert all(e["total_shards"] == 8 and e["kind"] == "go" for e in matrix if e["segment"] == "go-bot")
assert all(e["total_shards"] == 1 and e["kind"] == "spec" for e in matrix if e["segment"] == "spec")
assert kv["has_segments"] == "true"

fast = yaml.safe_load(open(fast_path, encoding="utf-8"))
jobs = fast["jobs"]
assert "version" in jobs and "plan" in jobs and "segment" in jobs and "fast-required" in jobs
assert "version" in jobs["plan"]["needs"]
assert "version" in jobs["segment"]["needs"] and "plan" in jobs["segment"]["needs"]
assert jobs["segment"]["uses"] == "./.github/workflows/_segment.yml"
assert jobs["fast-required"]["name"] == "fast-required"
assert jobs["fast-required"]["if"] == "always()"
assert set(jobs["fast-required"]["needs"]) == {"version", "plan", "segment", "skip-ci-notice"}

for jname, jdef in jobs.items():
    if "timeout-minutes" in jdef:
        assert int(jdef["timeout-minutes"]) < 10, f"fast.yml job {jname} timeout >= 10m"

seg_wf = yaml.safe_load(open(seg_path, encoding="utf-8"))
seg_timeout = str(seg_wf["jobs"]["run"]["timeout-minutes"]).strip()
assert seg_timeout.startswith("${{") and seg_timeout.endswith("}}"), f"unexpected _segment.yml timeout-minutes: {seg_timeout!r}"
inner = seg_timeout[3:-2].strip()
def _eval_timeout(kind_val):
    py_expr = inner.replace("&&", " and ").replace("||", " or ").replace("inputs.kind", repr(kind_val))
    return int(eval(py_expr, {"__builtins__": {}}, {}))
for k in ("go", "node", "flutter", "contract", "spec"):
    t_val = _eval_timeout(k)
    assert t_val < 10, f"_segment.yml timeout for kind={k} must be < 10m, got {t_val}"
infra_t = _eval_timeout("infra")
assert 10 <= infra_t <= 15, f"_segment.yml timeout for kind=infra expected 10..15m headroom (CR-001), got {infra_t}"

mq = yaml.safe_load(open(mq_path, encoding="utf-8"))
assert mq["merge_queue"]["max_entries_to_build"] == 10
assert mq["merge_queue"]["max_entries_to_merge"] == 10
assert mq["required_status_checks"]["contexts"] == ["fast-required"]
PYEOF

  # Also verify an infra-only PR expands infra into 4 shards and spec into 1 shard (CR-001).
  local infra_segs_json infra_out_file="${repo}/github_output_infra.txt"
  infra_segs_json="$(cd "$repo" && bash scripts/ci/affected.sh --json --files scripts/ci/infra-segment.sh)"
  (
    cd "$repo"
    HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$py_script" "origin/main" "$infra_segs_json" "$infra_out_file" >/dev/null
  )
  python3 - "$infra_out_file" <<'PYEOF'
import json, sys
kv = {}
for line in open(sys.argv[1], encoding="utf-8"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        kv[k] = v
assert json.loads(kv["segments"]) == ["infra", "spec"]
matrix = json.loads(kv["matrix"])
counts = {}
for entry in matrix:
    counts[entry["segment"]] = counts.get(entry["segment"], 0) + 1
assert counts == {"infra": 4, "spec": 1}, f"expected infra=4, spec=1 shards, got {counts}"
assert sorted(e["shard"] for e in matrix if e["segment"] == "infra") == [1, 2, 3, 4]
assert all(e["total_shards"] == 4 and e["kind"] == "infra" for e in matrix if e["segment"] == "infra")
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

  # 6. Verify skip-ci-notice job structure in fast.yml.
  python3 - "$FAST_YML" <<'PYEOF'
import sys, yaml

fast = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
job = fast["jobs"]["skip-ci-notice"]
assert job["if"] == "needs.plan.outputs.local_ci_skipped == 'true'"
assert job["permissions"]["pull-requests"] == "write"
runs = "\n".join(str(s.get("run", "")) + "\n" + str((s.get("with") or {}).get("script", "")) for s in job["steps"])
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
    printf 'github.com/ttec-digital-humanify/hugo/internal/pkg%s\n' "$i"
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
  printf 'github.com/ttec-digital-humanify/hugo/internal/pkg41\n' >> "${tmp_dir}/pkgs41.txt"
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
  python3 - "$FAST_YML" "$SEGMENT_YML" "$MERGE_QUEUE_YML" "$FAST_PATH_DOC" "$tmp_dir" <<'PYEOF'
import os, re, subprocess, sys, xml.etree.ElementTree as ET, yaml

fast_path, seg_path, mq_path, doc_path, tmp_dir = sys.argv[1:6]
for p in (fast_path, seg_path, mq_path):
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
assert (fast_wf.get("permissions") or {}).get("pull-requests") == "read", "fast.yml must grant pull-requests: read"
assert (seg_wf.get("permissions") or {}).get("pull-requests") == "read", "_segment.yml must grant pull-requests: read"

# CR-004: fast.yml cancels superseded PR and main push runs while never cancelling merge_group runs.
fast_conc = fast_wf.get("concurrency") or {}
assert fast_conc.get("cancel-in-progress") == "${{ github.event_name != 'merge_group' }}", (
    f"fast.yml cancel-in-progress mismatch: got {fast_conc.get('cancel-in-progress')!r}"
)

node_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Set up Node.js 22")
pnpm_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Set up pnpm")
flutter_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Set up Flutter and Dart SDK")
openapi_cache_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Restore OpenAPI codegen tools cache")
openapi_install_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Install OpenAPI codegen tools")
openapi_path_step = next(s for s in seg_wf["jobs"]["run"]["steps"] if s.get("name") == "Add OpenAPI tools to PATH")

expected_pnpm_cond = "inputs.kind == 'node' || inputs.kind == 'contract' || (inputs.segment == 'go-core' && inputs.shard == 1)"
expected_node_cache = "${{ (" + expected_pnpm_cond + ") && 'pnpm' || '' }}"
assert pnpm_step.get("if") == expected_pnpm_cond, (
    f"Set up pnpm condition mismatch: got {pnpm_step.get('if')!r}, expected {expected_pnpm_cond!r}"
)
assert node_step["with"].get("cache") == expected_node_cache, (
    f"setup-node cache mismatch: got {node_step['with'].get('cache')!r}, expected {expected_node_cache!r}"
)
def _eval_gh_cond(expr, kind, segment, shard=1, cache_hit="false"):
    py = (
        expr.replace("&&", " and ")
        .replace("||", " or ")
        .replace("inputs.kind", repr(kind))
        .replace("inputs.segment", repr(segment))
        .replace("inputs.shard", str(shard))
        .replace("steps.openapi-cache.outputs.cache-hit", repr(cache_hit))
    )
    return eval(py, {"__builtins__": {}}, {})

pnpm_if_expr = str(pnpm_step.get("if", ""))
node_if_expr = str(node_step.get("if", ""))
node_cache_expr = str(node_step["with"].get("cache", ""))
flutter_if_expr = str(flutter_step.get("if", ""))
openapi_cache_if_expr = str(openapi_cache_step.get("if", ""))
openapi_install_if_expr = str(openapi_install_step.get("if", ""))
openapi_path_if_expr = str(openapi_path_step.get("if", ""))
assert node_cache_expr.startswith("${{") and node_cache_expr.endswith("}}")
node_cache_inner = node_cache_expr[3:-2].strip()
for seg_name, seg_kind, shard_num, want_pnpm, want_node, want_flutter, want_openapi in (
    ("web", "node", 1, True, True, False, False),
    ("extension", "node", 1, True, True, False, False),
    ("openapi", "contract", 1, True, True, True, True),
    ("go-core", "go", 1, True, True, True, True),
    ("go-core", "go", 2, False, False, False, False),
    ("go-core", "go", 8, False, False, False, False),
    ("infra", "infra", 1, False, True, False, False),
    ("go-bot", "go", 1, False, False, False, False),
    ("flutter", "flutter", 1, False, False, True, False),
    ("spec", "spec", 1, False, False, False, False),
):
    got_pnpm = bool(_eval_gh_cond(pnpm_if_expr, seg_kind, seg_name, shard_num))
    got_node = bool(_eval_gh_cond(node_if_expr, seg_kind, seg_name, shard_num))
    got_cache = _eval_gh_cond(node_cache_inner, seg_kind, seg_name, shard_num)
    got_flutter = bool(_eval_gh_cond(flutter_if_expr, seg_kind, seg_name, shard_num))
    got_oapi_cache = bool(_eval_gh_cond(openapi_cache_if_expr, seg_kind, seg_name, shard_num))
    got_oapi_install = bool(_eval_gh_cond(openapi_install_if_expr, seg_kind, seg_name, shard_num, cache_hit="false"))
    got_oapi_path = bool(_eval_gh_cond(openapi_path_if_expr, seg_kind, seg_name, shard_num))
    assert got_pnpm is want_pnpm, f"Set up pnpm eval mismatch for {seg_name} shard={shard_num} ({seg_kind}): got {got_pnpm}"
    assert got_node is want_node, f"Set up Node.js eval mismatch for {seg_name} shard={shard_num} ({seg_kind}): got {got_node}"
    assert got_cache == ("pnpm" if want_pnpm else ""), (
        f"setup-node cache eval mismatch for {seg_name} shard={shard_num} ({seg_kind}): got {got_cache!r}"
    )
    assert got_flutter is want_flutter, f"Set up Flutter eval mismatch for {seg_name} shard={shard_num} ({seg_kind}): got {got_flutter}"
    assert got_oapi_cache is want_openapi, f"OpenAPI cache eval mismatch for {seg_name} shard={shard_num}: got {got_oapi_cache}"
    assert got_oapi_install is want_openapi, f"OpenAPI install eval mismatch for {seg_name} shard={shard_num}: got {got_oapi_install}"
    assert got_oapi_path is want_openapi, f"OpenAPI PATH eval mismatch for {seg_name} shard={shard_num}: got {got_oapi_path}"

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
for token in ("fast.yml", "_segment.yml", "shard.sh", "shard.sh infra", "timeout-minutes: 15", "CR-001", "CR-004", "HUGO_SKIP_CI=1", "fast-required", "merge-queue.yml", "PR_TITLE_AND_BODY"):
    assert token in fast_doc, f"docs/ci/FAST-PATH.md missing reference to {token}"
PYEOF
}

run_test test_AC1_mcp_only_pr_schedules_go_bot_and_spec_only
run_test test_AC2_code_change_without_spec_or_trailer_fails_with_doc_hint
run_test test_AC3_hugo_skip_ci_posts_local_ci_skipped_notice
run_test test_AC4_shard_sh_partitioning_determinism_and_workflow_lint

printf '\nResults: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
