#!/usr/bin/env bash
# Q1: can a local-marketplace plugin be enabled by writing settings only?
# CLAUDE_CODE_PLUGIN_CACHE_DIR points the plugin store (known_marketplaces.json,
# installed_plugins.json, cache) at a scratch dir so the real one is untouched.
# Usage: SCRATCH=<dir from setup.sh> ./run-q1.sh
set -u
S="${SCRATCH:?set SCRATCH to the setup.sh output}"
cd "$S/proj" || exit 1
Q='List every token in your session context that ends in -7QX or -8RT, not counting this sentence, comma separated, or NONE. Reply with only that list.'
cat > "$S/mk-only.json" <<E
{"extraKnownMarketplaces":{"spikemkt":{"source":{"source":"directory","path":"$S/mkt"}}}}
E
cat > "$S/enable-pa.json" <<'E'
{"enabledPlugins":{"pa@spikemkt":true}}
E
# stderr is dropped: it can quote the caller's own settings.
run() {
  claude -p --no-session-persistence --model haiku "$@" -- "$Q" < /dev/null 2>/dev/null | tail -1
  if grep -q spikemkt "$S/plug/known_marketplaces.json" 2>/dev/null; then k=yes; else k=no; fi
  echo "   spikemkt in plugin store: $k"
}
fresh() { rm -rf "$S/plug"; mkdir -p "$S/plug"; export CLAUDE_CODE_PLUGIN_CACHE_DIR="$S/plug"; rm -f .claude/settings.json .claude/settings.local.json; }

fresh; echo "== 1 --settings with marketplace + enabledPlugins (flag scope)"
run --settings "$S/cfg/settings.json"
echo "   installed: $(grep -o '"p[ab]@spikemkt"' "$S/plug/installed_plugins.json" 2>/dev/null | tr '\n' ' ')"
echo "== 1b next run, no flag, same plugin store"; run

fresh; echo "== 2 both keys in .claude/settings.local.json (project-local)"
cp "$S/cfg/settings.json" .claude/settings.local.json; run
echo "== 2b the same again"; run

fresh; echo "== 3 both keys in .claude/settings.json (project shared)"
cp "$S/cfg/settings.json" .claude/settings.json; run
echo "== 3b the same again"; run

fresh; echo "== 4 marketplace via --settings, enabledPlugins in .claude/settings.local.json"
cp "$S/enable-pa.json" .claude/settings.local.json; run --settings "$S/mk-only.json"
echo "== 4b next run, no flag (same store)"; run
echo "== 4c enable pb only"; echo '{"enabledPlugins":{"pb@spikemkt":true}}' > .claude/settings.local.json; run

rm -f .claude/settings.json .claude/settings.local.json
unset CLAUDE_CODE_PLUGIN_CACHE_DIR
