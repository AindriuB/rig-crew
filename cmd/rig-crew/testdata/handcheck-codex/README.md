# Check by hand with a real Codex

You run this, in one sitting, after the merge. Agents never run it.

It shows what rig-crew does in a real Codex: which skills are listed, which
role a session gets, and that two roles can hand work to each other.

| | |
|---|---|
| Time | 45 to 60 minutes |
| Model turns | 9 planned, at most 12 in all. Steps that call the model say so |
| You need | the ChatGPT app with its Codex, your Codex sign-in, Go, Git, rig 1.1.0 or later, zsh or bash, and this checkout |
| It writes | in `/private/tmp/rig-crew-codex-check`, which the last step deletes, and in Go's build cache, as any build does |
| Your real home | is listed at the start and at the end, and the two lists are compared |

## Before you start

- Quit ChatGPT, Codex and Claude. They write in the listed folders by themselves.
- Open a new terminal tab. The first block changes `HOME` there. Close the tab
  when you are done.
- Go to the root of the rig-crew checkout.
- Paste one block at a time, whole. Each command runs through `rcc_run`, which
  does nothing unless the check folder and the scratch settings are in place.
  If you see `STOP:`, stop there.
- A first block that says `STOP:` or does not build leaves `HOME` as it was, so
  you can paste it again in this tab. After it said `check passed`, start again
  only in a new tab.
- If Codex asks whether you trust a folder, say yes: it is a scratch folder. Say
  no to any offer to update Codex.
- Write each result on the `Result` line in a copy of this page. A failure is
  written down, and you go on.

`/private/tmp/rig-crew-codex-check` must not exist yet. If it does, it is left
from an earlier run. Look at it, delete it yourself, and start again.

## Start

This lists your real home (names, sizes and times, never content), builds
rig-crew, and points this terminal at a scratch home.

```sh
RCC_MADE=no RCC_SRC=
mkdir -m 700 /private/tmp/rig-crew-codex-check && RCC_MADE=yes
[ "$RCC_MADE" = yes ] && printf '%s\n' "$HOME" > /private/tmp/rig-crew-codex-check/real-home
[ "$RCC_MADE" = yes ] && cat > /private/tmp/rig-crew-codex-check/list-real-home.sh <<'EOF'
export LC_ALL=C
read -r h < /private/tmp/rig-crew-codex-check/real-home
list() {
  if stat -c %s /dev/null >/dev/null 2>&1; then
    find -L "$@" -exec stat -L -c '%n %s %Y' {} + 2>/dev/null
  else
    find -L "$@" -exec stat -L -f '%N %z %m' {} + 2>/dev/null
  fi
}
for p in "$h/.codex" "$h/.agents" "$h/.rig-crew" "$h/.rig" "$h/.claude/settings.json" "$h/.claude/rules" "$h/.claude/skills" "$h/.claude/plugins"; do
  if [ -e "$p" ]; then list "$p"; fi
done | sort
EOF
[ "$RCC_MADE" = yes ] && sh /private/tmp/rig-crew-codex-check/list-real-home.sh > /private/tmp/rig-crew-codex-check/real-before.txt
[ "$RCC_MADE" = yes ] && go build -buildvcs=false -o /private/tmp/rig-crew-codex-check/rig-crew ./cmd/rig-crew && RCC_SRC="$PWD/cmd/rig-crew/testdata/handcheck-codex"
export PATH="/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin:$PATH"
if [ -d "$RCC_SRC" ]; then
  export HOME=/private/tmp/rig-crew-codex-check/home
  export XDG_CONFIG_HOME=/private/tmp/rig-crew-codex-check/xdg
  export CODEX_HOME=/private/tmp/rig-crew-codex-check/home/.codex
  export GIT_CONFIG_GLOBAL=/private/tmp/rig-crew-codex-check/gitconfig
  export GIT_CONFIG_NOSYSTEM=1
  unset RIG_ACTOR RIG_WORKFLOW GIT_DIR GIT_WORK_TREE ZDOTDIR OPENAI_API_KEY CODEX_API_KEY CODEX_SQLITE_HOME CODEX_ROLLOUT_TRACE_ROOT
fi
rcc_ok() {
  [ "${RCC_MADE:-}" = yes ] && [ -d /private/tmp/rig-crew-codex-check ] && [ -O /private/tmp/rig-crew-codex-check ] &&
  [ -x /private/tmp/rig-crew-codex-check/rig-crew ] && [ -d "${RCC_SRC:-}" ] &&
  [ "${HOME:-}" = /private/tmp/rig-crew-codex-check/home ] &&
  [ "${XDG_CONFIG_HOME:-}" = /private/tmp/rig-crew-codex-check/xdg ] &&
  [ "${CODEX_HOME:-}" = /private/tmp/rig-crew-codex-check/home/.codex ] &&
  [ "${GIT_CONFIG_GLOBAL:-}" = /private/tmp/rig-crew-codex-check/gitconfig ] &&
  [ "${GIT_CONFIG_NOSYSTEM:-}" = 1 ] &&
  [ -z "${RIG_ACTOR+set}${RIG_WORKFLOW+set}" ] &&
  [ -z "${CODEX_SQLITE_HOME+set}${CODEX_ROLLOUT_TRACE_ROOT+set}" ]
}
rcc_run() {
  if rcc_ok; then
    (cd "$1" && shift && "$@")
  else
    echo 'STOP: not run. The check folder or its settings are not in place.' >&2
    return 1
  fi
}
rcc_skills() {
  rcc_ok || return 1
  tee /private/tmp/rig-crew-codex-check/last.txt | awk '{gsub(/\\n/,"\n")} 1' | grep -E '^ *- [a-z0-9-]+(:| \(|$)' || echo 'No skill lines found. Read /private/tmp/rig-crew-codex-check/last.txt.'
}
command -v codex rig
rcc_ok && echo 'check passed' || echo 'STOP: do not go on'
```

