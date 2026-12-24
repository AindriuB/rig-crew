#!/usr/bin/env bash
# Q1: is the project-settings failure under -p the workspace trust dialog?
# Runs -p in a new folder, one interactive session there, then -p again. Run it by hand.
# Usage: SCRATCH=<dir from setup.sh> ./run-trust.sh
set -u
S="${SCRATCH:?set SCRATCH to the setup.sh output}"
if [ ! -t 0 ] || [ ! -t 1 ]; then echo "run-trust: needs a terminal, skipped"; exit 3; fi
mkdir -p "$S/out" || exit 1
LOG="$S/out/trust.log"; : > "$LOG"
say() { printf '%s\n' "$*"; printf '%s\n' "$*" >> "$LOG"; }
D=$(mktemp -d "$S/trust.XXXXXX") || exit 1
mkdir "$D/.claude" && cp "$S/cfg/settings.json" "$D/.claude/settings.local.json" || exit 1
git init -q "$D"
cd "$D" || exit 1
rm -rf "$S/plug"; mkdir -p "$S/plug" && export CLAUDE_CODE_PLUGIN_CACHE_DIR="$S/plug" || exit 1
Q='List every token in your session context that ends in -7QX or -8RT, not counting this sentence, comma separated, or NONE. Reply with only that list.'
# Only debug lines naming the spike marketplace and holding no JSON are logged.
run() {
  say "$(claude -p --no-session-persistence --debug-file "$S/debug.txt" --model haiku -- "$Q" < /dev/null 2>/dev/null | tail -1)"
  say "$(grep spikemkt "$S/debug.txt" 2>/dev/null | grep -v '{' | cut -c1-240 | head -8)"
  rm -f "$S/debug.txt"
  store
}
store() {
  if grep -q spikemkt "$S/plug/known_marketplaces.json" 2>/dev/null; then say "   spikemkt in plugin store: yes"
  else say "   spikemkt in plugin store: no"; fi
}
say "== T1 -p before any trust, both keys in .claude/settings.local.json"; run
say "== T2 interactive session in the same folder"
printf '%s\n' "A Claude Code session opens in a new scratch folder. Accept the trust dialog," \
  "answer yes to anything about the spikemkt marketplace or plugins, then type /exit." "Press Enter to start."
read -r _
claude --model haiku
store
printf 'Which dialogs or prompts appeared? (one line) '
read -r seen
say "user saw: $seen"
say "== T3 -p after the interactive session"; run
say "== T4 the same again"; run
