# Check by hand

The user runs this after the merge and before the next release. Agents never
run it. It writes to the real `~/.claude` and `~/.rig-crew`.

Run every command in one shell, from the root of a rig-crew checkout.

## 1. Before

Quit every Claude session.

```sh
[ -z "${CLAUDE_CONFIG_DIR+set}" ] && echo "CLAUDE_CONFIG_DIR unset" || echo "STOP: CLAUDE_CONFIG_DIR is set"
[ ! -L ~/.claude ] && [ ! -L ~/.claude/settings.json ] && echo "no symlink" || echo "STOP: a symlink"
S="$(mktemp -d)"
cp -p ~/.claude/settings.json "$S/settings.before.json"
go build -o "$S/rig-crew" ./cmd/rig-crew
crew="$S/rig-crew"
src="$PWD/cmd/rig-crew/testdata/handcheck"
"$crew" status
```

Stop if a line says STOP, or if `status` shows anything active: `use --global`
below would replace it. If `status` lists `developer` as installed, leave it
out of the `uninstall` in step 7.

## 2. A new project

```sh
P="$(mktemp -d)"
export CLAUDE_CODE_PLUGIN_CACHE_DIR="$S/plugin-cache"
ask='List every token in your context that ends in -4KM. If there is none, say none.'
```

`$P` must not be inside a folder that Claude trusts.

## 3. Install alone loads nothing

```sh
mkdir "$S/packs"
cp -R "$src/pack" "$S/packs/handcheck"
"$crew" pack add "$S/packs/handcheck"
"$crew" install handcheck
"$crew" profile new handcheck --packs handcheck
(cd "$P" && claude -p "$ask")
```

Expect none.

## 4. A project activation, before any interactive session

```sh
"$crew" use handcheck --project "$P"
(cd "$P" && claude -p "$ask")
```

Expect `HANDCHECK-LOADED-4KM`.

## 5. An interactive session

```sh
(cd "$P" && claude)
```

Ask the question in `$ask`. Expect `HANDCHECK-LOADED-4KM`, and note whether a
trust dialog appeared. Quit the session.

## 6. A project's profile replaces the default

```sh
cp -R "$src/pack-second" "$S/packs/handcheck-second"
"$crew" pack add "$S/packs/handcheck-second"
"$crew" install handcheck-second
"$crew" install developer
"$crew" profile new handcheck-second --packs handcheck-second
"$crew" profile new handcheck-default --packs developer,handcheck --workflow solo
"$crew" use handcheck-default --global
A="$(mktemp -d)"
B="$(mktemp -d)"
"$crew" use handcheck-second --project "$A"
for d in "$A" "$B"; do
  echo "== $d"
  (cd "$d" && claude -p "$ask")
  (cd "$d" && claude -p 'Run printenv RIG_ACTOR and give its output and exit code.' --allowedTools 'Bash(printenv *)')
done
```

| Folder | Tokens | `printenv RIG_ACTOR` |
|---|---|---|
| A, own profile | `HANDCHECK-SECOND-4KM` only | an empty line, exit 0 |
| B, default only | `HANDCHECK-LOADED-4KM` only | `developer` |

## 7. Clean up

```sh
"$crew" use --off --project "$P"
"$crew" use --off --project "$A"
"$crew" use --off --global
"$crew" uninstall handcheck handcheck-second developer
rm -r ~/.rig-crew/packs/handcheck ~/.rig-crew/packs/handcheck-second
rm ~/.rig-crew/profiles/handcheck.json ~/.rig-crew/profiles/handcheck-second.json ~/.rig-crew/profiles/handcheck-default.json
cmp -s <(jq -S . "$S/settings.before.json") <(jq -S . ~/.claude/settings.json) && echo "no difference" || echo "DIFFERENT"
```

Expect `no difference`. `jq -S` sorts the keys, because rig-crew reorders them.
If it says `DIFFERENT`, compare the two files yourself. When done, remove the
copy of the settings:

```sh
rm "$S/settings.before.json"
unset CLAUDE_CODE_PLUGIN_CACHE_DIR
```

## Result

It passes when steps 4 and 5 both show the token and step 6 matches its table.
Tell the orchestrator, which records the result as a note on task 32.

If step 4 or 5 fails, the release waits for a task that builds the spec's
fallback. If only step 6 fails, first run it again in folder A after trusting
that folder, and report both results.
