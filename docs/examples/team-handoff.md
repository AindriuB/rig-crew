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

If you set up either worktree with the older `--role` form of `install`, remove
that role first, or `use` refuses:

```sh
rig-crew uninstall --role product-owner --harness codex --project /path/to/product
rig-crew uninstall --role tech-lead --harness codex --project /path/to/tech
```

Open `codex` in each worktree. It gets the role when you name the entry skill:
`$rig-crew-product-owner` or `$rig-crew-tech-lead`. Each skill sets its Rig
environment per command; it does not change the default workflow in the
repository or Claude. If one person wears both hats, they can use both
sessions. Keep roles in separate worktrees so the active role is unambiguous.

To switch the roles off when the pilot is over:

```sh
rig-crew use --off --project /path/to/product --harness codex
rig-crew use --off --project /path/to/tech --harness codex
```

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
