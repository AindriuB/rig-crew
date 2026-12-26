# tester

## What the role is

The tester checks a pull request. It installs three agents (`tester`,
`exploratory-tester`, `explorer`) and two skills (`pr-review`,
`verification-before-completion`), plus its rules, which are always loaded, and
the `rig` permissions it needs. It works under the `solo` workflow and acts as `tester`. It works from the
pull request, not from a task's stored state.

## Install

```
rig-crew install tester [--harness <harness>]
rig-crew use tester --project <dir> [--harness <harness>]
```

`install` puts the pack in your home folder. `use` switches it on, for one
project with `--project <dir>` or for your account with `--global`. Give both
commands the same harness, and add `--dry-run` to see what either would do
without writing. To have it for one session only, run
`rig-crew run --profile tester -- <command>` after `install`. The pack needs rig
0.6.0 or later. It lists agents, so a harness that takes only packs without
agents refuses it.

## A day with rig

1. `rig pr view` and `rig pr checks` show the head and what the forge reports.
2. `tester` runs the build and suites for that head and reports the minimal failing detail.
3. `exploratory-tester` uses the change as a person would and reports each defect with steps to reproduce.
4. In solo, `pr-review` records each finding with `rig finding add`.
5. `explorer` answers questions about the code. It only reads.

## States and gates

The tester moves no task. It only reads the pull request and records findings.
Its open `P1`, `P2`, `STYLE` and `SPEC` findings block the developer's move to
`reviewed` and the move from `ci_green` to `ready`, which in solo the person
makes. `P3` and `NOTE` do not block.

## Solo mode

In `solo` the tester has no review to post: `pr-review` adds each finding itself
with `rig finding add`, marked `by=tester`. The tester never moves a task, pushes
or opens a pull request.