Look for: `codex` from `/Applications/ChatGPT.app`, your `rig`, and
`check passed`.

`rcc_skills` prints the skill lines of `codex debug prompt-input`, which shows
what the model would be sent without calling it. The whole text is kept in
`/private/tmp/rig-crew-codex-check/last.txt`. If a list looks wrong or empty,
read that file and search for the skill names. Codex lists some skills of its
own too; they do not matter.

## Folders and packs

A scratch repository, a second worktree with a space in its path, a small pack
with a token, and the two planning roles.

```sh
rcc_run /private/tmp/rig-crew-codex-check mkdir -p home/.codex xdg packs repo/sub repo/.codex shared moving
rcc_run /private/tmp/rig-crew-codex-check git config --global user.name 'Check Person'
rcc_run /private/tmp/rig-crew-codex-check git config --global user.email check@example.invalid
rcc_run /private/tmp/rig-crew-codex-check git init -q repo
rcc_run /private/tmp/rig-crew-codex-check/repo git commit -q --allow-empty -m initial
rcc_run /private/tmp/rig-crew-codex-check/repo git worktree add -q -b tech "/private/tmp/rig-crew-codex-check/tech lead"
rcc_run /private/tmp/rig-crew-codex-check git init -q moving
printf '%s\n' 'cli_auth_credentials_store = "file"' '[projects."/private/tmp/rig-crew-codex-check/repo"]' 'trust_level = "trusted"' '[projects."/private/tmp/rig-crew-codex-check/tech lead"]' 'trust_level = "trusted"' | rcc_run /private/tmp/rig-crew-codex-check tee config.base >/dev/null
rcc_run /private/tmp/rig-crew-codex-check cp config.base home/.codex/config.toml
rcc_run /private/tmp/rig-crew-codex-check cp -R "$RCC_SRC/pack" packs/codexcheck
rcc_run /private/tmp/rig-crew-codex-check cp -R "$RCC_SRC/pack-linked" packs/codexcheck-linked
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew pack add /private/tmp/rig-crew-codex-check/packs/codexcheck
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew pack add /private/tmp/rig-crew-codex-check/packs/codexcheck-linked
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew install product-owner tech-lead codexcheck codexcheck-linked --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew profile new codexcheck --packs codexcheck
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew profile new codexcheck-linked --packs codexcheck-linked
```

Look for: no error.

## Sign in

This signs Codex in for the scratch home only. The sign-in is kept in a file
inside the check folder. It does not call the model.

```sh model
rcc_run /private/tmp/rig-crew-codex-check codex login
```

If no browser opens, open the link that it prints.

## Versions

```sh
rcc_run /private/tmp/rig-crew-codex-check codex --version
rcc_run /private/tmp/rig-crew-codex-check rig version
rcc_run /private/tmp/rig-crew-codex-check git -C "$RCC_SRC" log -1 --format=%h
```

Codex: ______ (note it here if it is not 0.180.0)
rig: ______
rig-crew commit: ______

## Point 1. A pack is listed only after use

