# Codex planning to Claude delivery

This pilot keeps planning in Codex and implementation in the existing Claude
Kit. Product Owner can cover business analysis; there is no separate BA role.
Both planning sessions work on one Rig item. `ready` means the agreed brief
can be handed over, not that anyone is authorised to start work.

## Set up the pilot

Use two linked worktrees in one **scratch repository**. They share Rig's Git
refs; two clones with the same remote do not share the live store.
Install both role packs once, in your home folder:

```sh
rig-crew install product-owner tech-lead --harness codex
```

Then run `use` once for each worktree, with that worktree's role. The skill
copies are ignored by Git, so a worktree does not get them from another one:

```sh
rig-crew use product-owner --project /path/to/product --harness codex
rig-crew use tech-lead --project /path/to/tech --harness codex
```

If a rig-crew from before `install --role` became a short form of `install` and
`use` installed a role in either worktree, remove that role first, or `use`
refuses:

```sh
rig-crew uninstall --role product-owner --harness codex --project /path/to/product
rig-crew uninstall --role tech-lead --harness codex --project /path/to/tech
```

Run only the line for a worktree that has such a role, because the other line
switches off the role that `use` made active there. `use` prints the exact
command to run, also for a role that was installed with `--global`.

Open `codex` in each worktree. It gets the role when you name the entry skill:
`$rig-crew-product-owner` or `$rig-crew-tech-lead`. Each skill sets its Rig
environment per command; it does not change the default workflow in the
repository or Claude. If one person wears both hats, they can use both
sessions. Keep roles in separate worktrees so the active role is unambiguous.

### Start a session with `run`

Instead of opening `codex` and naming the entry skill, you can have `rig-crew`
start it. Run `use` first, as above, then in each worktree:

```sh
rig-crew run --profile product-owner --harness codex --replace-instructions -- codex
rig-crew run --profile tech-lead --harness codex --replace-instructions -- codex
```

`run` gives that one session the role's rules as its developer instructions,
sets `RIG_ACTOR` and `RIG_WORKFLOW` for its shell commands, and switches off
skills that `use` copied but this session should not see, the entry skill among
them. Your config files are not changed.

- `--replace-instructions` lets the session's `developer_instructions` take the
  place of any you have set yourself, for that session only. `run` asks for the
  flag every time, whether or not you have any.
- `run` starts new sessions only, and refuses `resume`, `fork`, `queue` and
  `agents`. A new session picks the work up from rig. Do not switch to an older
  conversation with `/resume` inside Codex: `run` cannot stop that, and the
  conversation may belong to another role or worktree.
- The session is told to check the actor variables before it first writes to
  rig. That check is advice to the model, and rig accepts whatever actor it is
  given.
- A session opened in the Codex desktop app gets no role, steering or recorded
  actor from `rig-crew`, though it can see the skills `use` copied.

Before it starts Codex, `run` looks in your Codex config for two things that
would undo part of the session: an environment include filter that drops
`RIG_ACTOR` or `RIG_WORKFLOW`, and a session skill you have switched off. It
reads `config.toml` in `CODEX_HOME` if that is inside your home folder, the
`--profile` file you select, and each `.codex/config.toml` from the session's
folder up to the repository root (for the filter only). It only warns. It is a
search for a few keys, not a TOML reader, and it does not read system or managed
config, so silence does not prove that your config is clear of both. A file
it cannot read, or a key in a form it cannot read, is reported as not checked.

To switch the roles off when the pilot is over:

```sh
rig-crew use --off --project /path/to/product --harness codex
rig-crew use --off --project /path/to/tech --harness codex
```

After you move or rename a project folder, run `use` in the new place, or
`use --off` there. `rig-crew` takes the record over when your own list of
projects has the old folder and no record is left in it. Otherwise, as for a
copy of a project that still has its record, both commands change nothing and
say what to clear by hand.

Run `use --off` in a project before `git clean` there, then run `use` again
afterwards. `git clean` removes `rig-crew`'s record and leaves the skill copies,
which Git ignores. If you forgot, `run` switches off the copies that no record
it reads lists and names the folder they are in, or stops and says why. `use`
and `use --off` there list those copies and exit 1: move each listed folder out
of `.agents/skills`, or delete it if nothing of yours is in it, then run `use`
again.

## One support ticket

1. A human creates the shared item. From either planning worktree:
   ```sh
   RIG_WORKFLOW="$HOME/.rig/workflows/team-handoff.json" \
     rig task new --slug reconciliation-export --title "Export reconciliation exceptions" --actor product-owner
   ```
2. Product scopes the CSV to the selected overnight run and excludes email.
   Initially, download starts on click. Confirm the brief and hand it to Tech.
3. Tech finds synchronous generation may time out. Record a blocking
   `PRODUCT-DECISION` asking whether a background CSV is acceptable and return
   the same item. A fresh session can see the finding. Even with a draft
   approach and split, Rig refuses Ready while the finding is open.
4. Product approves background generation only if users can tell when the
   file is ready. Update acceptance, record the decision and rationale, close
   the finding and return the item. Tech reads that decision, updates the
   design and splits generation from retrieval. Confirm and move it to Ready.

## Pick the work up in Claude Code

Keep the existing Claude Kit installed and leave its `RIG_WORKFLOW` alone.
From Claude, with the freshly built `rig-crew` on PATH, run the read-only export:

```sh
rig-crew handoff --task reconciliation-export --repo /path/to/product
```

Give the JSON to the existing design/planning intake as an approved brief.
Have Claude keep the source slug in the implementation spec so decisions can
be traced back. Review the proposed spec and tasks under Claude Kit's normal
approvals. Nothing moves the planning item into `kit-loop`, creates delivery
tasks or starts a worker automatically. If planning changes, re-read the
source before approving implementation.

Rig checks required fields and open decisions on transitions. Role skills
govern who may decide and how to ask about overlapping edits. Actor labels
are attribution, not an access boundary. Crew does not install Codex command
denials, enforce per-field roles, or compare-and-swap a reviewed field value.
Neither planning role is authorised to start work. Do not treat
`rig task start` called outside this pilot as a planning gate.

## Replay

Run `bash testdata/team-handoff.sh` from the Crew checkout with Rig 1.1.0 or
later on PATH. Set `DELIVERY_WORKFLOW` to an absolute path to test the receiving
side against a different workflow definition. The replay checks what `install`,
`use` and `use --off` leave behind, what Rig enforces, and what the Claude
intake can read. It does not run either model or test their adherence to role
instructions.
