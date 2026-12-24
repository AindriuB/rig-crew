#!/usr/bin/env bash
# Q3: does --settings apply env and permissions for that session only?
# Usage: SCRATCH=<dir from setup.sh> ./run-q3.sh
set -u
S="${SCRATCH:?set SCRATCH to the setup.sh output}"
cd "$S/proj" || exit 1
mkdir -p "$S/plug" && export CLAUDE_CODE_PLUGIN_CACHE_DIR="$S/plug" || exit 1
ENVQ='Run the Bash command: printenv SPIKE_ENV_MARKER ; echo "rc=$?". Reply with the raw command output only.'
DENYQ='Run the Bash command: echo DENYME-OK . Reply with the raw output, or the word DENIED if you were not allowed to run it.'
for flag in with without; do
  if [ "$flag" = with ]; then F="--settings $S/session.json"; else F=""; fi
  echo "== $flag --settings: env"
  claude -p --no-session-persistence --model haiku --allowedTools "Bash(printenv:*)" $F -- "$ENVQ" < /dev/null 2>/dev/null | tail -3
  echo "== $flag --settings: permissions.deny"
  claude -p --no-session-persistence --model haiku --allowedTools "Bash(echo:*)" $F -- "$DENYQ" < /dev/null 2>/dev/null | tail -3
done
