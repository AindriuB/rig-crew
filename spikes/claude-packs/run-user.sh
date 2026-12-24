#!/usr/bin/env bash
# The one hand-run step: every claude run of the spike, against your real config.
# Order: run-trust.sh (interactive), run-q1..q4.sh, then user scope, which edits
# the user settings.json, restores it and checks its hash. Log: $SCRATCH/out/.
# Usage: SCRATCH=<new dir outside your home> ./run-user.sh
set -u
S="${SCRATCH:?set SCRATCH to a directory for fixtures, backup and log}"
command -v jq >/dev/null 2>&1 || { echo "run-user: jq is missing, stopping"; exit 1; }
command -v claude >/dev/null 2>&1 || { echo "run-user: claude is missing, stopping"; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd) || exit 1
CFG="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
SET="$CFG/settings.json"
RULE="$CFG/rules/rig-crew-spike-20b.md"
BAK="$S/backup/settings.json.bak"

stop() { echo "run-user: $*, nothing changed"; exit 1; }
sha() { /usr/bin/shasum -a 256 < "$1" | cut -d' ' -f1; }
state() { if [ -f "$SET" ]; then sha "$SET"; else echo absent; fi; }
keys() { if grep -q spikemkt "$SET" 2>/dev/null; then echo yes; else echo no; fi; }
locked() { stop "another run holds the lock $S/lock; if none is running, remove it with: rmdir '$S/lock'"; }

[ -d "$CFG" ] || stop "$CFG is not a directory"
[ -d "$S/lock" ] && locked
[ -L "$SET" ] && stop "$SET is a symlink"
[ -e "$BAK" ] && stop "a backup from an earlier run is at $BAK; check $SET against it, then remove it"
[ -e "$RULE" ] && stop "$RULE is left from an earlier run"
if [ -e "$SET" ]; then
  jq -es 'length == 1 and (.[0] | type == "object")' "$SET" >/dev/null 2>&1 || stop "$SET is not a JSON object"
  grep -q spikemkt "$SET" && stop "$SET already holds a spike key"
fi
if [ -e "$S" ] || [ -L "$S" ]; then
  [ -d "$S" ] && [ ! -L "$S" ] && [ -O "$S" ] || stop "$S is not a directory you own"
fi

cat <<E
This run will:
 - make about 30 short headless claude calls (haiku) on your account, and open one
   interactive session in a scratch folder for you to answer
 - back up $SET to $BAK
 - add extraKnownMarketplaces.spikemkt and enabledPlugins pa@spikemkt, pb@spikemkt to it
 - create $RULE
 - then restore the settings file and remove the rules file
Claude Code itself also records these runs in $CFG and its state file (project and
trust entries for folders under $S).
Before you type yes, quit every Claude session and the Claude desktop app, and start
none until this run ends: an open one would load the spike keys.
E
printf 'Type yes to continue: '
read -r ans || ans=
[ "$ans" = yes ] || stop "not confirmed"
START=$(state) # before any claude run: RESTORED-OK means equal to this

LOG=/dev/null
say() { printf '%s\n' "$*"; printf '%s\n' "$*" >> "$LOG"; }

WRITTEN=0 MADE_BAK=0 MADE_RULE=0 MADE_DIR=0 TMP= VERDICT=

# Writes stdin to the settings file through a rename, keeping mode $1.
put() {
  TMP=$(mktemp "$CFG/.settings.json.spike.XXXXXX") || return 1
  cat > "$TMP" && chmod "$1" "$TMP" && mv -f "$TMP" "$SET" || { rm -f "$TMP"; return 1; }
}

