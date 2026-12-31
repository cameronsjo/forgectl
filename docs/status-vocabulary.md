# The shared status vocabulary

Every `--json` row that tracks a piece of work carries a `work` object beside its native `state`. The native state is what the store records and stays unchanged. `work` says the same thing in words shared by every surface: where the work stands, and while it is open, who owes the next step.

```json
"work": {"status": "blocked", "on": "operator", "reason": "failed: retry or drop"}
```

`work` is computed on read and never stored. The vocabulary and the desk mapping live in `internal/workstate`.

Today `work` is on each item of `desk status --json`, and `desk status NAME` prints it as `work_status`, `work_on` and `work_reason` lines.

## Fields

| Key | Always | Meaning |
| --- | --- | --- |
| `status` | yes | one of the statuses below |
| `on` | for `delivered` and `blocked` | who owes the next step |
| `reason` | no | a few words of why, free text; never parse it |
| `evidence` | for `resolved` | how forgectl knows the goal was met, such as `merged PR #41` or `exit 0` |

## Statuses

Open:

| `status` | Means |
| --- | --- |
| `queued` | accepted and not started; it waits only for capacity |
| `working` | an agent or process is acting on it now |
| `delivered` | the actor says it is finished and nobody has verified it; `on` names the verifier |
| `blocked` | it cannot move until the party `on` names acts |
| `stalled` | nobody is acting on it and nobody is named to: a lost desk run |

Ended:

| `status` | Means |
| --- | --- |
| `resolved` | the goal was met; `evidence` says how that is known |
| `dropped` | it ended on purpose without meeting its goal; `reason` says why |
| `expired` | a timeout ended it and nobody decided |

There is no `done`. A worker that reports, or a script that ran, is not finished until its outcome is known: a report is `delivered`, a script that exited non-zero is `blocked` on the operator.

## Who `on` names

| `on` | Means |
| --- | --- |
| `operator` | the person at the machine. The needs-you inbox is every row `on: operator`, plus every `stalled` row |
| `chief-of-staff` | the chief-of-staff session that asked for the work and verifies its report; nothing prints it today |
| `system` | forgectl or a service it retries by itself, such as herdr or GitHub; nothing prints it today |

## How native states map

Desk items:

| `state` | `work` |
| --- | --- |
| `waiting`, `refused` | `blocked` on `operator` |
| `held` | `queued`: it turns waiting on its own |
| `running` | `working` |
| `lost` | `stalled` |
| `done` | `resolved` with `exit 0` at exit 0; `blocked` on `operator` at any other exit, or with no exit recorded |
| `skipped` | `dropped` |

A done item that failed stays `blocked` until the operator reruns it or `desk prune` removes it.

## Adding a surface

Map the native state to `internal/workstate`'s words, in that package or in one beside the store that owns the state, print the result as `work` beside the native field, and add the table here. Keep the native field: callers parse it, and JSON shapes change only additively (ADR-0008).
