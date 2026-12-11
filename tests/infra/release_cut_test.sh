#!/usr/bin/env bash
# Verification suite for INF-RELEASE (releases/R0..R5.yaml, scripts/release/cut.sh,
# scripts/release/notes.sh, make/release/release.mk).
# Named tests map 1:1 to acceptance criteria AC1, AC2, AC3.
set -euo pipefail
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CUT_SCRIPT="${ROOT}/scripts/release/cut.sh"
NOTES_SCRIPT="${ROOT}/scripts/release/notes.sh"
RELEASE_MK="${ROOT}/make/release/release.mk"
PACK_JSON="${ROOT}/HUGO/tickets/HUGO_TICKETS.json"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-release-cut-test.XXXXXX")"
trap 'rm -rf "$TMP_ROOT"' EXIT

PASS=0
FAIL=0
CURRENT_TEST=""

fail() {
  printf 'FAIL %s: %s\n' "$CURRENT_TEST" "$*" >&2
  exit 1
}

file_sha256() {
  python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$1"
}

assert_eq() {
  local got="$1" want="$2" msg="${3:-}"
  if [ "$got" != "$want" ]; then
    local q_got q_want
    printf -v q_got '%q' "$got"
    printf -v q_want '%q' "$want"
    fail "${msg:+$msg: }got=${q_got} want=${q_want}"
  fi
}

assert_contains() {
  local hay="$1" needle="$2" msg="${3:-}"
  if [[ "$hay" != *"$needle"* ]]; then
    fail "${msg:+$msg: }expected output to contain: $needle"
  fi
}

assert_not_contains() {
  local hay="$1" needle="$2" msg="${3:-}"
  if [[ "$hay" == *"$needle"* ]]; then
    fail "${msg:+$msg: }expected output NOT to contain: $needle"
  fi
}

run_clean_env() {
  env -u VERSION -u BASE_VERSION -u BUILD_NUMBER -u COMMIT_HASH -u RELEASE_SHA \
      -u BUILD_DATE -u BUILDINFO_ROOT -u GITHUB_RUN_NUMBER -u GITHUB_SHA \
      -u R -u RELEASE_REPO -u RELEASE_MANIFESTS_DIR -u RELEASE_REF \
      -u RELEASE_PACK_JSON -u DRY_RUN -u AUDIENCE -u VISIBILITY -u OUT \
      -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_OBJECT_DIRECTORY \
      -u GIT_ALTERNATE_OBJECT_DIRECTORIES -u GIT_COMMON_DIR \
      -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
      "$@"
}

# Create a self-contained synthetic git repo copying the real release manifests,
# scripts, VERSION, and Makefile spine so `make -C <repo> release-cut R=...` runs
# completely isolated without touching the workspace repo.
init_synthetic_repo() {
  local dir="$1"
  mkdir -p "$dir/scripts/release" "$dir/make/release" "$dir/releases" "$dir/gates"
  cp "${ROOT}/VERSION" "$dir/VERSION"
  cp "${ROOT}/Makefile" "$dir/Makefile"
  cp "${ROOT}/scripts/buildinfo.sh" "$dir/scripts/buildinfo.sh"
  cp "$CUT_SCRIPT" "$dir/scripts/release/cut.sh"
  cp "$NOTES_SCRIPT" "$dir/scripts/release/notes.sh"
  cp "$RELEASE_MK" "$dir/make/release/release.mk"
  cp "${ROOT}"/releases/R*.yaml "$dir/releases/"
  chmod +x "$dir/scripts/buildinfo.sh" "$dir/scripts/release/cut.sh" "$dir/scripts/release/notes.sh"

  git -C "$dir" init -q -b main
  git -C "$dir" config user.name "Test Runner"
  git -C "$dir" config user.email "test@hugo.local"
  git -C "$dir" config commit.gpgsign false
  git -C "$dir" config tag.gpgsign false
  git -C "$dir" config core.fsmonitor false
  git -C "$dir" add VERSION Makefile scripts make releases
  git -C "$dir" commit -q -m "Initial scaffold"
}

