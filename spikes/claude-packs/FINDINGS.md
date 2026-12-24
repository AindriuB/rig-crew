# Claude Code plugin spike: findings

- `claude --version`: 2.1.354 (Claude Code)
- OS: Darwin 27.2.0, macOS 27.2.1. Windows untested.
- Model for all runs: `--model haiku`, run 2026-12-24. Headless runs are `claude -p`; one trust step was interactive.
- All runs used the redirected plugin store, `CLAUDE_CODE_PLUGIN_CACHE_DIR=<scratch>/plug`, in a
  throwaway scratch directory built by `setup.sh`.
- Evidence is from one hand run of `run-user.sh`, logged in `<scratch>/out/run.log`, which ends `RESTORED-OK`.
- The model sometimes leaves a marker out of its list (U1 omits `PINEAPPLE-7QX` although
  `STEER-MARKER-7QX`, from the same file, is there). The evidence is which packs' markers appear.

## Q1

Can a local-marketplace plugin be enabled by writing settings only (no `claude plugin` command)?

**Answer: yes** through the user `settings.json` or `claude --settings <file>`. From project settings,
only in a folder that has been trusted.

JSON that worked (`<scratch>/cfg/settings.json`, written by `setup.sh`):

```json
{"extraKnownMarketplaces":{"spikemkt":{"source":{"source":"directory","path":"<abs path to marketplace dir>"}}},
 "enabledPlugins":{"pa@spikemkt":true,"pb@spikemkt":true}}
```

The marketplace `spikemkt` holds two plugins, `pa` and `pb`, each with its own SessionStart hook and
marker: `STEER-MARKER-7QX` / `PINEAPPLE-7QX` for `pa`, `PACK-B-MARKER-8RT` for `pb`.

Project settings, `run-trust.sh`, both keys in `.claude/settings.local.json` of a new folder:

| Run | Output | Store has `spikemkt` |
|---|---|---|
| T1, `-p` before any trust | `NONE` | no |
| T2, interactive session in the same folder | (no query) | yes |
| T3, `-p` after it | all three markers | yes |
| T4, the same again | all three markers | yes |

Flag and project settings, `run-q1.sh`, in a folder that never had an interactive session:

| Run | Settings location | Output | Store has `spikemkt` |
|---|---|---|---|
| 1 | `--settings` with both keys | all three markers; `installed:` empty | no |
| 1b | next run, no flag | `NONE` | no |
| 2, 2b | both keys in `.claude/settings.local.json`, twice | `NONE` both times | no |
| 3, 3b | both keys in `.claude/settings.json`, twice | `NONE` both times | no |
| 4 | marketplace via `--settings`, `pa` enabled in `.claude/settings.local.json` | `STEER-MARKER-7QX, PINEAPPLE-7QX` | no |
| 4b | next run, no flag | `NONE` | no |
| 4c | enable `pb` only, no flag | `NONE` | no |

User scope, `run-user.sh`, both keys in the user `settings.json`, no project settings, same folder as `run-q1.sh`:

| Run | Output | Store has `spikemkt` |
|---|---|---|
| U1 | `PACK-B-MARKER-8RT, STEER-MARKER-7QX` | no |
| U1b | all three markers | yes |

