# tech-lead

## What the role is

The tech lead adds the technical design to an item and returns user-facing
trade-offs to the product owner before handoff. The pack installs two skills
(`tech-shape`, `decision-record`), a rules file and the `rig` permissions it
needs. It installs no agents. It works under the `team-handoff` workflow and
acts as `tech-lead`. It does not create tasks, use the tracker or change code.

## Install

```
rig-crew install tech-lead
rig-crew use tech-lead --project <dir>
```

`install` stores the pack in your home folder and `use` switches it on. For
`use`, give exactly one of `--project <dir>` and `--global`. Add `--harness
<harness>` to both commands to choose a harness other than the default. Add
`--dry-run` to see the plan without writing anything. It needs rig 1.1.0 or
later.

The pack denies `rig task finish` and leaves `rig task move` out of its allow
list. A harness that enforces these lists refuses the first and asks before
each move. In any other harness they are advice only.

## A day with rig

1. `rig task show <item> --json`, `rig finding list <item> --status open` and
   `rig note list <item> --kind decision` show where the item stands.
2. `tech-shape` fills `approach`, `nfrs`, `risks`, `depends` and `size`, and
   `decision-record` writes down an agreed technical choice, with permission.
3. You record the proposed split as text in `task-split`, not as child tasks.
4. When a trade-off changes what users get, you add a `PRODUCT-DECISION`
   finding with `rig finding add` and move the item to `product_decision`.
5. With the tech lead's approval, you move the item to `ready` and give the
   implementer its slug. `ready` is not permission to start implementation.

## States and gates

The tech lead works on an item in `technical_design` of the `team-handoff`
workflow and moves it out of that state.

| From | To | Gate |
|---|---|---|
| product_brief | technical_design | `problem`, `audience`, `outcome`, `scope` and `acceptance` are set; the product owner's move |
| technical_design | product_decision | none |
| product_decision | technical_design | no open `PRODUCT-DECISION` finding, and the same five fields are set; the product owner's move |
| technical_design | ready | no open `PRODUCT-DECISION` finding, and the same five fields, `approach` and `task-split` are set |

`ready` is the final state. The tech lead never closes a `PRODUCT-DECISION`
finding.

## Solo mode

The pack does not run under `solo`. It lists only `team-handoff`. To pass a
ready item on, run this from the same Git repository:

```
rig-crew handoff --task <item>
```

It prints the item as JSON and changes nothing. It refuses an item that is not
`ready`, has an open finding or lacks one of the fields that `ready` needs.