# Puts the settings file back and sets VERDICT, the run's last line.
settle() {
  if [ "$WRITTEN" != 1 ]; then
    [ "$MADE_BAK" = 1 ] && rm -f "$BAK"
    if [ "$(state)" = "$START" ]; then
      VERDICT="UNCHANGED $SET equals its state at the start of the run; this run did not write it; spike keys in it: $(keys)"
      return 0
    fi
    VERDICT="CHANGED $SET differs from its state at the start of the run; this run did not write it; spike keys in it: $(keys)"
    return 1
  fi
  local where="backup: $BAK" also= stuck=0 had now
  [ "$START" = absent ] && where="there was no file before the run"
  now=$(state)
  if [ "$now" != "$START" ] && [ "$now" = "$OURS" ]; then
    if [ "$START" = absent ]; then rm -f "$SET"; else put "$MODE" < "$BAK"; fi
    now=$(state)
    [ "$now" = "$OURS" ] && stuck=1
  fi
  if [ "$now" = "$START" ]; then
    rm -f "$BAK"
    VERDICT=RESTORED-OK
    return 0
  fi
  # Someone else changed the file: take out the spike's keys and nothing else.
  if [ "$stuck" = 0 ] && [ -f "$SET" ] && [ ! -L "$SET" ]; then
    had='{}'; [ "$START" = absent ] || had=$(jq -c '{m: has("extraKnownMarketplaces"), p: has("enabledPlugins")}' "$BAK")
    if jq --argjson had "$had" 'del(.extraKnownMarketplaces.spikemkt, .enabledPlugins["pa@spikemkt"], .enabledPlugins["pb@spikemkt"])
        | if $had.m != true and .extraKnownMarketplaces == {} then del(.extraKnownMarketplaces) else . end
        | if $had.p != true and .enabledPlugins == {} then del(.enabledPlugins) else . end' "$SET" > "$S/raw/cleaned" 2>/dev/null; then
      put "$(/usr/bin/stat -f %Lp "$SET")" < "$S/raw/cleaned" || { stuck=1; also=" (it also changed during the run)"; }
    else
      say "run-user: could not remove the spike keys, edit $SET by hand"
    fi
    rm -f "$S/raw/cleaned"
  fi
  if [ "$stuck" = 1 ]; then VERDICT="RESTORE-FAILED cannot write $SET$also, it still holds the spike keys; $where"
  else VERDICT="RESTORE-CONFLICT $SET changed during the run; $where"; fi
  return 1
}

restore() {
  local rc f
  set +C # an exit while creating the rules file leaves it on, and put must overwrite
  trap '' INT TERM HUP PIPE QUIT
  # bash 3.2 keeps output a broken pipe refused and would leak it into $(state).
  exec 3>&1 >/dev/null; echo; exec >&3 3>&-
  [ -n "$TMP" ] && rm -f "$TMP"
  rm -f "$S/raw/merged" "$S/debug.txt" # either can hold your settings
  [ "$MADE_RULE" = 1 ] && rm -f "$RULE"
  [ "$MADE_DIR" = 1 ] && rmdir "$CFG/rules" 2>/dev/null
  settle; rc=$?
  for f in "$CFG/plugins/known_marketplaces.json" "$CFG/plugins/installed_plugins.json"; do
    grep -q spikemkt "$f" 2>/dev/null && say "run-user: WARNING $f mentions spikemkt; a Claude session open during the run may have loaded the spike keys"
  done
  say "$VERDICT"
  return $rc
}
finish() {
  rc=$?
  trap '' INT TERM HUP PIPE QUIT
  restore || rc=4
  rmdir "$S/lock"
  exit "$rc"
}

umask 077
mkdir -p "$S" && chmod 700 "$S" || stop "cannot create $S"
mkdir "$S/lock" 2>/dev/null || locked
trap finish EXIT
trap 'exit 130' INT TERM HUP PIPE QUIT
# Again under the lock: a run that just ended may have kept its backup.
[ -e "$BAK" ] && { echo "run-user: a backup from an earlier run is at $BAK; check $SET against it, then remove it"; exit 1; }
mkdir -p "$S/out" "$S/backup" "$S/raw" || { echo "run-user: cannot create $S"; exit 1; }
LOG="$S/out/run.log"; : > "$LOG"

say "claude $(claude --version 2>/dev/null) on $(uname -s) $(uname -r), macOS $(sw_vers -productVersion 2>/dev/null)"
SCRATCH="$S" "$HERE/setup.sh" > /dev/null || { say "setup failed"; exit 1; }
export SCRATCH="$S"

