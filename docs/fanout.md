# Evaluating one build on several builders

Status: design for a work-in-progress change. Nothing below is implemented yet.

## Goal

Let one build use more than one builder when a single builder runs out of memory, without changing results. A build starts on one builder ("collapsed") and fans out only when its memory budget calls for it. There is no switch: fan-out is part of the system and driven by resources.

## What earlier changes provide

- **Units.** Keys of the frontier types are never nested into other keys' graphlets. A parent depends on a unit only through the unit's key and value.
- **Whole-input entries.** Each unit has a deep entry whose cut is the overridden keys, so a unit that any builder finished under the same inputs is found with one tag resolve.
- **First value wins for impure keys.** Storage keeps the oldest value of an impure key (action results, downloads, fetched repos, module extension repos) and returns the value it kept. Impure keys sit in the `source` tier, so every entry above them is keyed by their values, and entries derived from different values never mix. A build that loses a race with a different outcome restarts; keys never change in place.

## Roles

- **Coordinator.** One per build. It evaluates the requested keys, keeps the table of units in flight, and waits. It is the only party that waits, so a finite pool of builders cannot deadlock.
- **Evaluators.** A task evaluates what it can and ends with either "done" or "needs these unit keys". Its progress is in the cache, so running it again costs only lookups.
- **Sessions.** A builder keeps evaluated state for a build across its tasks, within a memory budget, so it walks the lower tiers once per build instead of once per task.

## One value per key within a build

Tasks resolve impure keys as a single builder does. Every task reports the impure (tag, reference) pairs its run used. The coordinator collects these reports and checks each run's pairs before accepting its work. Under first value wins, builders of one build almost always resolve the same winner; a conflict needs a value to be displaced during the build. On a conflict with the same outcome (same status code, exit code and outputs), nothing happens. On a conflict with a different outcome, the coordinator rewinds.

TODO: if rewinds turn out to be costly, hand the coordinator's map of pairs to every task, so that tasks never resolve a key the build already has.

## Rewind

Coarse, per run: the coordinator marks the units completed by the runs that used the replaced pair as not done, and dispatches them again. Running tasks are not cancelled; their results are checked when they arrive. Only consumers of the lost value are recomputed; everything else is found in the cache. With one builder this is the same as the single-builder restart.

TODO: measure rewound against recomputed units, and make rewinds finer if needed.

TODO: propagate a conflict (tag, winning reference) to all running tasks of the build, so that a task that used the lost value restarts at once instead of finishing work that will be discarded.

## Schema and protocol

- `Action.fan_out`: the build identifier, for tasks of a fanned-out build.
- `Result.needed_keys`: the unit keys a task needs before it can finish.
- The impure (tag, reference) pairs a run used, in the task result.
- One progress counter for rewound units.
- A builder configuration message for the memory budget.

## Planned commits

1. Instrumentation: peak heap per key, blocked keys, keys per type.
2. Depth-first admission within one builder.
3. Stubs: drop evaluated state after upload.
4.–7. Groundwork without behaviour change: task results with needed keys, the coordinator role, routing of unit keys.
8. Collapsed mode with escalation on the memory budget.
9. Reports of used impure pairs and the coordinator's check and rewind.
10.–11. Sessions with a memory budget.

Each commit builds and passes the tests on its own. Commits 1–3 also help a single builder.

## Not covered

Routing by key for builder affinity, query units, delegation of source-tier units, and a delegated root key.
