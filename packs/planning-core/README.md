# planning-core

## What it is

A capability pack shared by the planning roles. It has four skills
(`shape-item`, `breakdown`, `push-tree`, `research`) and one steering file,
`item-contract.md`, loaded on demand: the fields of a work item, the team
settings and how the two roles share an item. It has no actor and no workflow,
and it grants and denies no `rig` commands.

## How a role pack gets it

A role pack names it in its `pack.json`:

```json
"requires": ["planning-core"]
```

No shipped pack does so yet.

## Team setup

Commit a file named `rig-crew-planning.json` at the project root. Every key is
optional, so write only what differs from the defaults. For example, a team
that estimates in days and breaks items down after commitment writes

```json
{
  "estimate": "days",
  "breakdown": "after"
}
```

| Key | Default | Meaning |
|---|---|---|
| `levels` | `["feature", "task"]` | level names, from the top down |
| `kinds` | `["feature", "bug", "spike", "enabler", "chore"]` | the values `kind` may take |
| `estimate` | `"none"` | `none`, or the name of the unit `size` uses |
| `breakdown` | `"before"` | break items down `before` or `after` commitment |
| `decisions` | see below | `format`, `dir` and `when` for decision records |

The `decisions` default is format `adr`, dir `docs/decisions`, and when "the
choice is hard to reverse or crosses a component boundary".
