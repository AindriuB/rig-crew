---
name: ship-pr
description: Use when a task is verified to push its branch, open the pull request and wait for checks.
---
# Ship a pull request

Only for a task in `verified`. Anything else goes back through `loop-task`.

## Steps

1. Run `rig task show <task> --json`. Confirm the state is `verified` and read
   the branch and verified SHA from it. Confirm the branch head is that SHA;
   if it is not, the task has new commits and must be reviewed again.
2. Run `rig push <branch>`, with the branch from step 1, in a command of its
   own. Pass the branch, not the task name: rig reads a name without a slash as a
   task id. If rig refuses (exit 2), report it and stop; do not push another way.
3. Run `rig pr open --head <branch> --title '<title>' --body '<body>'`, with
   the branch from step 1 and a title that starts with the task id. The body says
   what changed and which acceptance criteria are met. Note the pull request number.
4. Run `rig task move <task> pr_open --pr <n> --actor developer`.
5. Wait for checks: run `rig pr wait <n>` and wait for it to finish. Do not
   poll with sleep loops. The wait can outlast a command's time limit, so start
   it in a way that the limit does not cut off. Read the result with
   `rig pr checks <n>`.
6. If checks are green at the verified SHA, run
   `rig task move <task> ci_green --sha <sha> --actor developer`.
7. If a check fails, read the log, record it with `rig finding add <task>
   --severity P2 --summary '<what failed>' --field by=developer --actor developer`,
   and move the task to `changes` with
   `rig task move <task> changes --actor developer`.

Merging is a human step. Never merge, and never force-push.