# Commit one synthetic commit per ticket id with a `Ticket: <ID>` trailer,
# writing a JSON map of {ticket_id: commit_sha} to $map_file.
commit_tickets() {
  local dir="$1" map_file="$2" skip_id="${3:-}"
  shift 3
  python3 - "$dir" "$map_file" "$skip_id" "$@" <<'PY'
import json
import os
import subprocess
import sys

repo, map_file, skip_id = sys.argv[1:4]
tids = sys.argv[4:]
mapping = {}

for idx, tid in enumerate(tids, start=1):
    if skip_id and tid == skip_id:
        continue
    marker = os.path.join(repo, ".merged_tickets.log")
    with open(marker, "a", encoding="utf-8") as f:
        f.write(f"{idx}:{tid}\n")
    subprocess.check_call(["git", "-C", repo, "add", ".merged_tickets.log"], stdout=subprocess.DEVNULL)
    msg = f"[{tid}] Implement {tid}\n\nSynthetic merge commit for release cut test.\n\nTicket: {tid}\n"
    subprocess.check_call(["git", "-C", repo, "commit", "-q", "-m", msg])
    sha = subprocess.check_output(["git", "-C", repo, "rev-parse", "HEAD"], text=True).strip()
    mapping[tid] = sha

with open(map_file, "w", encoding="utf-8") as f:
    json.dump(mapping, f, indent=2)
PY
}

