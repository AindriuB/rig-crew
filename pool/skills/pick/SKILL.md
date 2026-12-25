---
name: pick
description: Use to choose the next task for the agent to work on and start it.
---
# Pick the next task

Choose one task, read it, start it.

## Steps

1. Run `rig next --who agent --json` to list what an agent can act on now. If
   the user named a task, skip to step 3.
2. Choose by this order: a task in `changes` (it has open findings), then one
   in `planned`. Among equals, take the first rig lists, since it already
   orders by dependency. If nothing is listed, run `rig status` and report why,
   rather than inventing work.
3. Run `rig task show <task> --json`. Read the state, the `Owns` list, the
   acceptance criteria and the dependencies. If the state is `intake`, do not
   start work or create a worktree. Tell the user the item is still in intake,
   name what is missing from the brief if that output makes it obvious, such as
   no acceptance criteria or no `Owns`, and ask whether to move it to `planned`.
   Only on a yes, run `rig task move <task> planned --actor developer`
   and carry on, even if fields are empty. Otherwise stop. If a dependency is
   not merged, pick another task or report the block.
4. Run `rig context <task>` for the brief: the task's body, open findings, notes
   and the files under `Owns`. If the body names a spec or task file, read that
   too; most tasks have none.
5. Read the branch from `rig task show <task> --json`. In `rig status --json`,
   the `worktrees` entry whose `branch` is that branch gives its `path`; reuse
   it. Only if there is none, run `rig task start <slug> --json` and read the
   branch, worktree and base from its output. Work in that worktree, never in
   the main checkout.

Name a task by slug first and id second when you speak to the user. Never
compute a branch name; rig reports the one in use.

If you run `rig task start` and it exits non-zero, stop and report it. Do not fall back to the main checkout.
