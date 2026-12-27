# rig-crew

Role setups for [rig](https://github.com/AindriuB/rig), installed into an AI
coding harness.

## What rig-crew is

rig-crew holds a pool of agent prompts and skills, and the `rig-crew` command
that installs packs from that pool and switches them on in a harness. A role
pack is a set of agents, skills, rules, a rig actor and a rig allow/deny list. A
profile is a named list of packs. The installer renders them into the files the
harness reads natively. Claude uses settings for `RIG_WORKFLOW` and `RIG_ACTOR`;
Codex gets them from `rig-crew run` or from the role's entry skill.

## Install

Install the binary (needs Go):

```
go install github.com/AindriuB/rig-crew/cmd/rig-crew@latest
```

rig-crew needs rig 0.6.0 or later on your `PATH`, and the `product-owner` and
`tech-lead` packs need rig 1.1.0 or later. Install packs once, in your home
folder, then switch a profile on where you want it:

```
rig-crew install developer tester
rig-crew use developer --project ~/code/my-app
rig-crew run --profile tester -- claude
rig-crew status
```

`install` switches nothing on. `use` takes a profile, or several with commas,
and exactly one of `--project DIR` and `--global`. In Claude Code a project's
profile replaces the plugins and `env` of your global one there, but the global
permissions and rules tied to paths still apply. `run` starts the command after
`--` in the current folder with a profile for that session only. `status` shows
the installed packs and what is active. The shipped profiles are `developer`,
`tester`, `product-owner`, `tech-lead` and `planning`.

`use --off` with the same scope switches a profile off, and `rig-crew uninstall
<pack>` removes a pack once nothing uses it. `install`, `uninstall`, `use` and
`run` take `--dry-run` to show what they would do without writing. They use
Claude Code unless you give `--harness codex`. Codex takes only packs without
agents (`product-owner`, `tech-lead` and `planning-core` today), and its `run`
also needs `--replace-instructions`; see the
[team-handoff pilot](docs/examples/team-handoff.md). With Codex, `use` the
profile in that project, or with `--global`, before you `run` it.

`install --role` is the short form of `install` and `use` for one role. It
stores the role's pack in your home folder and switches on the profile of the
same name:

```
rig-crew install --role developer --harness claude --workflow solo --project ~/code/my-app
rig-crew install --role developer --harness claude --workflow solo --global
```

Use exactly one of `--project DIR` and `--global`. Add `--dry-run` to see the
plan without writing anything, or run `rig-crew render` with the same flags,
which does not call rig. Installing twice changes nothing the second time. It
refuses, and says what to run, when there is no such profile or it holds other
packs or another workflow, or another profile is active at that level.

`rig-crew uninstall --role` with the same role, harness and scope switches the
profile off. The pack stays stored until `rig-crew uninstall <pack>`. Where
another profile, or one with more packs, is active, it changes nothing and names
`use --off`.

Before it became the short form, `install --role` wrote a role's files straight
into `.claude/` or `.agents/`. `uninstall --role` still removes such an install,
and `install --role` refuses until you have.

## Roles

- `developer`: implements tasks one at a time. See [packs/developer/README.md](packs/developer/README.md).
- `tester`: runs builds and suites and reports results. See [packs/tester/README.md](packs/tester/README.md).
- `product-owner`: writes the brief of an item and makes its business decisions.
  See [packs/product-owner/README.md](packs/product-owner/README.md).
- `tech-lead`: adds the technical design to the same item. See
  [packs/tech-lead/README.md](packs/tech-lead/README.md).

The last two work together as in the
[team-handoff pilot](docs/examples/team-handoff.md). To hold both in one Claude
Code session, use the `planning` profile:

```
rig-crew install product-owner tech-lead
rig-crew use planning --project ~/code/my-app
```

With two role packs there is no single actor, so `RIG_ACTOR` gets no value and
each role's rules pass `--actor` instead. Codex takes one role at a time, so
there use the `product-owner` and `tech-lead` profiles in two worktrees, as the
pilot does.

## Scopes

`install` writes only in your home folder. `use` and `run` switch packs on at
one of three levels. For plugins and `env` in Claude Code the most specific
level wins, but a wider level's permissions still apply. In Codex, skills copied
globally stay visible to a project, and only `run` hides them.

| What | Claude Code | Codex |
|---|---|---|
| `install`, in your home folder | `~/.rig-crew/claude/<pack>/`, and the pack's marketplace in `~/.claude/settings.json` | `~/.rig-crew/codex/<pack>/` |
| `use --global` | `~/.claude/settings.json`, and `~/.claude/rules/rig-crew-*` for steering tied to paths | `~/.agents/skills/` |
| `use --project DIR` | `DIR/.claude/settings.local.json`, and `DIR/.claude/rules/rig-crew/` for steering tied to paths | `DIR/.agents/skills/` |
| `run` (one session) | a settings file in `~/.rig-crew/claude/sessions/`, removed when the session ends | no skill copies; settings passed to `codex` |

The pack commands record what they wrote in `~/.rig-crew/` and, for a project,
in `DIR/.rig-crew/`. An activation with a workflow copies that workflow to
`~/.rig/workflows/<name>.json`. `DIR` must be an existing directory. Project
settings go to `.claude/settings.local.json`, which is not meant to be
committed, because it holds an absolute path.

`install --role` writes and records what `install` and `use` do. With
`--project DIR` the pack is stored in your home folder, `DIR` gets only the
activation, and model pins are read from your home folder; the command reports
this as `stored-in-home`.

An existing file identical to what rig-crew would write is adopted. Settings
files are merged and your own entries are kept. A settings file stops the
install if it is not valid JSON (including duplicate keys), if
`permissions.allow` or `permissions.deny` is not an array, if `env` or another
key on the path is not an object, or if `env.RIG_WORKFLOW` or `env.RIG_ACTOR`
is set to a different value that rig-crew did not write for this role or
activation. A plugin or marketplace entry that already holds another value, one
rig-crew did not write, also stops an install or a `use`. Any other file
rig-crew did not write, or one it wrote and that has changed since, also stops
the install. A stop exits with code 1 and writes nothing. There is no
`--force`: move or delete the file yourself and run the command again. For
Codex, `use` also refuses a skill folder that it did not make, even an identical
one.

## What each harness enforces

| Harness | Rig allow/deny | Notes |
|---|---|---|
| Claude Code | Enforced through settings permissions | Agents, rules and skills are native files. |
| Kiro | Not yet supported | |
| Codex | Not enforced by Crew | Packs without agents work; `use` copies their skills under `.agents/skills/`. Packs with agents are refused. |

Anything a harness cannot enforce is advice only. The installer reports each
such limitation when you install.

## Keeping the board fresh

rig reads the board from a local cache that `rig tracker refresh --all`
refreshes for every task already linked to an issue. rig-crew does not
schedule it. Cron's default PATH is only `/usr/bin:/bin`. With a GitHub
tracker rig runs `gh` from PATH, and with a GitLab tracker it runs `glab`, so
cron needs rig and that tool on PATH; an absolute path to rig alone is not
enough. Cron does not expand `~` in variables, so give `RIG_WORKFLOW` as an
absolute path: without it rig does not find the workflow the installer set up
in your settings. To refresh every 15 minutes, add these lines with
`crontab -e`, replacing the placeholder paths with your own:

```
PATH=/path/to/rig-dir:/path/to/gh-or-glab-dir:/usr/bin:/bin
RIG_WORKFLOW=/absolute/path/to/home/.rig/workflows/<name>.json
*/15 * * * * cd /path/to/project && rig tracker refresh --all
```

## Licence

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

## Old overlay folders

A `--from` folder that still has the older roles layout is refused, and the
message says what to move and rename.
