#!/usr/bin/env bash
# Real Rig and Crew CLI replay. Run from the repository root with Rig 1.1+ on PATH.
set -euo pipefail

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Resolved, so that paths match the ones rig-crew records (macOS links /var).
tmp=$(cd "$tmp" && pwd -P)
rig_bin=$(command -v "${RIG_BIN:-rig}")
export PATH="$(dirname "$rig_bin"):$PATH"
delivery_workflow=${DELIVERY_WORKFLOW:-"$PWD/workflows/solo.json"}
# Keep the Go caches and settings, which the scratch HOME would otherwise move.
GOENV=$(go env GOENV) GOCACHE=$(go env GOCACHE) GOPATH=$(go env GOPATH) GOMODCACHE=$(go env GOMODCACHE)
export GOENV GOCACHE GOPATH GOMODCACHE
export HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/config" GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1
unset RIG_WORKFLOW RIG_ACTOR
mkdir -p "$HOME" "$XDG_CONFIG_HOME"
: > "$GIT_CONFIG_GLOBAL"
if [[ ! -d $HOME || ! -d $XDG_CONFIG_HOME || ! -f $GIT_CONFIG_GLOBAL ]]; then
  echo 'scratch HOME, XDG_CONFIG_HOME or GIT_CONFIG_GLOBAL is missing' >&2
  exit 1
fi
go build -o "$tmp/rig-crew" ./cmd/rig-crew
git init -q "$tmp/product"
git -C "$tmp/product" -c user.name=Replay -c user.email=replay@example.invalid commit -qm initial --allow-empty
git -C "$tmp/product" worktree add -q -b tech "$tmp/tech"
"$tmp/rig-crew" install product-owner tech-lead --harness codex
test ! -e "$tmp/product/.agents"
test ! -e "$tmp/tech/.agents"
for pair in product:product-owner tech:tech-lead; do
  "$tmp/rig-crew" use "${pair#*:}" --project "$tmp/${pair%:*}" --harness codex
done
for pair in product:product-owner:tech-lead tech:tech-lead:product-owner; do
  IFS=: read -r side own other <<<"$pair"
  test -f "$tmp/$side/.agents/skills/rig-crew-$own/SKILL.md"
  test ! -e "$tmp/$side/.agents/skills/rig-crew-$other"
  untracked=$(git -C "$tmp/$side" status --porcelain .agents)
  test -z "$untracked"
done
"$tmp/rig-crew" status --json | python3 -c '
import json, sys
got = sorted((p["project"], p["harness"], p["profiles"]) for p in json.load(sys.stdin)["projects"])
want = [(sys.argv[1], "codex", ["product-owner"]), (sys.argv[2], "codex", ["tech-lead"])]
assert got == want, got
' "$tmp/product" "$tmp/tech"

run() {
  local side=$1 actor
  shift
  case "$side" in product) actor=product-owner;; tech) actor=tech-lead;; esac
  test -f "$tmp/$side/.agents/skills/rig-crew-$actor/SKILL.md"
  (
    cd "$tmp/$side"
    RIG_ACTOR="$actor" RIG_WORKFLOW="$HOME/.rig/workflows/team-handoff.json" "$rig_bin" "$@"
  )
}
handoff() {
  # The receiving harness keeps its own workflow and uses only the source item.
  RIG_WORKFLOW="$delivery_workflow" "$tmp/rig-crew" handoff --task "$item" --repo "$tmp/tech"
}
refuse() {
  local expected=$1 out
  shift
  if out=$("$@" 2>&1) || [[ "$out" != *"$expected"* ]]; then
    printf 'Expected refusal containing %s, got:\n%s\n' "$expected" "$out" >&2
    exit 1
  fi
}

item=reconciliation-export
run product task new --slug "$item" --title 'Export reconciliation exceptions'
refuse problem run product task move "$item" technical_design
run product task set "$item" --field 'problem=Analysts copy exceptions by hand' \
  --field 'audience=Operations analysts' --field 'outcome=Analyst can get a CSV' \
  --field 'scope=Only the selected run' --field 'acceptance=["Download starts on click"]'
run product task move "$item" technical_design
refuse approach run tech task move "$item" ready
run tech task set "$item" --field 'approach=Draft background generation' \
  --field 'task-split=Generate and retrieve'
finding=$(run tech finding add "$item" --severity PRODUCT-DECISION \
  --summary 'Can the selected-run export generate in the background?' --json)
id=$(printf '%s' "$finding" | python3 -c 'import json,sys; print(json.load(sys.stdin)["finding"]["id"])')
# Each call starts a new process and reads the same durable item from its worktree.
run product finding list "$item" --status open | grep 'generate in the background'
refuse PRODUCT-DECISION run tech task move "$item" ready
refuse "must be ready" handoff
run tech task move "$item" product_decision
refuse PRODUCT-DECISION run product task move "$item" technical_design
run product task set "$item" --field 'acceptance=["Show when the selected-run CSV is ready"]' \
  --field 'product-decision-summary=Approved only with a ready indicator'
run product note add "$item" --kind decision --text "$id: Approved only with a ready indicator."
run product finding set "$item" "$id" --status fixed
run product task move "$item" technical_design
run tech note list "$item" --kind decision | grep 'Approved only with a ready indicator'
run tech task show "$item" --json | grep 'Show when the selected-run CSV is ready'
run tech task set "$item" --field 'approach=Background CSV with a ready indicator'
run tech task move "$item" ready
run product task show "$item" --json | grep -E '"state":[[:space:]]*"ready"'
git -C "$tmp/product" for-each-ref > "$tmp/refs-before"
handoff | python3 -c 'import json,sys; f=json.load(sys.stdin)["fields"]; assert f["acceptance"] == ["Show when the selected-run CSV is ready"]; assert f["approach"] == "Background CSV with a ready indicator"; assert f["task-split"] == "Generate and retrieve"; assert f["product-decision-summary"] == "Approved only with a ready indicator"'
git -C "$tmp/product" for-each-ref > "$tmp/refs-after"
cmp "$tmp/refs-before" "$tmp/refs-after"
for side in product tech; do
  "$tmp/rig-crew" use --off --project "$tmp/$side" --harness codex
done
skills=$(find "$tmp/product" "$tmp/tech" "$HOME" -path '*/.agents/skills/*')
test -z "$skills"
test ! -e "$HOME/.rig/workflows/team-handoff.json"