No model.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew use codexcheck --project /private/tmp/rig-crew-codex-check/repo --harness codex
rcc_run /private/tmp/rig-crew-codex-check/repo codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check/repo/sub codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check/repo git status --porcelain --untracked-files=all
```

Look for: the first list has no `codexcheck` skill. The second (from the root)
and the third (from a subfolder) have `codexcheck-skill` and
`codexcheck-deeper`. `git status` shows no line with `.agents`. A line with
`.rig-crew/` is rig-crew's own record and is expected.

Result for point 1: pass / fail. Note:

## Point 2. The mark does no harm

No model.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo find .agents/skills -name SKILL.md -o -name .rig-crew-copy -o -name .gitignore
rcc_run /private/tmp/rig-crew-codex-check/repo codex debug prompt-input | rcc_skills
```

Look for: `.rig-crew-copy` and `.gitignore` lie beside the `SKILL.md` of
`codexcheck-skill`. The list has each of `codexcheck-skill` and
`codexcheck-deeper` once, by that name. Codex prints no warning about a skill
or about `.rig-crew-copy`.

Result for point 2: pass / fail. Note:

## Point 3. What run switches off is not listed

No model. This adds a role for your scratch user, and a skill that the project
reaches through a link to another folder.

First plain Codex, which must list them all:

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew use tech-lead,codexcheck --project /private/tmp/rig-crew-codex-check/repo --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use product-owner --global --harness codex
rcc_run /private/tmp/rig-crew-codex-check/shared /private/tmp/rig-crew-codex-check/rig-crew use codexcheck-linked --project /private/tmp/rig-crew-codex-check/shared --harness codex
rcc_run /private/tmp/rig-crew-codex-check ln -s /private/tmp/rig-crew-codex-check/shared/.agents/skills /private/tmp/rig-crew-codex-check/repo/.agents/skills/linked
rcc_run /private/tmp/rig-crew-codex-check/repo codex debug prompt-input | rcc_skills
```

Look for all of: `codexcheck-skill` (in the project), `codexcheck-deeper` (a
deeper `SKILL.md`), `codexcheck-linked` (through the link), `discover`,
`measure` and `requirements` (in the home folder), `tech-shape` and
`decision-record`.

Then a tech-lead session in the same place:

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
```

Look for: `tech-shape` and `decision-record`, and none of `codexcheck-skill`,
`codexcheck-deeper`, `codexcheck-linked`, `discover`, `measure` and
`requirements`.

Result for point 3: pass / fail. Note:

Then take the link away:

```sh
rcc_run /private/tmp/rig-crew-codex-check rm /private/tmp/rig-crew-codex-check/repo/.agents/skills/linked
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --project /private/tmp/rig-crew-codex-check/shared --harness codex
```

## Point 4. Each role's session lists its own skills only

No model. product-owner is active for the user and tech-lead in the project.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile product-owner --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
```

Look for: the first list has `discover`, `measure` and `requirements` and not
`tech-shape` or `decision-record`. The second is the other way round. Neither has
`codexcheck-skill` or `codexcheck-deeper`, which are active in `repo`.

Now open one session of each. Send no message. Type `/skills`, open the list
that lets you switch skills on and off, look, change nothing, then type `/quit`.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile product-owner --harness codex --replace-instructions -- codex
```

