# packs

One folder per pack, holding a `pack.json`, the steering files it names and
optional pack-local skills under `skills/<name>/SKILL.md`. A pack lists the
agents, skills and workflows it uses and the `rig` commands its agents may run.
A role pack carries an `actor`; a capability pack carries none. `requires` names
capability packs a pack builds on.

`rig-crew install <pack>` puts a pack in your home folder, switched off. A
profile is a named list of packs, and may name a workflow; `rig-crew use
<profile>` and `rig-crew run --profile <profile>` switch its packs on. The
shipped profiles are in `profiles/`; `rig-crew profile new` makes your own, in
`~/.rig-crew/profiles/`. `rig-crew pack add <dir>` adds a pack of your own.