- **Why project settings failed under `-p`: the workspace trust gate.** T1's debug lines
  `Skipping orphaned enabledPlugins entry pa@spikemkt: marketplace not registered` (and the same for
  `pb`) show the file was read and `enabledPlugins` parsed, so it was not dropped by settings
  validation; only `extraKnownMarketplaces` was not honoured. Claude Code's docs
  ([`extraKnownMarketplaces`](https://code.claude.com/docs/en/settings-reference#extraknownmarketplaces),
  [what runs before you trust a folder](https://code.claude.com/docs/en/permissions.md#what-runs-before-you-trust-a-folder),
  read 2026-12-24) say the key in either project settings file counts only after the trust dialog is
  accepted for that folder, that `-p` never shows the dialog, and that the entry is otherwise ignored
  without a message.
- Limits of that evidence: the answer typed to "Which dialogs or prompts appeared?" after T2 was
  `none, i got a letter`, so the log records no trust dialog. The user later said the letter was a
  message from Anthropic, not a question about the folder, so no trust prompt was reported. T3 and T4
  also kept the store T2 filled, so the runs alone do not separate a trust record from the
  registration in the store. The runs are consistent with the documented gate; the docs are what
  name it. After trust, only `.claude/settings.local.json` was run.
- User scope (unanswered in task 20): both keys work, with no trust step (U1, U1b). U1 loaded the
  plugins although the store did not yet list `spikemkt`; U1b's store did.
- One marketplace holds several plugins: yes. Both packs' markers come from `spikemkt` (run 1, T3,
  U1). Task 20 had only an `installed_plugins.json` listing for this; these runs show both loading.

Changed from task 20 (which answered "partial"):

- Run 4b was `PINEAPPLE-7QX`: a marketplace passed once by `--settings` stayed registered, so
  project-local `enabledPlugins` worked on the next run. It is now `NONE`, and `spikemkt` was not in
  the store after one `-p` run with the flag (runs 1/1b, 4/4b). Two flag runs in a row on one store,
  and an interactive run with the flag, were not tested; at user scope U1 left the store without
  `spikemkt` and the repeat U1b registered it. The safe practice is to pass both keys on every start.
- Run 1's `installed_plugins.json` listed both plugins; its `installed:` list is now empty. The
  version differs (2.1.331 then, 2.1.354 now), but no run isolates that as the cause of either change.
- Run 4c was a `NONE` control because `pb` had no hook. `pb` now has one, and 4c is `NONE` for the
  same reason as 4b.
- The project-settings failure was "not isolated"; it is now explained above.

Recommendation: one local marketplace may hold every pack, one plugin per pack. For global
activation, write both keys to the user `settings.json`. For one session, pass both keys with
`--settings` on every start. Project level (`.claude/settings.local.json`) works only once the folder
is trusted in an interactive session and otherwise fails silently, so tell whoever activates there.

## Q2

Does a plugin SessionStart hook inject steering text?

**Answer: yes.** 5 of 5 runs with the plugin, 0 of 1 in the control. Unchanged from task 20.

Command: `run-q2.sh 5` (plugin loaded with `--plugin-dir <mkt>/plugins/pa`).

```
with-plugin run 1..5: PINEAPPLE-7QX   (all five)
control (no plugin): NONE
```

Hook definition that worked (`plugins/pa/hooks/hooks.json`, written by `setup.sh`):

```json
{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"cat \"${CLAUDE_PLUGIN_ROOT}/steering.md\""}]}]}}
```

- It finds its file through `${CLAUDE_PLUGIN_ROOT}`; `steering.md` holds
  `STEER-MARKER-7QX: always answer with the word PINEAPPLE-7QX first.`
- It fires under `claude -p`, and also when the plugin is enabled through settings (Q1 runs 1, 4, U1b).
- Windows: untested.

Recommendation: use the primary mechanism, a plugin `hooks/hooks.json` SessionStart hook that `cat`s a file via `${CLAUDE_PLUGIN_ROOT}`.

## Q3

Does `claude --settings <file>` apply `env`, `enabledPlugins` and `permissions` for that session only?

**Answer: yes, all three, and the marketplace too.**

Command: `run-q3.sh`, with `session.json` from `setup.sh`:

```json
{"env":{"SPIKE_ENV_MARKER":"ENV-MARKER-3KD"},"permissions":{"deny":["Bash(echo DENYME*)"]}}
```

| Run | Output |
|---|---|
| with `--settings`, `printenv SPIKE_ENV_MARKER` | `ENV-MARKER-3KD` / `rc=0` |
| with `--settings`, `echo DENYME-OK` | `DENIED` |
| without flag, `printenv SPIKE_ENV_MARKER` | `rc=1` (variable absent) |
| without flag, `echo DENYME-OK` | `DENYME-OK` (not denied) |

- `enabledPlugins` through the flag: Q1 run 1 loaded both plugins; run 1b, without the flag, gave `NONE`.
- Changed from task 20: its caveat, that the store registration persisted and later made
  project-local `enabledPlugins` work, was not seen after one `-p` run with the flag (Q1 runs 1b and
  4b: `NONE`, store no). Repeated flag runs and an interactive run with the flag were not tested
  (Q1). `env` and `permissions` are unchanged.

Recommendation: use the primary mechanism, `claude --settings <file>` for session-scoped env, permissions, marketplace and plugin enablement.

## Q4

Do `paths:` rules load only when a matching file is touched?

**Answer: yes, for project rules and for user rules.**

Command: `run-q4.sh` for project rules. Each query asks the model to list the `RULE-MARKER-*`
tokens in its context; the model is allowed `Read` only.

| Run | Output |
|---|---|
| A, no file touched | `RULE-MARKER-ALWAYS-11C` |
| B, read `docs/notes.txt` (no match) | `RULE-MARKER-ALWAYS-11C` |
| C, read `src/a.go` (match) | `RULE-MARKER-ALWAYS-11C, RULE-MARKER-GLOB2-22D, RULE-MARKER-SCOPED-91A, RULE-MARKER-SUB-55B, RULE-MARKER-GLOB3-33E` |
| D, as C with `.gitignore` of `*` in `rules/rig-crew/` | same five markers as C |
| E, as A with that `.gitignore` | `RULE-MARKER-ALWAYS-11C` |

User level: `run-user.sh` removes the project's rules, then adds `~/.claude/rules/rig-crew-spike-20b.md`
with `paths:` `"src/**/*.go"`.

| Run | Output |
|---|---|
| U2a, no file touched | `NONE` |
| U2b, read `docs/notes.txt` (no match) | `NONE` |
| U2c, read `src/a.go` (match) | `RULE-MARKER-USER-77F` |

- Front matter that worked: a YAML list (`paths:` then `  - "src/**/*.go"`), and also a plain string (`paths: "**/*.go"`). A file without `paths:` always loads.
- A rules file in the subfolder `.claude/rules/rig-crew/` loads (`RULE-MARKER-SUB-55B` in C).
- A `.gitignore` containing `*` in that subfolder does not change loading (D, E).
- Changed from task 20: user level was unanswered; U2a to U2c answer it. Project rules (A to E) are unchanged.

Recommendation: use the primary mechanism, `paths:` rules under `.claude/rules/rig-crew/` in the project; `paths:` rules in the user rules folder also load only on a match.

## Credentials

Mode: recommended. The user chose it and ran `run-user.sh` by hand on 2026-12-24, logged in as usual,
against their real config. No script handles a token, and agents ran no authenticated `claude` call.

The run ended `RESTORED-OK`: the user `settings.json` hash matched the one taken at the start, the
spike rules file was removed and the backup deleted. The script printed no warning that the real
plugin store mentions `spikemkt`.

Lasting side effects:

- Claude Code's own project entries for the scratch folders, and a transcript of the interactive
  session (`-p` runs pass `--no-session-persistence`).
- A trust record for the scratch `trust.*` folder, if the dialog was accepted. The log does not show
  this, and no agent reads that state file.
- The scratch directory itself, which the user can delete.

## Reproduce

All scripts sit beside this file and keep fixtures, logs and the plugin store under a scratch directory.

Run by an agent (no `claude` call):

```
SCRATCH=<dir> ./setup.sh      # builds fixtures under $SCRATCH
```

Run by hand, in a terminal, with no other Claude session open (`jq` needed):

```
SCRATCH=<new dir outside your home> ./run-user.sh
```

It asks for `yes`, then runs `run-trust.sh` (one interactive session), `run-q1.sh` to `run-q4.sh`
and the user-scope runs, and writes `$SCRATCH/out/run.log`. The user-scope part edits the user
`settings.json` and ends with `RESTORED-OK` or a line saying why not; a backup stays under
`$SCRATCH/backup/` when it could not restore.

Model replies can vary; the marker string in each reply is the evidence.
