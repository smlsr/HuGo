#!/usr/bin/env bash
# Verifies that the active Go toolchain on PATH satisfies the minimum required version.
set -euo pipefail

required="${GO_REQUIRED_VERSION:-1.26.12}"
go_bin="${GO:-go}"
install_hint="install Go ${required}: https://go.dev/dl/ or run: go install golang.org/dl/go${required}@latest && go${required} download"

fail() {
  printf 'need go %s (%s)\n%s\n' "$required" "$1" "$install_hint" >&2
  exit 1
}

if ! command -v "$go_bin" >/dev/null 2>&1; then
  fail "${go_bin} not found on PATH"
fi

if ! raw="$("$go_bin" version 2>&1)"; then
  fail "failed to run '${go_bin} version': ${raw}"
fi

token=""
for word in $raw; do
  case "$word" in
    go[0-9]*.[0-9]*)
      token="$word"
      break
      ;;
  esac
done

if [ -z "$token" ]; then
  fail "could not parse version from '${raw}'"
fi

ver="${token#go}"
prerelease=0
if [[ "$ver" =~ ^([0-9]+)\.([0-9]+)(\.([0-9]+))?(.*)$ ]]; then
  maj=$((10#${BASH_REMATCH[1]}))
  min=$((10#${BASH_REMATCH[2]}))
  pat=$((10#${BASH_REMATCH[4]:-0}))
  suffix="${BASH_REMATCH[5]}"
  case "$suffix" in
    rc*|beta*|alpha*) prerelease=1 ;;
  esac
else
  fail "unrecognized version '${token}'"
fi

IFS='.' read -r req_maj req_min req_pat <<< "$required"
req_maj=$((10#${req_maj:-0}))
req_min=$((10#${req_min:-0}))
req_pat=$((10#${req_pat:-0}))

ok=0
if (( maj > req_maj )); then
  ok=1
elif (( maj == req_maj && min > req_min )); then
  ok=1
elif (( maj == req_maj && min == req_min && pat > req_pat )); then
  ok=1
elif (( maj == req_maj && min == req_min && pat == req_pat && prerelease == 0 )); then
  ok=1
fi

if (( ok == 0 )); then
  fail "found ${token}"
fi