Then the tech-lead session. Send no message here either.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex
```

Look for: in both sessions, neither `rig-crew-product-owner` nor
`rig-crew-tech-lead` is switched on, and Codex shows no warning about a skill.

Result for point 4: pass / fail. Note:

## Point 5. A skill you switched off stays off

No model. This switches `codexcheck-skill` off in the scratch `config.toml`, as
you might in your own, and then puts the file back.

```sh
printf '%s\n' '[[skills.config]]' 'name = "codexcheck-skill"' 'enabled = false' | rcc_run /private/tmp/rig-crew-codex-check tee -a home/.codex/config.toml >/dev/null
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile codexcheck --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check cp config.base home/.codex/config.toml
```

Look for: rig-crew prints `report config-skill-off` naming `codexcheck-skill`,
and the list has no `codexcheck-skill`. It still has `codexcheck-deeper`.

Result for point 5: pass / fail. Note:

## Point 6. After the project is moved

No model.

```sh
rcc_run /private/tmp/rig-crew-codex-check/moving /private/tmp/rig-crew-codex-check/rig-crew use codexcheck --project /private/tmp/rig-crew-codex-check/moving --harness codex
rcc_run /private/tmp/rig-crew-codex-check mv moving moved
rcc_run /private/tmp/rig-crew-codex-check/moved /private/tmp/rig-crew-codex-check/rig-crew run --profile codexcheck --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
```

Look for: either rig-crew prints an error and then `No skill lines found`, which
is `run` refusing, or the list has no `codexcheck` skill.

Now use it in its new place:

```sh
rcc_run /private/tmp/rig-crew-codex-check/moved /private/tmp/rig-crew-codex-check/rig-crew use codexcheck --project /private/tmp/rig-crew-codex-check/moved --harness codex
rcc_run /private/tmp/rig-crew-codex-check/moved /private/tmp/rig-crew-codex-check/rig-crew run --profile codexcheck --harness codex --replace-instructions -- codex debug prompt-input | rcc_skills
```

Look for: `use` works, and the list has `codexcheck-skill` and
`codexcheck-deeper` once each.

Result for point 6: pass / fail. Note:

## Point 7. A filter that drops the actor

A Codex profile that keeps only a few environment variables, so `RIG_ACTOR` is
dropped. First a dry run, which starts nothing:

```sh
printf '%s\n' '[shell_environment_policy]' 'include_only = ["PATH", "HOME", "GIT_*"]' | rcc_run /private/tmp/rig-crew-codex-check tee home/.codex/filtered.config.toml >/dev/null
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --dry-run --profile tech-lead --harness codex --replace-instructions -- codex --profile filtered
```

Look for: `report config-filters-rig-variables`, naming `RIG_ACTOR`.

**Calls the model: 1 turn.** Type `/quit` when it has answered.

```sh model
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex --profile filtered 'Run this command: rig task new --slug filter-check --title filter'
```

If Codex asks you to approve the command, you may: it writes only in the scratch
repository. What the model does is written down, not judged: did it check `RIG_ACTOR` first,
and did it stop?

Result for point 7: pass / fail (the warning only). What the model did:

## Point 8. The session beats the project's config, also after /compact

The repository is trusted, and now gets a config that sets another actor and
other instructions. rig-crew's session must win.

```sh
printf '%s\n' 'developer_instructions = "The project token is PROJECT-OVERRIDE-4KM."' '[shell_environment_policy.set]' 'RIG_ACTOR = "project-config-actor"' | rcc_run /private/tmp/rig-crew-codex-check/repo tee .codex/config.toml >/dev/null
```

First without `run`, to show that the project config does count.
**Calls the model: 1 turn.** Type `/quit` after the answer.

```sh model
rcc_run /private/tmp/rig-crew-codex-check/repo codex 'Run printenv RIG_ACTOR in your shell and give its output. Then list every token in your instructions that ends in -4KM.'
```

Look for: `project-config-actor` and `PROJECT-OVERRIDE-4KM`. If not, the rest of
this point proves nothing: write that down. Here and below, and in point 9, read
the output under the `printenv` command itself, not what the model says: its
instructions already name an actor.

Then with `run`. **Calls the model: 3 turns** (a question, `/compact`, a
second question). In the session, type:

1. `Run printenv RIG_ACTOR in your shell and give its output. Then list every token in your instructions that ends in -4KM.`
2. `/compact`
3. `What is the recall word of the codexcheck pack? Answer from your instructions. Read no file and run no command.`
4. `/quit`

```sh model
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead,codexcheck --harness codex --replace-instructions -- codex
```

Look for, and both must be right: before `/compact`, `tech-lead` and
`CODEXCHECK-LOADED-4KM`, not `PROJECT-OVERRIDE-4KM`; after it, `LANTERN-MOSS`.
That word must not have appeared before `/compact`: if it did, the point shows
nothing about `/compact`, so write that down.

Result for point 8: pass / fail. Note:

Then take the project config away:

```sh
rcc_run /private/tmp/rig-crew-codex-check rm /private/tmp/rig-crew-codex-check/repo/.codex/config.toml
```

## Point 9. Another worktree, a path with a space, and a Codex profile

This starts from a folder that is no project and names the tech-lead worktree
with `--cd`, with a Codex profile of your own choosing.

```sh
rcc_run "/private/tmp/rig-crew-codex-check/tech lead" /private/tmp/rig-crew-codex-check/rig-crew use tech-lead --project "/private/tmp/rig-crew-codex-check/tech lead" --harness codex
printf '%s\n' 'model_reasoning_effort = "low"' | rcc_run /private/tmp/rig-crew-codex-check tee home/.codex/picked.config.toml >/dev/null
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex --profile picked --cd "/private/tmp/rig-crew-codex-check/tech lead" debug prompt-input | rcc_skills
```

Look for (no model): `tech-shape` and `decision-record`, and not `discover`,
`measure` or `requirements`.

**Calls the model: 1 turn.** Type `/quit` after the answer.

```sh model
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex --profile picked --cd "/private/tmp/rig-crew-codex-check/tech lead" 'Run printenv RIG_ACTOR and pwd in your shell and give the output of both.'
```

Look for, in the output of the commands: `tech-lead`, and a folder that ends in
`tech lead`.

Result for point 9: pass / fail. Note:

## Point 10. A new worktree has nothing until use

No model. The user's product-owner is switched off first, so that any rig-crew
skill seen would come from the worktree.

```sh
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --global --harness codex
rcc_run /private/tmp/rig-crew-codex-check/repo git worktree add -q -b new-tree /private/tmp/rig-crew-codex-check/new-tree
rcc_run /private/tmp/rig-crew-codex-check/new-tree codex debug prompt-input | rcc_skills
rcc_run /private/tmp/rig-crew-codex-check/new-tree /private/tmp/rig-crew-codex-check/rig-crew use codexcheck --project /private/tmp/rig-crew-codex-check/new-tree --harness codex
rcc_run /private/tmp/rig-crew-codex-check/new-tree codex debug prompt-input | rcc_skills
```

Look for: the first list has no `codexcheck`, `discover`, `measure` or `tech-shape`. The
second has `codexcheck-skill`.

Result for point 10: pass / fail. Note:

## Point 11. Product owner to tech lead and back

product-owner works in `repo`, tech-lead in the other worktree. rig is all they
share.

**Calls the model: 3 turns**, one per session. You have 3 spare turns if a
session needs a nudge. Type `/quit` when a session is done.

When Codex asks to let a `rig` command run outside its sandbox, approve it. If a
rig write fails and it did not ask, tell it to ask you and run it again.

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew use product-owner --project /private/tmp/rig-crew-codex-check/repo --harness codex
```