say "## trust"
"$HERE/run-trust.sh" || say "run-trust: did not finish (rc=$?)"
[ -f "$S/out/trust.log" ] && cat "$S/out/trust.log" >> "$LOG"
for q in 1 2 3 4; do
  say "## run-q$q.sh"
  "$HERE/run-q$q.sh" 2>&1 | tee -a "$LOG"
done

say "## user scope"
[ -L "$SET" ] && { say "$SET became a symlink, stopping"; exit 1; }
rm -rf "$S/plug" "$S/proj/.claude/rules"
mkdir -p "$S/plug" && export CLAUDE_CODE_PLUGIN_CACHE_DIR="$S/plug" || exit 1
cd "$S/proj" || exit 1
rm -f .claude/settings.json .claude/settings.local.json

MODE=600
if [ "$(state)" != "$START" ] || [ "$(keys)" = yes ]; then
  say "run-user: $SET changed during the earlier steps (spike keys in it: $(keys)); nothing written"
  exit 1
fi
if [ "$START" != absent ]; then
  MADE_BAK=1
  MODE=$(/usr/bin/stat -f %Lp "$SET") && cat "$SET" > "$BAK" && chmod 600 "$BAK" || { say "backup failed"; exit 1; }
  [ "$(sha "$BAK")" = "$START" ] || { say "backup differs from the original"; exit 1; }
  base="$BAK"
else
  base="$S/raw/empty.json"; echo '{}' > "$base"
fi
jq --slurpfile add "$S/cfg/settings.json" '.extraKnownMarketplaces.spikemkt = $add[0].extraKnownMarketplaces.spikemkt
  | .enabledPlugins["pa@spikemkt"] = true | .enabledPlugins["pb@spikemkt"] = true' "$base" > "$S/raw/merged" 2>/dev/null \
  || { say "cannot add the spike keys to this file, stopping"; exit 1; }
OURS=$(sha "$S/raw/merged")
[ "$(state)" = "$START" ] || { say "$SET changed during the backup, stopping"; exit 1; }
WRITTEN=1
put "$MODE" < "$S/raw/merged" || { say "cannot write $SET"; exit 1; }
rm -f "$S/raw/merged"
say "added to user settings.json:"
say "$(cat "$S/cfg/settings.json")"

# stderr is dropped: it can quote your own settings.
ask() {
  out=$(claude -p --no-session-persistence --model haiku --allowedTools Read -- "$1" < /dev/null 2>/dev/null)
  rc=$?
  say "$(printf '%s\n' "$out" | tail -1 | cut -c1-300)"
  [ "$rc" = 0 ] || say "   claude exit $rc"
}
PQ='List every token in your session context that ends in -7QX or -8RT, not counting this sentence, comma separated, or NONE. Reply with only that list.'
for n in U1 U1b; do
  say "== $n both keys in user settings.json, no project settings"; ask "$PQ"
  if grep -q spikemkt "$S/plug/known_marketplaces.json" 2>/dev/null; then say "   spikemkt in plugin store: yes"
  else say "   spikemkt in plugin store: no"; fi
done

say "## U2 user-level paths: rule"
[ -d "$CFG/rules" ] || { mkdir "$CFG/rules" && MADE_DIR=1; } || exit 1
set -C
MADE_RULE=1
printf -- '---\npaths:\n  - "src/**/*.go"\n---\nRULE-MARKER-USER-77F: user-level scoped rule.\n' > "$RULE" || { MADE_RULE=0; exit 1; }
set +C
ASK='List every token of the form RULE-MARKER-* that appears in your context, comma separated, or NONE. Reply with only that list on one line.'
say "-- U2a no file touched"; ask "$ASK"
say "-- U2b touch docs/notes.txt"; ask "Read docs/notes.txt first, then: $ASK"
say "-- U2c touch src/a.go"; ask "Read src/a.go first, then: $ASK"
echo "Log: $LOG"
# The EXIT trap restores and prints the verdict (RESTORED-OK or why not) last.
