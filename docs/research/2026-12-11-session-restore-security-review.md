# Security review: session restore (Task 6 floor)

Threat model: ADR-0046 cooperative model for guards (docs/adr/0046-guards-stop-accidents-not-adversaries.md @ cadence-ecosystem), per the brief; full review for label/payload -> argv/cwd paths and hook wiring. forgectl has no THREAT_MODEL.md or CLAUDE.md at origin/main. Assumed here: any same-user hc client can write labels; same-user env and files are out of scope.

Heads reviewed: forgectl feat/session-restore @ 5b60163c1d8a0d1f309263dacd6f79c1499268b7; herdr-app held-close @ cf1a7a9a; pi-extensions restore-mark (PR #412); dotfiles-core 7d491a9; ~/.dotfiles uncommitted update-all.

Verdict: 0 Critical, 2 Important, 5 Nit. Nothing reaches a shell or an unvalidated argv/cwd.

## Important

### I1. restore applies a plan computed before the lock: two runs can launch the same session twice

- Where: forgectl internal/cli/resume_restore.go:174 (restore.Plan, live/in-flight state read) runs before the picker; restore.Lock at :222; restore.Apply at :232 uses the old rows with no re-check.
- Failure: run A and run B are both open in the picker. A confirms, takes the lock, launches, confirms, labels the old terminals restored, clears its markers and releases the lock (about 5-8 s). B confirms afterwards. The lock is free, and B's plan predates A's markers and A's new live terminals, so B launches every session again. Two Claude/Codex processes then write one transcript: the plan's "duplicate that corrupts a transcript" outcome. claudeRestoreLaunch's s.Live check also runs only at plan time. No test covers concurrent or stale runs.
- Fix: after restore.Lock succeeds, collect again and re-run Plan (markers included), then apply only the chosen keys that are still ActionRestore; report the others as skipped-live. Add a test where a second Apply follows a completed first one with the stale rows.

### I2. A nested harness in the same hc terminal overwrites the terminal's session labels

- Path: HC_TERMINAL_ID is inherited by any child process. A claude -p (or pi/codex) run from inside a Codex/Pi/agy terminal fires its own SessionStart/Stop hook with its own session_id, reaches resume_mark.go:122 / :64, and hcadapter Mark (mark.go) sets agent.kind/agent.session on the parent's terminal. The parent's next mark puts it back only at its next turn; its stamp is keyed per harness+session, so it is not suppressed.
- Failure: the terminal is killed or the core restarts between the two marks. Restore then sees kind=claude with the nested session. That session's Claude record has the same cwd, so the row passes every check and resumes the throwaway nested conversation. The real Codex/Pi session is never offered. For Claude terminals, herdr's transcript_path takes precedence, so they are mostly unaffected. Argv stays inside the fixed table: this is an integrity problem, not code execution.
- Fix: in mark, label only when the terminal's foreground program is this harness (one hc get, which fits the 1 s budget), or skip when the caller is a print/SDK session (Claude Code's entrypoint env). forgectl's own launches already strip HC_TERMINAL_*; document that agent shells do not.

## Nit