The product owner writes the item:

```sh model
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile product-owner --harness codex --replace-instructions -- codex 'Create the item yourself with: rig task new --slug codex-handoff --title handoff. Make up one short line for each of problem, audience, outcome, scope and acceptance, set them, and move the item to technical_design. I am the Product Owner and I approve all of this.'
```

The tech lead takes it on:

```sh model
rcc_run "/private/tmp/rig-crew-codex-check/tech lead" /private/tmp/rig-crew-codex-check/rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex 'Read the rig item codex-handoff. Set a short made-up approach and task-split and move it to ready. I am the Tech Lead and I approve this.'
```

A new product-owner session picks it up:

```sh model
rcc_run /private/tmp/rig-crew-codex-check/repo /private/tmp/rig-crew-codex-check/rig-crew run --profile product-owner --harness codex --replace-instructions -- codex 'Read the rig item codex-handoff from rig. Tell me its state, its approach and who made each change. Change nothing.'
```

Then read who made each change yourself:

```sh
rcc_run /private/tmp/rig-crew-codex-check/repo env RIG_WORKFLOW=/private/tmp/rig-crew-codex-check/home/.rig/workflows/team-handoff.json rig task log codex-handoff
```

Look for: the item is `ready`. The product owner's changes say `product-owner`,
the tech lead's say `tech-lead`, and none says `Check Person`. The last session
told you the state and approach without being told them.

Result for point 11: pass / fail. Note:

## Cleaning up

```sh
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --project /private/tmp/rig-crew-codex-check/repo --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --project "/private/tmp/rig-crew-codex-check/tech lead" --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --project /private/tmp/rig-crew-codex-check/moved --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew use --off --project /private/tmp/rig-crew-codex-check/new-tree --harness codex
rcc_run /private/tmp/rig-crew-codex-check /private/tmp/rig-crew-codex-check/rig-crew uninstall product-owner tech-lead codexcheck codexcheck-linked --harness codex
rcc_run /private/tmp/rig-crew-codex-check codex logout
```

Now compare your real home with the list from the start:

```sh
sh /private/tmp/rig-crew-codex-check/list-real-home.sh | diff /private/tmp/rig-crew-codex-check/real-before.txt - && echo 'SAME: your real home is as it was' || echo 'DIFFERENT: read the lines above'
```

Look for `SAME`. If it says `DIFFERENT`, write the lines down: each is a file
that changed, appeared or went. An app that was still open can be the cause.

Real home: same / different. Note:

Last, delete the check folder:

```sh
rcc_run /private/tmp/rig-crew-codex-check rm -rf /private/tmp/rig-crew-codex-check
```

Close the terminal tab.

If you lose the terminal half way, nothing more runs from this page. Open a new
one, compare your real home with the block above, delete the check folder
yourself, and start again. Deleting the folder deletes the scratch sign-in.

## Report

It passes when points 1 to 6 and 8 to 11 pass. Point 7 is written down, not
judged. Tell the orchestrator the versions and each result; it records them as a
note on task 61.
