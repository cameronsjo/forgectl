package pr

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// minReviewClaudeVersion is the oldest Claude Code the reviewer's settings
// document was measured against: the sandbox block, --setting-sources "", and
// disableAllHooks all verified live on 2.1.284. An older claude may not know
// a key the document relies on, and one it does not know is IGNORED, not
// rejected, so the acceptance check below cannot see it. Raise this when the
// document starts relying on a newer key; never lower it without re-measuring.
const minReviewClaudeVersion = "2.1.284"

// reviewAcceptanceTimeout bounds each claude invocation the dispatch-time
// checks make. `claude doctor` answers in about a second, offline included;
// a hang is a refusal, not a pass. A variable only so a test can shorten it.
var reviewAcceptanceTimeout = 60 * time.Second

// doctorInvalidHeading is the heading `claude doctor` lists rejected settings
// under. It is the only wording of doctor's this file relies on: the negative
// control refuses the dispatch if it is ever reworded, and the lines that
// frame a whole report are learned from the control's own report
// (readDoctorFrame).
const doctorInvalidHeading = "Invalid settings"

// doctorNegativeControl is a settings document every claude that validates
// settings at all must reject: a boolean given as a string. The acceptance
// check runs it first, so a claude whose doctor no longer reports rejections
// in the form this file reads (a reworded heading, a doctor that stopped
// validating --settings) refuses the dispatch instead of passing every
// document unread.
const doctorNegativeControl = `{"sandbox":{"enabled":"not-a-boolean"}}`

// errReviewSettingsRejected is wrapped by claudeAcceptsReviewSettings's
// error when the installed claude ran, printed a whole doctor report, and
// listed the document under "Invalid settings". Every other refusal (claude
// would not run, is too old, or printed a report the check cannot read)
// does not wrap it, so a caller can tell "claude rejects this document" from
// "the check could not be made" without reading claude's wording.
var errReviewSettingsRejected = errors.New("the installed claude rejects the reviewer's settings document")

// probeWaitDelay bounds how long a probe waits for claude's output pipe after
// claude exits or its deadline kills it. Without it, a descendant that
// inherited stdout holds the pipe open and the deadline stops bounding the
// call: Wait blocks until the descendant lets go. Same value and reason as
// internal/exec's pipeWaitDelay.
const probeWaitDelay = 500 * time.Millisecond

// claudeProbe runs bin with args in dir under env and returns its standard
// output. It is the seam the dispatch-time checks run claude through; tests
// swap it, and production runs the real binary.
var claudeProbe = runClaudeProbe

// runClaudeProbe runs one bounded claude invocation. The child gets a process
// group of its own, and the deadline kills the whole group, so a helper it
// forked cannot outlive the check; WaitDelay stops Wait from blocking on a
// pipe a descendant still holds. Stderr is left out: a warning printed there
// on every run would otherwise count as a line of doctor's report, and one
// carrying a pid or a time would make two whole reports look different.
func runClaudeProbe(ctx context.Context, bin, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, reviewAcceptanceTimeout)
	defer cancel()
	cmd := osexec.CommandContext(ctx, bin, args...) //nolint:gosec // G204: the claude binary launch.ClaudePath resolved, with arguments forgectl built
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = probeWaitDelay
	setProbeProcessGroup(cmd)
	out, err := cmd.Output()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(out), err
}

// probeEnv is the environment the checks run claude under: the one the review
// window will give it (base, with windowEnv's KEY=VALUE entries overlaid),
// minus every CLAUDECODE and CLAUDE_CODE_* variable, which belong to whatever
// Claude session invoked forgectl and must not steer the check, and with
// TMPDIR pointed into the check's own scratch directory, so the files claude
// writes there (the spilled --settings document among them) go when it does.
// Every variable in unset is dropped as well, as the window's `env -u` drops
// it (reviewRelocationEnv), so the check sees no value the reviewer will not.
func probeEnv(base, windowEnv []string, tmpDir string, unset ...string) []string {
	overlay := make(map[string]bool, len(windowEnv)+len(unset))
	for _, k := range unset {
		overlay[k] = true
	}
	for _, e := range windowEnv {
		key, _, _ := strings.Cut(e, "=")
		overlay[key] = true
	}
	out := make([]string, 0, len(base)+len(windowEnv)+1)
	for _, e := range base {
		key, _, _ := strings.Cut(e, "=")
		if overlay[key] || key == "TMPDIR" || key == "CLAUDECODE" || strings.HasPrefix(key, "CLAUDE_CODE_") {
			continue
		}
		out = append(out, e)
	}
	for _, e := range windowEnv {
		key, _, _ := strings.Cut(e, "=")
		if key == "TMPDIR" || key == "CLAUDECODE" || strings.HasPrefix(key, "CLAUDE_CODE_") {
			continue
		}
		out = append(out, e)
	}
	return append(out, "TMPDIR="+tmpDir)
}

// claudeAcceptsReviewSettings refuses unless the claude at claudePath will
// load settingsJSON, the reviewer's whole configuration, as written.
//
// It exists because Claude Code drops a --settings document that fails
// validation without a word in -p mode, and with it the permissions, the
// sandbox, and disableAllHooks: the reviewer then runs unconfined, in a
// detached window nobody reads. The vendored-schema test guards forgectl's
// own edits at build time; this guards the claude actually installed, which
// auto-updates. Two checks, both fail-closed:
//
//   - The version is at least minReviewClaudeVersion. An older claude ignores
//     keys it does not know, which no validation reports.
//   - `claude --setting-sources "" --settings <doc> doctor` lists nothing under
//     "Invalid settings". This validates the exact document, in the exact
//     form (the same settings file), the reviewer is given. It runs in an empty scratch directory
//     so no workspace file is read, and a known-bad document must be flagged
//     first, or the check could not see a rejection at all.
//
// Every claude invocation runs from dir with probeEnv: the review window's
// environment, minus the invoking Claude session's variables.
//
// Any failure to run, parse, or recognise either answer is a refusal. There
// is deliberately no path from here that dispatches without the sandbox.
func claudeAcceptsReviewSettings(ctx context.Context, claudePath, settingsJSON string, windowEnv, unset []string) error {
	dir, err := os.MkdirTemp("", "forgectl-review-settings-check-*")
	if err != nil {
		return fmt.Errorf("could not create a scratch directory to check claude's settings acceptance: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return fmt.Errorf("could not create a scratch directory to check claude's settings acceptance: %w", err)
	}
	p := probe{bin: claudePath, dir: dir, env: probeEnv(os.Environ(), windowEnv, tmp, unset...)}

	if err := p.meetsReviewVersion(ctx); err != nil {
		return err
	}
	control, err := p.doctor(ctx, doctorNegativeControl)
	if err != nil {
		return err
	}
	frame, err := readDoctorFrame(control)
	if err != nil {
		return err
	}
	report, err := p.doctor(ctx, settingsJSON)
	if err != nil {
		return err
	}
	rejected, detail, err := frame.rejection(report)
	if err != nil {
		return err
	}
	if rejected {
		return fmt.Errorf("%w, and would run the reviewer without its sandbox and permission rules: %s", errReviewSettingsRejected, detail)
	}
	return nil
}

// probe is one claude binary, run from dir under env.
type probe struct {
	bin, dir string
	env      []string
}

func (p probe) run(ctx context.Context, args ...string) (string, error) {
	return claudeProbe(ctx, p.bin, p.dir, p.env, args...)
}

// meetsReviewVersion refuses unless `<bin> --version` names a version at or
// above minReviewClaudeVersion.
func (p probe) meetsReviewVersion(ctx context.Context) error {
	floor, err := resume.ParseVersion(minReviewClaudeVersion)
	if err != nil {
		return fmt.Errorf("internal: minimum claude version %q: %w", minReviewClaudeVersion, err)
	}
	out, err := p.run(ctx, "--version")
	if err != nil {
		return fmt.Errorf("could not read the installed claude's version (`claude --version`: %w)", err)
	}
	// Output looks like "2.1.285 (Claude Code)".
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return errors.New("`claude --version` printed nothing, so the installed claude's version is unknown")
	}
	got, err := resume.ParseVersion(fields[0])
	if err != nil {
		return fmt.Errorf("`claude --version` printed %s, which names no version", termsafe.QuoteArgMax(fields[0], 80))
	}
	if got.Compare(floor) < 0 {
		return fmt.Errorf("the installed claude is %s, older than %s, the oldest version the reviewer's sandbox settings are verified on; update Claude Code",
			termsafe.SafeLineMax(fields[0], 40), minReviewClaudeVersion)
	}
	return nil
}

// doctor returns what `claude doctor` prints for doc, passed exactly as the
// reviewer receives it. Only managed settings load beside doc
// (--setting-sources ""), and an invalid managed file refusing the dispatch
// is the fail-closed reading.
func (p probe) doctor(ctx context.Context, doc string) (string, error) {
	out, err := p.run(ctx, "--setting-sources", reviewSettingSources, "--settings", doc, "doctor")
	if err != nil {
		return "", fmt.Errorf("`claude doctor` could not check the reviewer's settings: %w", err)
	}
	return out, nil
}

// doctorFrame is the first and last line of a whole `claude doctor` report,
// as the installed claude words them.
type doctorFrame struct {
	opening, closing string
}

// readDoctorFrame learns the frame from control, doctor's report on
// doctorNegativeControl, and refuses unless that report flags the document.
//
// The closing line must come after control's "Invalid settings" block and
// nowhere before it. Doctor prints its sections in a fixed order, so a later
// report that ends with the same line ran past the point where a rejection
// would be listed, however claude words that line, and one that stopped early
// cannot read as clean. Never pin the line itself: claude updates reword it.
func readDoctorFrame(control string) (doctorFrame, error) {
	before, after, flagged := strings.Cut(control, doctorInvalidHeading)
	if !flagged {
		return doctorFrame{}, errors.New("claude doctor did not flag a settings document it must reject, so it cannot confirm the reviewer's settings are accepted; " +
			"the reviewer is not started without that confirmation")
	}
	_, rest, _ := strings.Cut(after, "\n\n")
	closing := lastLine(rest)
	if closing == "" || strings.Contains(before, closing) {
		return doctorFrame{}, fmt.Errorf("`claude doctor` did not print a complete report on a settings document it must reject: "+
			"expected a closing line after its %q list; it cannot confirm the reviewer's settings are accepted", doctorInvalidHeading)
	}
	return doctorFrame{opening: firstLine(control), closing: closing}, nil
}

// rejection reports whether report lists anything under "Invalid settings",
// with the listed lines. An error means the report is not visibly whole: it
// does not open and close as the control's did. The error names the end that
// differs, not the line, which can carry the operator's environment (doctor
// prints ANTHROPIC_BASE_URL).
func (f doctorFrame) rejection(report string) (bool, string, error) {
	incomplete := ""
	switch {
	case firstLine(report) != f.opening:
		incomplete = "first"
	case lastLine(report) != f.closing:
		incomplete = "last"
	}
	if incomplete != "" {
		return false, "", fmt.Errorf("`claude doctor` did not print a complete report, so it cannot confirm the reviewer's settings are accepted: "+
			"its %s line differs from the one it printed for a known-bad settings document", incomplete)
	}
	_, after, found := strings.Cut(report, doctorInvalidHeading)
	if !found {
		return false, "", nil
	}
	block, _, _ := strings.Cut(after, "\n\n")
	return true, termsafe.SafeLineMax(strings.Join(strings.Fields(block), " "), 400), nil
}

// firstLine is the first non-blank line of out, trimmed.
func firstLine(out string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(line)
}

// lastLine is the last non-blank line of out, trimmed.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
