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

rig-crew needs rig 0.5.0 or later on your `PATH`. Install packs once, in your
home folder, then switch a profile on where you want it:

```
rig-crew install developer tester
rig-crew use developer --project ~/code/my-app
rig-crew run --profile tester -- claude
rig-crew status
```

`install` switches nothing on. `use` takes a profile, or several with commas,
and exactly one of `--project DIR` and `--global`. In Claude Code a project's
profile replaces your global one there. `run` starts the command after `--` in
the current folder with a profile for that session only. `status` shows the
installed packs and what is active. The shipped profiles are `developer`,
`tester`, `product-owner` and `tech-lead`.

`use --off` with the same scope switches a profile off, and `rig-crew uninstall
<pack>` removes a pack once nothing uses it. `install`, `uninstall`, `use` and
`run` take `--dry-run` to show what they would do without writing. They use
Claude Code unless you give `--harness codex`. Codex takes only packs without
agents (`product-owner`, `tech-lead` and `planning-core` today), and its `run`
also needs `--replace-instructions`; see the
[team-handoff pilot](docs/examples/team-handoff.md). With Codex, `use` the
profile in that project, or with `--global`, before you `run` it.

`install --role` is the older one-step form. It writes one role's files straight
into the folder you give, switched on:

```
rig-crew install --role developer --harness claude --workflow solo --project ~/code/my-app
rig-crew install --role developer --harness claude --workflow solo --global
```

Use exactly one of `--project DIR` and `--global`. Add `--dry-run` to see the
plan without writing anything, and `rig-crew uninstall --role` with the same
role, harness and scope to remove it again. Installing twice changes nothing the
second time.

## Roles

- `developer`: implements tasks one at a time. See [packs/developer/README.md](packs/developer/README.md).
- `tester`: runs builds and suites and reports results. See [packs/tester/README.md](packs/tester/README.md).

- `product-owner` and `tech-lead`: collaborate on one item using the
  [team-handoff pilot](docs/examples/team-handoff.md) (Rig 1.1.0+, Codex planning and Claude delivery).

## Scopes

`install` writes only in your home folder. `use` and `run` switch packs on at
one of three levels, and the most specific wins.

| What | Claude Code | Codex |
|---|---|---|
| `install`, in your home folder | `~/.rig-crew/claude/<pack>/`, and the pack's marketplace in `~/.claude/settings.json` | `~/.rig-crew/codex/<pack>/` |
| `use --global` | `~/.claude/settings.json`, and `~/.claude/rules/rig-crew-*` for steering tied to paths | `~/.agents/skills/` |
| `use --project DIR` | `DIR/.claude/settings.local.json`, and `DIR/.claude/rules/rig-crew/` for steering tied to paths | `DIR/.agents/skills/` |
| `run` (one session) | a settings file in `~/.rig-crew/claude/sessions/`, removed when the session ends | no skill copies; settings passed to `codex` |

rig-crew records what it wrote in `~/.rig-crew/` and, for a project, in
`DIR/.rig-crew/`. An activation with a workflow, and `install --role`, copy it
to `~/.rig/workflows/<name>.json`. `DIR` must be an existing directory. Project
settings go to `.claude/settings.local.json`, which is not meant to be
committed, because it holds an absolute path.

`install --role` writes under `DIR`, or under your home directory with
`--global`: for Claude Code the agents, the rules file
`rules/rig-crew-<role>.md`, the skills and the settings in `.claude/`, with
`RIG_WORKFLOW` and `RIG_ACTOR` in the settings `env`.

An existing file identical to what rig-crew would write is adopted. Settings
files are merged and your own entries are kept. A settings file stops the
install if it is not valid JSON (including duplicate keys), if
`permissions.allow` or `permissions.deny` is not an array, if `env` or another
key on the path is not an object, or if `env.RIG_WORKFLOW` or `env.RIG_ACTOR`
is set to a different value that rig-crew did not write for this role or
activation. Any other file rig-crew did not write, or one it wrote and that has changed since,
also stops the install. A stop exits with code 1 and writes nothing. There is no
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
