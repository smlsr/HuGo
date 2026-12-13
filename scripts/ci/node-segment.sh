#!/usr/bin/env bash
# Executes lint, unit, or contract checks for a JS/TS workspace segment (web, extension) and shared packages.
# Usage: scripts/ci/node-segment.sh <lint|unit|contract> <workspace_name> <app_dir>
set -euo pipefail

phase="${1:?usage: node-segment.sh <lint|unit|contract> <workspace_name> <app_dir>}"
ws_name="${2:?missing workspace_name}"
app_dir="${3:?missing app_dir}"

if [ "$phase" = "lint" ] && [ "$ws_name" = "web" ]; then
  if [ -f turbo.json ]; then
    python3 -c 'import json; json.load(open("turbo.json", encoding="utf-8"))'
  fi
fi

target_dirs=()
if [ -f "${app_dir}/package.json" ]; then
  target_dirs+=("$app_dir")
fi
for shared_dir in packages/tokens packages/api-client-ts; do
  if [ -f "${shared_dir}/package.json" ]; then
    target_dirs+=("$shared_dir")
  fi
done

if [ "${#target_dirs[@]}" -eq 0 ]; then
  printf '[node-segment:%s] no package.json present yet in %s or shared packages; skipping\n' "$phase" "$app_dir"
  exit 0
fi

if ! command -v pnpm >/dev/null 2>&1; then
  printf 'pnpm is required to run %s %s checks\n' "$ws_name" "$phase" >&2
  exit 1
fi

REPO_ROOT="$(pwd -P)"

pkg_has_deps() {
  python3 - "$1/package.json" <<'PYEOF'
import json, sys
pkg = json.load(open(sys.argv[1], encoding="utf-8"))
for key in ("dependencies", "devDependencies", "optionalDependencies", "peerDependencies"):
    if pkg.get(key):
        sys.exit(0)
sys.exit(1)
PYEOF
}

needs_workspace_install() {
  local root="$1"
  shift
  local has_any_deps=0
  if [ -f "${root}/pnpm-lock.yaml" ]; then
    has_any_deps=1
  elif [ -f "${root}/package.json" ] && pkg_has_deps "$root"; then
    has_any_deps=1
  else
    local d
    for d in "$@"; do
      if pkg_has_deps "$d"; then
        has_any_deps=1
        break
      fi
    done
  fi
  if [ "$has_any_deps" -eq 0 ]; then
    return 1
  fi

  local stamp="${root}/node_modules/.modules.yaml"
  if [ ! -f "$stamp" ]; then
    return 0
  fi
  if [ "$stamp" -ot "${root}/pnpm-workspace.yaml" ]; then
    return 0
  fi
  if [ -f "${root}/pnpm-lock.yaml" ] && [ "$stamp" -ot "${root}/pnpm-lock.yaml" ]; then
    return 0
  fi
  if [ -f "${root}/package.json" ] && [ "$stamp" -ot "${root}/package.json" ]; then
    return 0
  fi
  local dir
  for dir in "$@"; do
    if pkg_has_deps "$dir" && [ ! -d "${dir}/node_modules" ]; then
      return 0
    fi
    if [ -f "${dir}/package.json" ] && [ "$stamp" -ot "${dir}/package.json" ]; then
      return 0
    fi
  done
  return 1
}

run_workspace_install() {
  if needs_workspace_install "$REPO_ROOT" "${target_dirs[@]}"; then
    if [ -f "${REPO_ROOT}/pnpm-lock.yaml" ]; then
      pnpm --dir "$REPO_ROOT" install --frozen-lockfile 9>&-
    else
      pnpm --dir "$REPO_ROOT" install 9>&-
    fi
    if [ -f "${REPO_ROOT}/node_modules/.modules.yaml" ]; then
      touch "${REPO_ROOT}/node_modules/.modules.yaml"
    fi
  fi
}