list_manifest_ticket_ids() {
  local manifest="$1"
  python3 - "$manifest" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
for item in doc["tickets"]:
    print(item["id"])
PY
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

# AC-1: Given all R1 tickets are merged, when `make release-cut R=R1` runs, then
# tag `v<version>` exists and `releases/R1.lock.json` lists every R1 ticket with
# its merge commit.
test_AC1_release_cut_tags_and_writes_lockfile_when_all_R1_tickets_merged() {
  local repo="${TMP_ROOT}/ac1-repo"
  local map_file="${TMP_ROOT}/ac1-commits.json"
  init_synthetic_repo "$repo"

  mapfile -t r1_ids < <(list_manifest_ticket_ids "${ROOT}/releases/R1.yaml")
  assert_eq "${#r1_ids[@]}" "93" "R1 manifest ticket count"

  commit_tickets "$repo" "$map_file" "" "${r1_ids[@]}"

  cat >"${repo}/gates/G-SEED.json" <<'EOF'
{"gate": "G-SEED", "status": "pass", "ok": true}
EOF
  cat >"${repo}/gates/G-API.json" <<'EOF'
{"gate": "G-API", "status": "pass", "ok": true}
EOF

  local head_sha want_ver want_tag build_date="2026-12-11T06:00:00Z"
  head_sha="$(git -C "$repo" rev-parse HEAD)"
  want_ver="$(run_clean_env BUILDINFO_ROOT="$repo" BUILD_DATE="$build_date" bash "$repo/scripts/buildinfo.sh" --version)"
  want_tag="v${want_ver}"

  # Verify strict 5-part version format (never .dev, never hard-coded).
  if [[ ! "$want_ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    fail "expected strict 5-part version, got '$want_ver'"
  fi

  local out
  out="$(run_clean_env BUILD_DATE="$build_date" make -C "$repo" --no-print-directory release-cut R=R1)"
  assert_contains "$out" "cut release R1" "release-cut confirmation output"
  assert_contains "$out" "tag=${want_tag}" "release-cut tag output"

  # Verify annotated tag v<version> exists and resolves to HEAD.
  local tag_commit tag_type
  tag_commit="$(git -C "$repo" rev-parse --verify "${want_tag}^{commit}")"
  tag_type="$(git -C "$repo" cat-file -t "$want_tag")"
  assert_eq "$tag_commit" "$head_sha" "git tag ${want_tag} target commit"
  assert_eq "$tag_type" "tag" "git tag ${want_tag} should be annotated"

  # Verify releases/R1.lock.json contents against every R1 ticket's exact merge commit.
  local lock_file="${repo}/releases/R1.lock.json"
  [ -f "$lock_file" ] || fail "expected lockfile at $lock_file"

  python3 - "$lock_file" "$map_file" "$want_ver" "$want_tag" "$head_sha" "$build_date" <<'PY'
import json, sys

lock_path, map_path, want_ver, want_tag, head_sha, build_date = sys.argv[1:7]
lock = json.load(open(lock_path, encoding="utf-8"))
expected = json.load(open(map_path, encoding="utf-8"))

assert lock["release"] == "R1", f"release={lock['release']!r}"
assert lock["version"] == want_ver, f"version={lock['version']!r} want={want_ver!r}"
assert lock["tag"] == want_tag, f"tag={lock['tag']!r} want={want_tag!r}"
assert lock["commit"] == head_sha, f"commit={lock['commit']!r} want={head_sha!r}"
assert lock["cutAt"] == build_date, f"cutAt={lock['cutAt']!r} want={build_date!r}"

gates = {g["id"]: g for g in lock.get("gates", [])}
assert set(gates.keys()) == {"G-SEED", "G-API"}, f"gates={gates!r}"
for gid, g in gates.items():
    assert g["status"] == "pass", f"gate {gid} status={g['status']!r}"

tickets = lock.get("tickets", [])
assert len(tickets) == 93, f"expected 93 tickets, got {len(tickets)}"
got_map = {}
for t in tickets:
    tid = t["id"]
    assert tid not in got_map, f"duplicate ticket {tid}"
    assert t["commit"] == expected[tid], f"{tid}: commit {t['commit']} != {expected[tid]}"
    assert t.get("summary"), f"{tid}: missing summary"
    got_map[tid] = t["commit"]

assert set(got_map.keys()) == set(expected.keys()), "ticket set mismatch"
PY

  # Re-running release-cut on the exact same commit is idempotent.
  run_clean_env BUILD_DATE="$build_date" make -C "$repo" --no-print-directory release-cut R=R1 >/dev/null

  # Refuses to move an existing v<version> tag to a different commit.
  local prev_commit
  prev_commit="$(git -C "$repo" rev-parse HEAD~1)"
  git -C "$repo" tag -f "$want_tag" "$prev_commit" >/dev/null
  local rc=0 move_err=""
  set +e
  move_err="$(run_clean_env BUILD_DATE="$build_date" make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected release-cut to refuse moving existing tag ${want_tag}"
  fi
  assert_contains "$move_err" "refusing to move" "existing tag mismatch refusal"
  assert_eq "$(git -C "$repo" rev-parse "${want_tag}^{commit}")" "$prev_commit" "existing tag must stay unmoved"

  # Refuses when a pre-existing lightweight tag occupies v<version> at HEAD.
  git -C "$repo" tag -f "$want_tag" "$head_sha" >/dev/null
  assert_eq "$(git -C "$repo" cat-file -t "refs/tags/${want_tag}")" "commit" "precondition: lightweight tag"
  local lw_rc=0 lw_err=""
  set +e
  lw_err="$(run_clean_env BUILD_DATE="$build_date" make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  lw_rc=$?
  set -e
  if [ "$lw_rc" -eq 0 ]; then
    fail "expected release-cut to reject pre-existing lightweight tag ${want_tag}"
  fi
  assert_contains "$lw_err" "annotated tag" "lightweight tag rejection message"

  # Restore annotated tag and verify release-notes picks up the cut lockfile version and commit.
  git -C "$repo" tag -f -a "$want_tag" -m "Release R1 (${want_ver})" "$head_sha" >/dev/null
  local notes
  notes="$(run_clean_env make -C "$repo" --no-print-directory release-notes R=R1 RELEASE_PACK_JSON="$PACK_JSON")"
  assert_contains "$notes" "\`${want_ver}\` (\`cut\`, commit \`${head_sha:0:9}\`)" "notes header reflects cut lockfile"
  assert_contains "$notes" "**DB-CORE**" "notes includes R1 ticket DB-CORE"

  # Verify gate-free release (R4 has gates: []) cuts cleanly under inherited CI
  # env vars (stale GITHUB_SHA / GITHUB_RUN_NUMBER) and inherited GIT_DIR,
  # and stays byte-for-byte idempotent on re-run without BUILD_DATE.
  local r4_repo="${TMP_ROOT}/ac1-r4"
  local r4_map="${TMP_ROOT}/ac1-r4-commits.json"
  init_synthetic_repo "$r4_repo"
  mapfile -t r4_ids < <(list_manifest_ticket_ids "${ROOT}/releases/R4.yaml")
  assert_eq "${#r4_ids[@]}" "64" "R4 manifest ticket count"
  commit_tickets "$r4_repo" "$r4_map" "" "${r4_ids[@]}"

  local r4_head r4_want_ver
  r4_head="$(git -C "$r4_repo" rev-parse HEAD)"
  r4_want_ver="$(run_clean_env BUILDINFO_ROOT="$r4_repo" bash "$r4_repo/scripts/buildinfo.sh" --version)"

  # Cutting --ref HEAD with mismatched GITHUB_SHA and GITHUB_RUN_NUMBER must stamp HEAD, not deadbeef/999.
  run_clean_env \
    GITHUB_SHA="deadbeef0123456789abcdef0123456789abcdef" \
    GITHUB_RUN_NUMBER="999" \
    make -C "$r4_repo" --no-print-directory release-cut R=R4 RELEASE_REF=HEAD >/dev/null

  python3 - "${r4_repo}/releases/R4.lock.json" "$r4_want_ver" "$r4_head" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
assert d["release"] == "R4" and d["gates"] == [] and len(d["tickets"]) == 64
assert d["version"] == sys.argv[2], f"version={d['version']!r} want={sys.argv[2]!r}"
assert d["commit"] == sys.argv[3], f"commit={d['commit']!r} want={sys.argv[3]!r}"
PY

  # Re-running release-cut 1s later with BUILD_DATE unset leaves R4.lock.json byte-for-byte unchanged
  # and ignores inherited GIT_DIR / GIT_WORK_TREE.
  local r4_lock="${r4_repo}/releases/R4.lock.json"
  local hash_before hash_after cutat_before cutat_after
  hash_before="$(file_sha256 "$r4_lock")"
  cutat_before="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["cutAt"])' "$r4_lock")"
  sleep 1
  run_clean_env GIT_DIR="/nonexistent/git-dir" GIT_WORK_TREE="/nonexistent/work-tree" \
    bash "$r4_repo/scripts/release/cut.sh" --release R4 --repo "$r4_repo" >/dev/null
  hash_after="$(file_sha256 "$r4_lock")"
  cutat_after="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["cutAt"])' "$r4_lock")"
  assert_eq "$hash_after" "$hash_before" "repeat release-cut must leave lockfile sha256 unchanged"
  assert_eq "$cutat_after" "$cutat_before" "repeat release-cut must preserve cutAt"

  # Removing lockfile while annotated tag remains still regenerates cutAt deterministically from tagger timestamp.
  rm -f "$r4_lock"
  run_clean_env bash "$r4_repo/scripts/release/cut.sh" --release R4 --repo "$r4_repo" >/dev/null
  local regen_hash1 regen_hash2
  regen_hash1="$(file_sha256 "$r4_lock")"
  sleep 1
  rm -f "$r4_lock"
  run_clean_env bash "$r4_repo/scripts/release/cut.sh" --release R4 --repo "$r4_repo" >/dev/null
  regen_hash2="$(file_sha256 "$r4_lock")"
  assert_eq "$regen_hash2" "$regen_hash1" "lockfile regeneration from existing annotated tag must be deterministic"
}

# AC-2: Given one R1 ticket is unmerged, when cut runs, then it exits 1 listing
# the missing ticket ids and creates no tag (and no lockfile). Also verifies
# prefix-anchored trailer matching and missing/failing gate refusals.
test_AC2_release_cut_fails_on_unmerged_ticket_or_red_gate_without_tagging() {
  local repo="${TMP_ROOT}/ac2-repo"
  local map_file="${TMP_ROOT}/ac2-commits.json"
  init_synthetic_repo "$repo"

  mapfile -t r1_ids < <(list_manifest_ticket_ids "${ROOT}/releases/R1.yaml")
  local missing_id="API-BOTS"
  commit_tickets "$repo" "$map_file" "$missing_id" "${r1_ids[@]}"

  cat >"${repo}/gates/G-SEED.json" <<'EOF'
{"gate": "G-SEED", "status": "pass", "ok": true}
EOF
  cat >"${repo}/gates/G-API.json" <<'EOF'
{"gate": "G-API", "status": "pass", "ok": true}
EOF

  local out="" rc=0
  set +e
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected release-cut to fail when ${missing_id} is unmerged"
  fi
  assert_contains "$out" "$missing_id" "stderr names missing ticket id"
  assert_contains "$out" "unmerged ticket" "stderr reports unmerged tickets"
  assert_eq "$(git -C "$repo" tag -l)" "" "no git tag may be created on unmerged ticket failure"
  [ ! -e "${repo}/releases/R1.lock.json" ] || fail "no lockfile may be created on unmerged ticket failure"

  # Prefix-collision test: commit with `Ticket: INF-TF-GKE` must NOT satisfy manifest id `INF-TF`.
  cat >"${repo}/releases/RTEST.yaml" <<'EOF'
id: RTEST
title: "Prefix Collision Test"
description: "Ensures Ticket: INF-TF-GKE does not match INF-TF"
gates: []
tickets:
  - id: INF-TF
    summary: "Short prefix ticket"
EOF
  commit_tickets "$repo" "${TMP_ROOT}/ac2-prefix.json" "" "INF-TF-GKE"
  set +e
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=RTEST 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "Ticket: INF-TF-GKE falsely matched INF-TF"
  fi
  assert_contains "$out" "INF-TF" "stderr names INF-TF as unmerged"
  assert_eq "$(git -C "$repo" tag -l)" "" "no git tag created on prefix collision test"

  # Now merge the missing R1 ticket, then verify missing / failing / mismatched gates block cut.
  commit_tickets "$repo" "${TMP_ROOT}/ac2-missing.json" "" "$missing_id"

  # Missing gate file
  rm -f "${repo}/gates/G-API.json"
  set +e
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected missing gates/G-API.json to block cut"
  fi
  assert_contains "$out" "G-API" "stderr names missing gate G-API"
  assert_eq "$(git -C "$repo" tag -l)" "" "no git tag created when gate evidence is missing"
  [ ! -e "${repo}/releases/R1.lock.json" ] || fail "no lockfile created when gate evidence is missing"

  # Failing gate (ok: false even if status says pass)
  cat >"${repo}/gates/G-API.json" <<'EOF'
{"gate": "G-API", "status": "pass", "ok": false}
EOF
  set +e
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected ok=false gate evidence to block cut"
  fi
  assert_contains "$out" "G-API" "stderr names failing gate G-API"
  assert_eq "$(git -C "$repo" tag -l)" "" "no git tag created on failing gate"

  # Mismatched gate id in evidence file
  cat >"${repo}/gates/G-API.json" <<'EOF'
{"gate": "G0", "status": "pass", "ok": true}
EOF
  set +e
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=R1 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected mismatched gate id in evidence to block cut"
  fi
  assert_contains "$out" "G-API" "stderr names mismatched gate G-API"
  assert_eq "$(git -C "$repo" tag -l)" "" "no git tag created on mismatched gate id"

  # Restore green gate and verify DRY_RUN=1 exits 0 without creating tag or lockfile.
  cat >"${repo}/gates/G-API.json" <<'EOF'
{"gate": "G-API", "status": "pass", "ok": true}
EOF
  out="$(run_clean_env make -C "$repo" --no-print-directory release-cut R=R1 DRY_RUN=1)"
  assert_contains "$out" "dry-run ok" "dry-run succeeds when tickets and gates are green"
  assert_eq "$(git -C "$repo" tag -l)" "" "dry-run must not create any git tag"
  [ ! -e "${repo}/releases/R1.lock.json" ] || fail "dry-run must not write lockfile"
}

# AC-3: Clean checkout contracts — all 275 tickets accounted for across releases/R0..R5.yaml,
# `make release-status` and `make release-notes R=R0..R5` succeed deterministically,
# script syntax/permissions, and Make target/hygiene checks.
test_AC3_manifests_coverage_status_notes_and_clean_checkout_contracts() {
  # 1. Verify scripts executable and syntactically valid.
  [ -x "$CUT_SCRIPT" ] || fail "cut.sh is not executable"
  [ -x "$NOTES_SCRIPT" ] || fail "notes.sh is not executable"
  bash -n "$CUT_SCRIPT" "$NOTES_SCRIPT" "$0"

  # 2. Verify all 275 tickets in HUGO_TICKETS.json map 1:1 to releases/R0.yaml..R5.yaml
  #    with exact counts (R0:50, R1:93, R2:46, R3:11, R4:64, R5:11) and expected gates.
  python3 - "$ROOT" "$PACK_JSON" <<'PY'
import json, os, sys, yaml

root, pack_path = sys.argv[1:3]
data = json.load(open(pack_path, encoding="utf-8"))
pack_tickets = data["tickets"] if isinstance(data, dict) and "tickets" in data else data
assert len(pack_tickets) == 275, f"expected 275 pack tickets, got {len(pack_tickets)}"

want_counts = {"R0": 50, "R1": 93, "R2": 46, "R3": 11, "R4": 64, "R5": 11}
want_gates = {
    "R0": ["G0"],
    "R1": ["G-SEED", "G-API"],
    "R2": ["G-API"],
    "R3": ["G-API"],
    "R4": [],
    "R5": ["G-VERIFY"],
}

pack_rel = {}
for t in pack_tickets:
    rels = [l.split(":", 1)[1] for l in (t.get("labels") or []) if l.startswith("release:")]
    assert len(rels) == 1, f"{t['tempId']} labels={rels}"
    pack_rel[t["tempId"]] = rels[0]

seen = {}
for rid, want_n in want_counts.items():
    p = os.path.join(root, "releases", f"{rid}.yaml")
    assert os.path.isfile(p), f"missing {p}"
    doc = yaml.safe_load(open(p, encoding="utf-8"))
    assert doc["id"] == rid, f"{p}: id={doc.get('id')!r}"
    assert doc.get("title"), f"{p}: missing title"
    got_gates = [g["id"] for g in (doc.get("gates") or [])]
    assert got_gates == want_gates[rid], f"{p}: gates={got_gates!r} want={want_gates[rid]!r}"
    tids = [item["id"] for item in doc["tickets"]]
    assert len(tids) == want_n, f"{p}: got {len(tids)} tickets, want {want_n}"
    for tid in tids:
        assert tid not in seen, f"duplicate ticket {tid} in {rid} and {seen[tid]}"
        assert pack_rel.get(tid) == rid, f"ticket {tid} in {rid}.yaml has pack label {pack_rel.get(tid)!r}"
        seen[tid] = rid

assert len(seen) == 275 and set(seen.keys()) == set(pack_rel.keys()), "manifest coverage mismatch"
PY

  # 3. Verify `make release-status` and `make release-status R=R0` run cleanly on the real repo.
  local status_out status_r0
  status_out="$(run_clean_env make -C "$ROOT" --no-print-directory release-status)"
  assert_contains "$status_out" "R0" "release-status lists R0"
  assert_contains "$status_out" "R5" "release-status lists R5"
  assert_contains "$status_out" "TOTAL" "release-status lists TOTAL"
  status_r0="$(run_clean_env make -C "$ROOT" --no-print-directory release-status R=R0)"
  assert_contains "$status_r0" "R0 Foundation" "release-status R=R0 shows title"
  assert_contains "$status_r0" "Gates:" "release-status R=R0 shows gate breakdown"

  # 4. Verify `make release-notes R=R0..R5` succeed, are deterministic, and filter cleanly.
  local r n1 n2
  for r in R0 R1 R2 R3 R4 R5; do
    n1="$(run_clean_env make -C "$ROOT" --no-print-directory release-notes R="$r")"
    n2="$(run_clean_env make -C "$ROOT" --no-print-directory release-notes R="$r")"
    assert_eq "$n1" "$n2" "release-notes R=${r} must be deterministic"
    assert_contains "$n1" "(${r})" "release-notes R=${r} header"
  done

  local r0_notes r4_cust r4_out_file="${TMP_ROOT}/r4-notes.md"
  r0_notes="$(run_clean_env make -C "$ROOT" --no-print-directory release-notes R=R0)"
  assert_contains "$r0_notes" "## Internal & Maintenance" "R0 silent tickets grouped under Internal & Maintenance"
  assert_contains "$r0_notes" "**INF-RELEASE**" "R0 notes includes INF-RELEASE"

  r4_cust="$(run_clean_env make -C "$ROOT" --no-print-directory release-notes R=R4 AUDIENCE=customer VISIBILITY=announce)"
  assert_contains "$r4_cust" "## Highlights" "R4 customer notes has Highlights"
  assert_contains "$r4_cust" "**FL-LOGIN**" "R4 customer notes includes FL-LOGIN"

  run_clean_env make -C "$ROOT" --no-print-directory release-notes R=R4 OUT="$r4_out_file" >/dev/null
  [ -s "$r4_out_file" ] || fail "expected release-notes OUT file to be non-empty"

  # 5. Verify Make help registers targets and release.mk sets no global Make variables.
  local help_out
  help_out="$(make -C "$ROOT" --no-print-directory help)"
  assert_contains "$help_out" "release-status" "make help lists release-status"
  assert_contains "$help_out" "release-cut" "make help lists release-cut"
  assert_contains "$help_out" "release-notes" "make help lists release-notes"

  local globals
  globals="$(grep -E '^[A-Za-z_][A-Za-z0-9_]*[[:space:]]*[:+?]?=' "$RELEASE_MK" || true)"
  if [ -n "$globals" ]; then
    fail "make/release/release.mk must not define global Make variables (found: $globals)"
  fi

  # 6. Path traversal rejection on release id.
  local rc=0
  set +e
  run_clean_env bash "$CUT_SCRIPT" --release "../etc/passwd" --repo "$ROOT" >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected cut.sh to reject path traversal release id"
  fi

  # 7. Self-check assert_eq failure formatting (no invalid bash parameter expansion).
  local eq_out="" eq_rc=0
  set +e
  eq_out="$( ( assert_eq "actual val" "expected val" "self-check" ) 2>&1 )"
  eq_rc=$?
  set -e
  if [ "$eq_rc" -eq 0 ]; then
    fail "assert_eq self-check expected non-zero exit"
  fi
  assert_contains "$eq_out" "self-check:" "assert_eq formats message"
  assert_not_contains "$eq_out" "bad substitution" "assert_eq must not trigger bash bad substitution"
}

run_test test_AC1_release_cut_tags_and_writes_lockfile_when_all_R1_tickets_merged
run_test test_AC2_release_cut_fails_on_unmerged_ticket_or_red_gate_without_tagging
run_test test_AC3_manifests_coverage_status_notes_and_clean_checkout_contracts

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
