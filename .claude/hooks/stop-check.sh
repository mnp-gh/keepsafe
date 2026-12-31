#!/usr/bin/env bash
# Claude Code Stop hook (#400): runs `scripts/check fast` in the session's
# directory. A failure blocks the stop (exit 2) and its output goes back to
# the agent. After 3 failed stops in a row the agent may stop, so a check it
# cannot fix doesn't trap it in a loop.
set -uo pipefail

input=$(cat)
dir=$(jq -r '.cwd // empty' <<<"$input")
session=$(jq -r '.session_id // "none"' <<<"$input")
cd "${dir:-$CLAUDE_PROJECT_DIR}" 2>/dev/null || exit 0
git rev-parse --show-toplevel >/dev/null 2>&1 || exit 0
[ -x scripts/check ] || exit 0

tries="${TMPDIR:-/tmp}/claude-stop-check-$session"

if out=$(scripts/check fast 2>&1); then
  rm -f "$tries"
  exit 0
fi

n=$(( $(cat "$tries" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$tries"
if [ "$n" -ge 3 ]; then
  rm -f "$tries"
  jq -n --arg out "$(echo "$out" | tail -20)" \
    '{systemMessage: ("scripts/check fast still fails after 3 tries:\n" + $out)}'
  exit 0
fi

{
  echo "scripts/check fast failed. Fix the root cause (don't silence the check), then finish:"
  echo "$out" | tail -60
} >&2
exit 2
