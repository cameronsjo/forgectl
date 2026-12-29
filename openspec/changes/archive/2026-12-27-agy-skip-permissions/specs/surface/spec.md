## MODIFIED Requirements

### Requirement: Interactive surface launch supports agy and yolo
`forgectl surface launch` SHALL accept `--harness agy`, `--yolo`, and `--agy-skip-permissions` on interactive launches, admitting `FORGECTL_AGY_BIN` and `agy_binary_path` sources and stamping `agent.kind=agy` on `hc` terminals. `--yolo`, `--agy-skip-permissions`, and worker `--harness agy` MUST be refused on `--worktree`, `--read-only`, and `--brief` launches before creating anything.

#### Scenario: Interactive agy launch with yolo
- **WHEN** `allow_danger = true` and the operator runs `forgectl surface launch . --surface hc --harness agy --yolo --dry-run`
- **THEN** the preview succeeds with `harness=agy`

#### Scenario: Interactive agy launch with agy-skip-permissions
- **WHEN** `allow_danger = true` and the operator runs `forgectl surface launch . --surface hc --harness agy --agy-skip-permissions --dry-run`
- **THEN** the preview succeeds with `harness=agy`

#### Scenario: Worker launch refuses agy before creating anything
- **WHEN** the operator runs `forgectl surface launch . --surface hc --worktree feat/x --name x --harness agy`
- **THEN** the launch fails with `ErrWorkerPosture` and creates no worktree, ledger row, or terminal

#### Scenario: Worker and handoff launches refuse yolo
- **WHEN** `--yolo` is passed with `--worktree`, `--read-only`, or `--brief`
- **THEN** the launch is refused before creating anything

#### Scenario: Worker and handoff launches refuse agy-skip-permissions
- **WHEN** `--agy-skip-permissions` is passed with `--worktree`, `--read-only`, or `--brief`
- **THEN** the launch is refused before creating anything
