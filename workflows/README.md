# workflows

One `rig` workflow file per `<name>.json`, such as the team and solo loops. The
installer copies a workflow to where `rig` reads it; only its top-level `name`
is read here.

## solo

`solo` needs rig 0.6.0 or later.

New items start in `intake` and may move to `planned` at any time. Readiness is
guidance, not a gate.

Of the item contract fields below, only `outcome`, `scope`, `non-goals`,
`approach`, `nfrs` and `risks` appear in `rig context`.

| Field | Type |
|---|---|
| `needs` | enum: `product`, `tech`, `both` |
| `kind` | string |
| `problem` | text |
| `source` | string |
| `audience` | text |
| `outcome` | text |
| `scope` | text |
| `non-goals` | text |
| `priority` | string |
| `rationale` | text |
| `approach` | text |
| `nfrs` | list |
| `risks` | list |
| `size` | string |

`rig tracker push --tree` has two levels, `Feature` then `Task`. Other level
names need your own copy of `workflows/solo.json`, installed with
`rig-crew install --role <role> ... --from DIR`. `use` and `run` take no
`--from`.