- N1. Audit actor misattributes non-Claude agents: resume_restore.go:580 knows only CLAUDE_CODE_SESSION_ID. A Codex or Pi agent running restore --yes is logged as "operator". Fix: reuse the CODEX_*/pi markers the desk refusal list already reads.
- N2. wire owns any hook whose command contains " resume mark --harness <h>" (resume_wire.go:409, :448). A user's compound hook (`foo && forgectl resume mark --harness claude ...`) is deleted whole, including foo. Fix: match only commands that equal <quoted path> + the exact args, or that start with a forgectl path followed by the args.
- N3. Hook exit code on version skew: a forgectl that rejects a flag exits 2 (root SetFlagErrorFunc, exitUsage=2). On Claude Code's Stop hook, exit 2 blocks the stop and loops the model on the stderr. Reachable only if the binary on the hook path goes older. Fix: make the hook command fail open, or have the root map flag errors under resume mark to exit 0.
- N4. herdr-app held close, undo order: close tab t2 of s1 (hold A), then close s1 (hold B), then reopen A. A recreates space id s1. Reopening B is then refused ("space is open again", src/fork/held_close.rs:210), and B's terminals are ended at its deadline. Reopening B first works. Fix: when the space id is back, merge B's tabs into it instead of refusing.
- N5. agy statusline (dotfiles-core gemini/antigravity-cli/statusline.sh:45): mark_now comes from EPOCHSECONDS, an ordinary env var on macOS bash 3.2, and reaches $(( )) without the ^[0-9]+$ check that mark_prev gets. Outside the threat model (needs control of agy's own env); validate mark_now the same way for consistency.

## Answers to the brief's questions

1. Label/payload -> argv/cwd/shell: held. Session ids must pass ValidHarnessSession (canonical lowercase UUID) before mark labels, marker file names, and HarnessArgv. Argv is a fixed table with an absolute binary (restore/argv.go), and Claude goes through launch.ResumeArgs. The Claude row must match a resume.Scan record whose cwd equals the hc cwd. CheckCwd checks the path is absolute, filepath.Clean-stable, printable, an existing directory owned by the user, and under restore_roots, with symlinks on both sides resolved (restore/cwd.go). Space/tab names pass cleanName and are JSON-encoded. herdr-app gets argv as a JSON array and runs it as "$@" positional parameters (herdr-app src/window.rs unix_agent_argv), so no element is shell-parsed. The Code Mode prefix is /usr/bin/env + a constant NAME=1 + the absolute claude path. hc label calls use EndOfOptions and validated address/values. Hook stdin is capped at 1 MiB, and only session_id/reason are read.
2. Permission mode: acceptable. resume clears AllowDanger only off a TTY, because claude then runs as --print (forgectl#899). A restored claude runs in a new herdr terminal with a TTY, so the launch profile is exactly what a fresh interactive launch gets, and the old session's mode is not carried. --allow-dangerously-skip-permissions makes bypass reachable, not active. Disclosure is enough: the picker label, the --dry-run "mode ... (bypass reachable)" line, and --json permission_mode all show it.
3. resume wire: path quoted by shellQuote (single-quote escaping, control characters refused). Lstat refuses a symlink or non-regular file. Temp file + rename in the same directory, mode kept, and the file is re-read and compared before the rename (residual TOCTOU window accepted). Other hooks and keys keep their raw bytes and order. Idempotent through exact entry match. Only N2 and N3 above.
4. herdr-app held close: no new adoption path. Held terminals were already reachable by any same-user hc client. They are hidden from parked only while listed, and reappear there once the hold record is gone. Expiry ends only addresses still labelled herdr.held=<id> with no pane. Script/agent closes and confirmed:true closes still kill at once. Undo cannot land in the wrong space (ids are unique, and reuse is refused), apart from N4. held.json holds layout, labels and the program basename, no env. Nothing in the diff reads the core's terminals.json (grepped the diff).
5. Locking/audit: concurrent --yes runs are covered by the non-blocking flock. Picker-delayed runs are not (I1). Audit lines hold run id, UTC time, host, actor, harness, session, action, reason (herdr-app error text escaped and capped at 200), space/tab/terminal ids, and no secrets. The file is 0600 with O_NOFOLLOW. Same-user tampering is out of scope.
6. agy status line: the stamp is shape-checked (^[0-9a-f-]{36} [0-9]+$) before arithmetic, so no injection comes from the stamp file. The only unchecked arithmetic operand is env-sourced (N5). The payload regex only rate-limits; forgectl re-decodes and re-validates session_id. Pi spawns forgectl with an argv array after a UUID check. update-all quotes nothing user-controlled.

## Lead (low confidence, correctness)

ResetToShell treats any live [shell, "-l"] terminal with labels as "restarted". If hc starts a plain new terminal with the same argv, a shell where codex/pi/agy ran and exited normally keeps its labels. Those harnesses never mark ended, so restore offers the session and pre-selects it when it is under 24 h. To confirm: compare hc get argv of a fresh plain terminal with a reset one.

## Checks run

- go test ./internal/resume/restore/ ./internal/surface/hcadapter/ ./internal/surface/herdrapp/ (HOME and TMPDIR set to a scratch dir): ok.
- gitleaks stdin over the forgectl diff: no leaks found.
- Grepped the herdr-app diff for terminals.json and env: nothing new reads either.
- No execution probes were run.
