#!/usr/bin/env bash
# Ralph loop: fresh Claude Code context per iteration, same prompt, state lives in files + git.
set -uo pipefail
MAX=${MAX:-40}
mkdir -p .ralph
for i in $(seq 1 "$MAX"); do
  echo "=== Ralph iteration $i/$MAX  $(date '+%F %T') ===" | tee -a .ralph/log.txt
  claude -p "$(cat PROMPT.md)" \
    --dangerously-skip-permissions \
    --output-format text 2>&1 | tee -a .ralph/log.txt
  if grep -q '^RALPH_DONE' fix_plan.md; then
    echo "=== RALPH_DONE after $i iterations ===" | tee -a .ralph/log.txt
    break
  fi
done
