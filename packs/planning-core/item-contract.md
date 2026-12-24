# Item contract

The fields each work item carries, held as rig task fields.

| Field | rig type | Inputs | Meaning |
|---|---|---|---|
| `needs` | enum `product`, `tech`, `both` | shared | which inputs the item needs before planned |
| `kind` | string | shared | one of the team settings `kinds` |
| parent | rig parent link (`rig task parent`) | shared | the item above this one |
| `problem` | text | product | the problem or need |
| `source` | string | product | where the need came from: a link, a person or an issue key |
| `audience` | text | product | who it is for |
| `outcome` | text | product | the outcome or success measure, and how it is observed |
| `scope` | text | product | what is in scope |
| `non-goals` | text | product | what is out of scope |
| `acceptance` | list | product | testable acceptance criteria |
| `priority` | string | product | the priority |
| `rationale` | text | product | why that priority: value and risk |
| `approach` | text | tech | an approach note, or a link to a decision record |
| `nfrs` | list | tech | the applicable non-functional requirements |
| `risks` | list | tech | each risk or unknown, closed by a spike (its slug) or `accepted` |
| `depends` | tasks | tech | dependencies |
| `size` | string | tech | size in the team's unit; empty when the unit is `none` |

Pass each list field as a JSON array. A plain value is one item, and rig before
1.3 splits it at commas:

```
rig task set <task> --field acceptance='["criterion one","criterion two"]' --actor <role>
```

## Team settings

The committed file `rig-crew-planning.json` at the project root. Every key is
optional; the defaults are

```json
{
  "levels": ["feature", "task"],
  "kinds": ["feature", "bug", "spike", "enabler", "chore"],
  "estimate": "none",
  "breakdown": "before",
  "decisions": { "format": "adr", "dir": "docs/decisions", "when": "the choice is hard to reverse or crosses a component boundary" }
}
```

`breakdown` is `before` or `after` commitment (the intake to planned move).
`estimate` is `none` or the unit's name.

## Coordination

Whoever creates an item drafts it. The other role, `product-owner` or
`tech-lead`, enriches it when `needs` says so. Either role moves it to planned
once its needed inputs are in and the user says so.

Readiness is guidance: never refuse an item because a contract field is empty.
Say what is missing and let the user decide. Gates that the workflow itself
sets on a move still apply.
