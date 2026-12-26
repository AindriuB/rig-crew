# product-owner

## What the role is

The product owner says what problem an item solves, for whom, how success is
seen, what is in scope and how it is accepted, and makes the business decisions
on it. The pack installs three skills (`discover`, `requirements`, `measure`),
a rules file and `rig` permissions. It works under the `team-handoff` workflow,
on one item shared with the tech lead, and acts as `product-owner`.

The permissions deny `rig task finish` and leave `rig task move` out of the
allow list, so a harness that enforces them asks you before each move. Some
harnesses do not enforce them.

## Install

```
rig-crew install product-owner [--harness <harness>]
rig-crew use product-owner --project <dir> [--harness <harness>]
```

`install` puts the pack in your home folder. `use` switches it on, for one
project with `--project <dir>` or for your account with `--global`. Give both
commands the same harness, and add `--dry-run` to see what either would do
without writing. It needs rig 1.1.0 or later. For how a session takes the role,
see the [team-handoff pilot](../../docs/examples/team-handoff.md).

## A day with rig

1. You create the item with `rig task new` in the `team-handoff` workflow.
2. `discover` writes the problem and the audience, `requirements` the scope and
   the acceptance criteria, and `measure` the outcome.
3. With your approval the item moves to `technical_design`.
4. When a `PRODUCT-DECISION` comes back, you see the options and their impact
   and choose. The choice and its reason are recorded on the item, the finding
   is closed and the item returns to `technical_design`.

## States and gates

The `team-handoff` workflow has these moves. `ready` is final.

| From | To | Moved by | Gate |
|---|---|---|---|
| product_brief | technical_design | product owner | `problem`, `audience`, `outcome`, `scope` and `acceptance` are set |
| technical_design | product_decision | tech lead | none |
| product_decision | technical_design | product owner | no open PRODUCT-DECISION finding; the five fields above are set |
| technical_design | ready | tech lead | no open PRODUCT-DECISION finding; the five fields above, `approach` and `task-split` are set |

The product owner does not change the technical fields, mark an item ready or
start implementation.

## Solo mode

This pack does not run under `solo`: it works only with `team-handoff`. To pass
a `ready` item on, run `rig-crew handoff --task <item> [--repo <dir>]`. It
prints the agreed brief and changes nothing in rig.