ensure_node_modules() {
  if [ ! -f "${REPO_ROOT}/pnpm-workspace.yaml" ]; then
    return 0
  fi

  local lock_key flock_file lock_mode
  lock_key="$(printf '%s' "$REPO_ROOT" | cksum | awk '{print $1 "-" $2}')"
  flock_file="${TMPDIR:-/tmp}/hugo-pnpm-install-${lock_key}.flock"
  lock_mode="${HUGO_NODE_LOCK_MODE:-auto}"

  if [ "$lock_mode" = "flock" ] || { [ "$lock_mode" = "auto" ] && command -v flock >/dev/null 2>&1; }; then
    exec 9>"$flock_file"
    trap 'exec 9>&- 2>/dev/null || true' EXIT INT TERM
    if ! flock -w 300 9; then
      printf 'timed out waiting for pnpm install lock at %s\n' "$flock_file" >&2
      exec 9>&- 2>/dev/null || true
      trap - EXIT INT TERM
      exit 1
    fi

    run_workspace_install

    exec 9>&- 2>/dev/null || true
    trap - EXIT INT TERM
    return 0
  fi

  # Portable kernel flock(2) fallback via Python fcntl.flock (macOS / BSD where flock CLI is absent).
  python3 - "$flock_file" "$REPO_ROOT" "${target_dirs[@]}" <<'PYEOF'
import fcntl, json, os, subprocess, sys, time

flock_file, repo_root, *target_dirs = sys.argv[1:]

def pkg_has_deps(d):
    p = os.path.join(d, "package.json")
    if not os.path.isfile(p):
        return False
    with open(p, encoding="utf-8") as fh:
        pkg = json.load(fh)
    return any(pkg.get(k) for k in ("dependencies", "devDependencies", "optionalDependencies", "peerDependencies"))

def needs_install():
    resolved_dirs = [d if os.path.isabs(d) else os.path.join(repo_root, d) for d in target_dirs]
    has_deps = (
        os.path.isfile(os.path.join(repo_root, "pnpm-lock.yaml"))
        or pkg_has_deps(repo_root)
        or any(pkg_has_deps(d) for d in resolved_dirs)
    )
    if not has_deps:
        return False
    stamp = os.path.join(repo_root, "node_modules", ".modules.yaml")
    if not os.path.isfile(stamp):
        return True
    stamp_mtime = os.path.getmtime(stamp)
    for rel in ("pnpm-workspace.yaml", "pnpm-lock.yaml", "package.json"):
        p = os.path.join(repo_root, rel)
        if os.path.isfile(p) and stamp_mtime < os.path.getmtime(p):
            return True
    for d in resolved_dirs:
        if pkg_has_deps(d) and not os.path.isdir(os.path.join(d, "node_modules")):
            return True
        p = os.path.join(d, "package.json")
        if os.path.isfile(p) and stamp_mtime < os.path.getmtime(p):
            return True
    return False

fd = os.open(flock_file, os.O_CREAT | os.O_RDWR, 0o666)
try:
    deadline = time.monotonic() + 300.0
    while True:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            break
        except BlockingIOError:
            if time.monotonic() >= deadline:
                sys.stderr.write(f"timed out waiting for pnpm install lock at {flock_file}\n")
                sys.exit(1)
            time.sleep(0.05)
    if needs_install():
        cmd = ["pnpm", "--dir", repo_root, "install"]
        if os.path.isfile(os.path.join(repo_root, "pnpm-lock.yaml")):
            cmd.append("--frozen-lockfile")
        res = subprocess.run(cmd, close_fds=True)
        if res.returncode != 0:
            sys.exit(res.returncode)
        stamp = os.path.join(repo_root, "node_modules", ".modules.yaml")
        if os.path.isfile(stamp):
            os.utime(stamp, None)
finally:
    os.close(fd)
PYEOF
}

has_script() {
  python3 - "$1/package.json" "$2" <<'PYEOF'
import json, sys
pkg = json.load(open(sys.argv[1], encoding="utf-8"))
scripts = pkg.get("scripts") or {}
sys.exit(0 if sys.argv[2] in scripts else 1)
PYEOF
}

script_uses_vitest() {
  python3 - "$1/package.json" "$2" <<'PYEOF'
import json, sys
pkg = json.load(open(sys.argv[1], encoding="utf-8"))
cmd = str((pkg.get("scripts") or {}).get(sys.argv[2], ""))
tokens = cmd.split()
uses = ("vitest" in tokens) and not any(t.startswith("--maxWorkers") or t == "--max-workers" for t in tokens)
sys.exit(0 if uses else 1)
PYEOF
}

node_cb_workers=""
if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ -n "${HUGO_CLOUDBUILD_ACTIVE_LANES:-}" ]; then
  cb_total_cores="${CLOUDBUILD_TOTAL_CPUS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}"
  if ! [[ "$cb_total_cores" =~ ^[1-9][0-9]*$ ]]; then
    cb_total_cores=4
  fi
  cb_active_lanes="${HUGO_CLOUDBUILD_ACTIVE_LANES:-1}"
  if ! [[ "$cb_active_lanes" =~ ^[1-9][0-9]*$ ]]; then
    cb_active_lanes=1
  fi
  if [ "$cb_active_lanes" -le 1 ]; then
    cb_cores_per_lane="$cb_total_cores"
  else
    cb_cores_per_lane=$(( cb_total_cores / cb_active_lanes ))
    [ "$cb_cores_per_lane" -lt 2 ] && cb_cores_per_lane=2
    [ "$cb_total_cores" -lt "$cb_cores_per_lane" ] && cb_cores_per_lane="$cb_total_cores"
  fi
  if [[ "${GOMAXPROCS:-}" =~ ^[1-9][0-9]*$ ]] && [ "$GOMAXPROCS" -lt "$cb_cores_per_lane" ]; then
    cb_cores_per_lane="$GOMAXPROCS"
  fi
  export UV_THREADPOOL_SIZE="$cb_cores_per_lane"
  if [[ "${VITEST_MAX_WORKERS:-}" =~ ^[1-9][0-9]*$ ]]; then
    node_cb_workers="${VITEST_MAX_WORKERS}"
  else
    node_cb_workers="$cb_cores_per_lane"
    [ "$node_cb_workers" -gt 8 ] && node_cb_workers=8
  fi
  export VITEST_MAX_WORKERS="$node_cb_workers"
fi

ensure_node_modules

case "$phase" in
  lint)
    for dir in "${target_dirs[@]}"; do
      pnpm --dir "$dir" run --if-present lint
    done
    ;;
  unit)
    for dir in "${target_dirs[@]}"; do
      if [ -n "$node_cb_workers" ] && script_uses_vitest "$dir" "test"; then
        pnpm --dir "$dir" run test --maxWorkers="${node_cb_workers}"
      else
        pnpm --dir "$dir" run --if-present test
      fi
    done
    ;;
  contract)
    for dir in "${target_dirs[@]}"; do
      if has_script "$dir" "test:contract"; then
        pnpm --dir "$dir" run test:contract
      elif has_script "$dir" "typecheck"; then
        pnpm --dir "$dir" run typecheck
      else
        printf '[node-segment:contract] no test:contract/typecheck script in %s/package.json; skipping\n' "$dir"
      fi
    done
    ;;
  *)
    printf 'node-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac
