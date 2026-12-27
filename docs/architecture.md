# Architecture

The shape of the system: what the pieces are, what talks to what, and where the
boundaries are. `explorer` and `architect` read this before inferring
structure from the filesystem, so keeping it honest saves every session a
search.

**Status: draft, in design.**

## What rig-crew is

One repository holding a common pool of agent prompts and skills, packs for
four roles (developer, tester, product-owner and tech-lead) and the
`planning-core` capability pack, profiles, rig workflow files, and a Go
installer that installs packs once in the home folder and switches them on for a
chosen AI harness:

```
rig-crew install developer tester
rig-crew use developer --project .
rig-crew run --profile tester -- claude
rig-crew install --role developer --harness claude --workflow solo --project .
```

The last line is the short form of `install` and `use`, for one role.

It depends on `rig` as an external tool on `PATH`. It does not import rig's
code and does not change it.

## Content: data, not code

```
pool/prompts/<agent>.md               an agent's prompt, shared by every harness
pool/skills/<name>/SKILL.md           procedures and slash commands alike
packs/<pack>/pack.json                actor, agents, skills, steering, workflows, requires, rig allow/deny, other read-only commands
packs/<pack>/                         the steering files it names, README.md, skills/<name>/SKILL.md
profiles/<name>.json                  a named list of packs and, optionally, a workflow
workflows/<name>.json                 rig workflow files (solo, team-handoff)
harnesses/<h>/agents/<agent>.*        native agent definition for that harness
harnesses/<h>/models.json             fast/strong -> that harness's model IDs
schema/                               pack.schema.json, profile.schema.json
```

**Neutral only where rig-crew owns the concept.** A pack's choice of agents
and skills, its actor, its rig allow/deny, the other read-only commands its
agents may run (forge search, for example) and its workflows are neutral, in
`pack.json`, because rig-crew defines them. An agent's definition is not:
tools, permissions, hooks, delegation and model fields are written natively
per harness, beside a shared Markdown prompt. kiro-kit tried a neutral agent
model with a compiler and abandoned it for this split. A drift test keeps each
agent's name, description, prompt and skills the same across harnesses.

**Everything user-invocable is a skill.** Claude Code has folded custom
commands into skills, Codex has deprecated custom prompts in their favour, and
all three harnesses read `SKILL.md` folders. There is no `commands/` folder.

Packs, profiles, workflows, prompts and skills are found by listing folders.
Adding one is a folder, not code. `--from DIR` on `list`, `install`, `render`
and `uninstall` overlays a local folder with the same layout, so a team adds its
own without forking. On `uninstall` it belongs to the pack form only:
`uninstall --role` takes none. `use` and `run` take no `--from`, but with
`install --role` it serves both steps. A user adds one
pack with `rig-crew pack add <dir>`, which copies it to `~/.rig-crew/packs/`, and a
profile with `rig-crew profile new`. A harness is one Go adapter registered by
name, with a `harnesses/<h>/` folder where it needs one; that is the only
extension that needs code.

## Packs and profiles

- A **pack** is a `pack.json` with the steering, skills and agents it brings. A
  **role pack** has an `actor`, a `minRig` and the workflows it works under. A
  **capability pack** has no actor and no workflows. `requires` names
  capability packs that come with a pack.
- A **profile** is a named list of packs, and may name a workflow. The catalog
  ships `developer`, `tester`, `product-owner`, `tech-lead` and `planning`,
  which is `product-owner` and `tech-lead` together. A user's own are in
  `~/.rig-crew/profiles/`.
- **Install** writes a pack once, in the home folder, switched off.
  **Activation** switches on the installed packs of one or more profiles, and
  never rewrites them. Removing an activation (`use --off`) and
  removing a pack (`uninstall`) are separate.
- **Activation levels**, most specific first: a session
  (`rig-crew run --profile x -- <cmd>`), a project
  (`rig-crew use x --project DIR`) and the user default
  (`rig-crew use x --global`). A project's or session's profile replaces the
  packs of a wider level, as far as the harness can switch them off.

A set of profiles is the union of their packs and of what those require. It has
one workflow: the one a profile names, else the only one the role packs share.
With one role pack, `RIG_ACTOR` is its actor. With none or several there is no
single actor: a global activation leaves the variable unset, and a project or
session writes it empty, so a wider level's actor does not apply. The same
holds for `RIG_WORKFLOW` with no workflow. Codex allows one role pack per set.

## Components

| Package | Owns |
|---|---|
| `crew` (repo root, `embed.go`) | the `embed.FS` over `pool/ packs/ profiles/ workflows/ harnesses/ schema/`. It sits at the root because `go:embed` cannot reach a parent directory. |
| `cmd/rig-crew` | commands: flag parsing, policy, text and `--json` output, exit codes |
| `internal/catalog` | loads the content from an `fs.FS` (embedded, overlaid by `--from`), strictly: unknown fields, and a pack or profile naming something that does not exist, are load errors. It also reads the user's packs and profiles |
| `internal/model` | neutral types: `Pack`, `Profile`, `Skill`, `Prompt`, `Workflow` |
| `internal/activate` | composes profiles into one pack set and refuses a set that cannot be switched on |
| `internal/plan` | the `Plan` type a harness returns and install applies |
| `internal/harness` | port: `Harness` turns a pack install, a registration or an activation into a `Plan`; an adapter reads its own `harnesses/<h>/` folder. It also still renders an old install (Scopes), for tests only |
| `internal/harness/claude` | adapter, v1 |
| `internal/harness/codex` | adapter for the Codex CLI, for packs without agents |
| `internal/harness/fake` | adapter for tests |
| `internal/install` | applies a `Plan` to disk: manifest, merges, conflicts, dry-run, uninstall |
| `internal/rigcli` | runs `rig version` and `rig workflow validate` as subprocesses |

## How they talk

```
catalog ──> harness.Render* ──> Plan ──> install.Apply
                                              │
                            --dry-run prints it and stops
```

- **Render is pure.** It reads the catalog and returns a `Plan`: files to own,
  entries to merge into shared files, environment, and *reports* (anything the
  harness cannot express, such as a rig deny it cannot enforce). It never
  writes. When it renders an activation, an adapter may also read the installed
  packs and the harness's config files, and look at the real disk to compare
  paths, following links. Golden tests run on it per pack and profile.
- **Install is the only writer.** It compares the plan with the manifest and
  the disk, stops on conflict, then writes.

## Scopes

Packs install only in the home folder. `rig-crew install <pack>` needs no
scope flag and accepts `--global`. With `--project` it exits 2 and points to
`rig-crew use <profile> --project DIR`. The reason is that Claude Code's folder
trust does not cover a plugin registered in the user settings, so a repository
must not be able to add files to one.

Where a pack is installed is separate from the level it is activated at. `use`
takes exactly one of `--global` or `--project DIR`, and `run` activates for one
session.

- A pack's denies are written only at the activation level. They therefore
  apply machine-wide only for a global activation.
- `use` and `run` refuse a set in which one pack's deny overlaps another pack's
  allow by whole-word prefix, the rule the drift test applies to the shipped
  packs.
- Claude Code combines `permissions.deny` from every level and checks deny
  before allow, so a wider level's deny still wins over a narrower level's
  allow. `use --project` and `run` report it and carry on. `env` keys such as
  `RIG_ACTOR` come from the most specific level.

`install --role X --workflow W` is the short form of `install X` and then
`use X`, for Claude Code and Codex. It takes exactly one of `--global` or
`--project DIR`.

- It checks both steps as a dry run before it writes anything, then stores the
  pack and what it requires, registers them and switches on the profile named
  after the role. Killed between the steps, it leaves the pack stored and
  inactive, and the same command finishes.
- It refuses, with the commands to run instead, when there is no such profile or
  it holds other packs or another workflow. It also refuses while another
  profile of the harness is active at that level, or an old install is recorded
  there or in the home folder.
- With `--project` the pack is stored in the home folder, `DIR` gets only the
  activation and model pins are read from the home folder. The command reports
  this as `stored-in-home`.
- `render` with the same flags is that dry run without calling rig.
- `uninstall --role X` switches that profile off and leaves the pack stored. It
  refuses where another profile, or one with more packs, is active.

An **old install** is what `install --role` wrote before it became the short
form: a role's files straight into `.claude/` or `.agents/` in the home folder
or a project, with its own record there. `uninstall --role` still removes one.
If a profile is active at that level too, it stays and the output names
`use --off`. Removing an old Claude Code install can take away a setting that an
active pack also uses; `use` puts it back.

Where each piece lands. The Claude Code column is the layout of an old install;
now a pack's agents and skills go into its plugin (next section). The Codex
column is the pack commands; an old install wrote a role's skills and entry
skill to `.agents/skills/` in its folder. The Kiro column is a design that is not
built. Surveyed 2026-11-25 from each harness's docs; recheck when an adapter is
planned, as these formats move quickly:

| Piece | Claude Code | Kiro (designed, not built) | Codex |
|---|---|---|---|
| Agents | `{~,.}/.claude/agents/<n>.md`, YAML front matter; project shadows global | `{~,.}/.kiro/agents/<n>.json`; project shadows global | none yet; a pack with agents is refused |
| Rules | `{~,.}/.claude/rules/rig-crew-<role>.md`, owned whole | `{~,.}/.kiro/steering/rig-crew-<role>.md`, owned whole | the role's entry skill, `rig-crew-<role>`; `run` passes the always-on steering as `developer_instructions` |
| Skills and commands | `{~,.}/.claude/skills/<n>/SKILL.md`; global shadows project | `{~,.}/.kiro/skills/<n>/SKILL.md` | copied by `use` to `~/.agents/skills/` or the project's `.agents/skills/` |
| rig allow/deny | `permissions.allow/deny` as `Bash(rig task move *)`; deny wins across scopes; enforced | `permissions.rules` inside each agent file | not enforced, and reported |
| `RIG_WORKFLOW`, `RIG_ACTOR` | settings `env` | none documented: print `export` lines | set by `run` through `shell_environment_policy.set`; otherwise named in the entry skill |

Claude Code settings go to `~/.claude/settings.json` at `--global` and to
`.claude/settings.local.json` at `--project`: `RIG_WORKFLOW` is an absolute
path on one machine, and a role belongs to one person, so neither belongs in a
committed file.

## Harness rendering

### Claude Code

Each installed pack is one plugin in its own local marketplace,
`rig-crew-<pack>`, under `~/.rig-crew/claude/<pack>/`. The plugin holds the
pack's agents and skills. `install` adds the marketplace to
`extraKnownMarketplaces` in `~/.claude/settings.json` and enables nothing;
`uninstall` removes it. rig-crew runs no `claude plugin` command.

Activation writes `enabledPlugins`, `permissions` and `env`, to
`~/.claude/settings.json` for the user default and to
`.claude/settings.local.json` for a project. A project or session also writes
`false` for each pack of a wider level that its own set lacks. That switches off
the plugin, but not the permissions or user-level `paths` rules of the wider
level, and `use` and `run` report that.

Steering is delivered by its load mode:

- `always`: a SessionStart hook in the plugin prints it. Above 10,000 characters
  Claude Code passes on only a file path and a preview, and `install` reports
  that. The hook was checked on macOS; Windows is untested.
- `paths`: the plugin holds it as a skill, and a global or project activation
  also writes a rules file with `paths:` front matter. A project's are in
  `.claude/rules/rig-crew/`, which ignores itself with a `.gitignore` of `*`.
  The user's are `~/.claude/rules/rig-crew-<pack>-<file>`. A session has no
  place for a rules file, so it has only the skill, and `run` reports the
  fallback.
- `on-demand`: a skill in the plugin.

For a session, `run` writes a settings file under
`~/.rig-crew/claude/sessions/` with the marketplaces and the three keys, and
passes it as `claude --settings <file>`. It refuses a `--settings` of the
user's own, because Claude Code keeps only the last one. It removes the file and
its record when the child ends; `use --off --session <name>` clears one that a
killed `run` left. A plugin that a settings file has on and no record lists is
switched off for the session and reported.

A project activation relies on the user-level registration serving a project.
That, and the `false` entries, have not been checked against a real Claude Code;
`cmd/rig-crew/testdata/handcheck/README.md` is the check. The design's fallback,
writing the marketplace into the project's settings, is not built.

### Codex

The adapter installs, activates and runs packs that list no agents (milestone 1
of the Codex packs spec, 2026-12-25). `install` refuses a pack with agents.
Support for those is designed and not built.

- `install` stores the pack's skills and `always` steering under
  `~/.rig-crew/codex/<pack>/`, where Codex does not look. `paths` and
  `on-demand` steering become skills.
- `use` copies the skills to `~/.agents/skills/` or `DIR/.agents/skills/`. A
  role pack also has an entry skill, `rig-crew-<pack>`, which Codex starts only
  by name. A project's copies are ignored by Git.
- A project activation cannot hide skills that are copied globally; only `run`
  can switch them off.
- `run` needs the packs active for the session's folder or globally, and copies
  that match the installed packs. It passes the folder, the steering, the actor
  and workflow and the skills to switch off as Codex settings, and writes
  nothing under `~/.codex`. It needs `--replace-instructions` when it has
  instructions to send, and refuses `resume`, `fork`, `queue`, `agents` and
  `--worktree`.

Codex does not enforce the allow and deny lists, and rig-crew reports that. None
of this has been run against a real Codex;
`cmd/rig-crew/testdata/handcheck-codex/README.md` is the check.

### Kiro (designed, not built)

The design renders one agent per profile whose `resources` list the active
steering and skills, because Kiro custom agents see none unless listed, and
prints `export` lines, because Kiro has no environment setting. Kiro has two
agent formats (V2 and V3); V3 skips a V2 agent until it is upgraded, so the
adapter would target V3.

## Ownership and safety

- **Manifest.** A rig-crew manifest lists every file it owns with its content
  hash, and every entry it merged into a shared file. There are three:
  - the global one, `~/.rig-crew/manifest.json`: installed packs with their
    files per harness, their marketplace registrations, what `pack add` and
    `profile new` wrote, the global and session activations, and the list of
    projects with an activation;
  - a project's, `DIR/.rig-crew/manifest.json`: only that project's
    activations, with the files and settings entries they wrote, so `use --off`
    removes exactly those. It records no installed pack and no registration;
  - the separate record of an old install, in `.rig-crew/` under the scope's
    harness directory (`.claude/` or `.agents/`).

  Nothing is migrated: the pack commands do not take over an old install. For
  Codex, where both write the same skill folders, `use` and `run` refuse while
  one is recorded. `install --role` refuses beside an old install of either
  harness. Each names the command that removes what is in its way.
- **Owned files** (agents, skills, rules files) are written whole and hashed
  with SHA-256. An owned file whose hash no longer matches, or an unowned file
  at that path that differs from what we would write, stops the operation
  with the full list of paths. An unowned file that is already byte-identical
  is adopted. There is no `--force` in v1. Customisations belong in separately
  named files the installer never owns.
- **Shared files** are merged, never replaced. Settings (JSON): each added
  allow/deny entry, env key, plugin entry and marketplace is recorded and
  removed with the record that added it, nothing else. rig-crew writes nothing
  in `AGENTS.md` or `~/.codex`.
- **Writes are guarded.** An install takes an exclusive lock file in the
  scope, refuses symlinks and junctions on every path it touches, re-checks the
  manifest and each target under the lock, writes atomically, and rolls back
  everything it wrote if any write fails.
- **Idempotent.** A second identical run changes nothing and says so.
- **No tokens.** rig-crew never reads or writes credentials. `rig login` and
  the tracker's own token setup stay the user's job.
- **Records per harness.** An activation is what `use` switches on for the home
  folder or a project, and `run` for one session. Each harness has its own
  record for the home folder and for each project, so Claude Code and Codex can
  be active side by side and are switched off one by one.
- **The mark.** Each skill folder that `use` copies for Codex holds a hidden
  file, `.rig-crew-copy`, that says rig-crew made it. If the record of such a
  copy is lost, the mark lets `run` keep the copy out of the session, and lets
  `use` and `status` name it.
- **A moved project.** `use` and `use --off` take over the record of a project
  folder that was moved, but only if the user's own list has the old folder and
  no record is left there. Otherwise they change nothing. They say what to
  clear by hand, or why the old folder could not be checked.

## rig integration

- **Workflow file.** The chosen workflow is copied to
  `~/.rig/workflows/<name>.json` (spec D1) whatever the level, and
  `RIG_WORKFLOW` is set to that absolute path in the harness's environment, with
  `RIG_ACTOR` as described under Packs and profiles. Codex has no such setting:
  `run` sets both, and otherwise the role's entry skill names them.
- **Shared workflow file.** Several scopes may use one workflow file. The
  workflow manifest in `~/.rig/workflows/` records which scopes reference it;
  it is overwritten only when unmodified and removed when the last one is gone.
  `use`, `run` and `install --role` also refuse to replace it with other content
  while something else uses it. They name each user, with the `use --off` or
  `uninstall` command that frees it where they know one. An activation may
  update the file when nothing else uses it.
- **Minimum rig.** `install`, `use` and `run` check `rig version` against the
  `minRig` of the packs. `solo` and the developer and tester packs need 0.6.0.
  The product-owner and tech-lead packs need the `minRig` in their `pack.json`,
  1.1.0 today.
- **Hooks may call rig.** rig releases `store.lock` before it runs a move's
  `enter:` hooks, so a workflow's hooks can run `rig tracker report`.

## Models

An agent carries a hint, `fast` or `strong`, never a model ID. Each harness
folder maps the hints to its current IDs (`harnesses/<h>/models.json`). A
user-owned `rig-crew-models.json` in the scope's harness directory (for Claude
Code, `.claude/rig-crew-models.json`), which the installer never writes, can pin a model per agent; `null`
means the harness's own default. Pins are resolved into the native field at
install time, so changing them needs a reinstall. A pack install reads the file
in the home folder.

## Boundaries that must not be crossed

- Only `internal/install` writes to disk, and only to paths the plan names.
- Only an adapter knows a harness's file formats. `cmd/` and `catalog` name no
  harness.
- Nothing in `pool/`, `packs/`, `profiles/` or `workflows/` names a harness.
  Everything harness-specific lives under `harnesses/<h>/`.
- Pack allow entries are plain words: lowercase letters, digits and hyphens,
  single spaces between words. `*` and `|` are refused at load. Wildcards are
  revisited when a pack needs one.
- No shipped pack's deny entry may overlap, by word prefix, an allow entry of
  another, because a deny at any level overrides another role's allow. A role's
  own prohibitions are expressed by leaving the command out of its allow list,
  so it prompts, and in its `RULES.md`. The test
  `TestDrift_DenyDoesNotOverlapAllow` enforces it.
- Every shipped role pack denies only `task finish`. A role's other limits are
  advice when the harness does not ask before a command, or does not enforce the
  lists at all. Two roles in one set also share their allow lists. A hook which
  knows the actor is the open follow-up.
- Re-applying a role converges on its plan: settings entries, keys, files and
  workflow references the role recorded earlier but no longer plans are
  removed, exactly as dropped owned files are.
- rig-crew never edits `~/.rig/config.json`; `rig config set` refuses the
  `workflow` key on purpose.

## Decisions worth knowing

- 2026-11-25 — One public repository, Apache-2.0, written fresh with the
  agent kit as a reference only (spec D3–D5).
- 2026-11-25 — Agent definitions native per harness, prompts and skills
  shared; rejected: one neutral agent schema with `x-<harness>` blocks (spec
  D7), which kiro-kit tried and abandoned.
- 2026-11-25 — Skills only, no separate commands; rejected: `pool/commands/`
  (spec D6), now deprecated or folded into skills by every target harness.
- 2026-11-25 — `--global | --project DIR` scopes, as in kiro-kit; rejected: a
  project-only default with user level opt-in (spec D9).
- 2026-11-25 — Workflow files under `~/.rig/workflows/` (spec D1); rejected: a
  project-local copy, which would leave rig run from a terminal on a different
  workflow.
- 2026-11-25 — Go, standard library only, like rig. Front matter is a flat
  `key: value` subset parsed in-house; rejected: a YAML dependency.
- 2026-11-25 — O2: no scheduled tracker sync; the README documents a cron
  line running `rig tracker refresh --all`, with `PATH` set in the crontab for
  `rig` and `gh` (task 10 Amendment A). O3: revisit `rig sync` when rig phase 4 ships. O5: Codex is checked
  when its adapter is planned. O6: a pool skill that follows an upstream
  closely gets its licence checked and a `NOTICE` line. O7: GitHub issues for
  the worked examples. O8: a separate binary, not a rig subcommand, in v1.
- 2026-11-25 — The loop docs and plan history stay untracked, as in rig.
- 2026-11-28 — Packs and profiles: a pack installs once, in the home folder,
  and profiles switch packs on for the user, a project or a session. Rejected:
  installing in a project (amended 2026-12-24), where a committed file could
  become part of a plugin that folder trust does not cover. The Claude Code
  spike (2026-12-24, version 2.1.354) chose: plugins switched on by writing
  settings only; marketplaces registered in the user settings, because project
  settings ignore one until the folder is trusted; `--settings` with every key
  on each session start; a SessionStart hook for `always` steering; and rules
  files with `paths:` for `paths` steering, which load only on a match. The
  build uses one marketplace per pack, not one for all, so each install and
  uninstall owns its own files and registration. The spike code is deleted; Git
  history holds it and its findings.
