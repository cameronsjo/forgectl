package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/doctor"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// doctorModule declares the ecosystem-health-check extension (ADR-0005): no
// config section of its own — every check reads a section another module
// already owns (bench, launch, update).
var doctorModule = module.Manifest{
	Name:      "doctor",
	Tier:      module.TierExtension,
	ConfigKey: "",
	New:       newDoctorCmd,
}

// newDoctorCmd builds `forgectl doctor` over the registry Deps.
func newDoctorCmd(deps module.Deps) *cobra.Command {
	return newDoctorCmdForDeps(doctor.NewDeps(deps.Cfg, deps.Runner), deps.Theme)
}

// newDoctorCmdForDeps builds the command over an already-constructed
// doctor.Deps — split out so tests can inject fakes (mirrors
// newUpdateCmdForClient) without going through the full module.Deps wiring.
func newDoctorCmdForDeps(d doctor.Deps, th theme.Theme) *cobra.Command {
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the workbench: claude, gh, config, bench, forgectl",
		Long: `doctor is forgectl's ecosystem health check. It orchestrates the checks
each domain already knows how to make — it never reimplements one:

  claude          claude on PATH (or [launch.defaults].binary_path / $FORGECTL_CLAUDE_BIN)
  config          config.toml present and parseable
  log path        the resolved log path's parent directory exists or can be created
  ghostty         present on PATH
  gh              installed and authenticated
  gitleaks        its version, as forgectl audit secrets would run it (optional)
  hearth/chronicle        the local bench's health (forgectl bench status)
  trust store     the workflow-blessing trust store, if you use blessed workflows
  schedule        a failed or overdue [[schedule.job]], or no agent to run them
  forgectl version   the Homebrew tap's reachability + forgectl's own currency

Every check runs independently — one failing check never hides another. An
unconfigured optional integration (no bench dir, no trust anchor or trust
store) reports "-" (skipped), not a failure.

Exit codes: 0 every check ok, warn, or skipped; 1 at least one check failed.`,
		Args: cobra.NoArgs,
		// SilenceUsage/SilenceErrors mirror update.go's identical setting —
		// --json is spec'd to emit ONLY the machine-readable report on
		// stdout.
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			report := doctor.Run(cmd.Context(), d)
			if asJSON {
				// Raw stdout, not colorOut: --json is a machine-readable
				// payload and must never pass through a colour writer, the
				// same split pr_prs.go and review_list.go make.
				if err := writeDoctorJSON(cmd.OutOrStdout(), report); err != nil {
					// The checks ran; only the write failed. doctor's legacy 2
					// is not a usage error here.
					return withJSONCode(WithExitCode(err, 2), jsonCodeFailed)
				}
			} else {
				out := th.Writer(cmd.OutOrStdout(), os.Environ())
				if err := printDoctorReport(out, report, th.Marks()); err != nil {
					return WithExitCode(err, 2)
				}
			}
			if !report.Healthy() {
				// Under --json the report on stdout is the verdict
				// (forgectl#862).
				return jsonVerdict(WithExitCode(doctorProblems(report), 1), asJSON)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit {"checks":[{"name","state","detail","hint"}],"healthy"} to stdout; detail and hint are left out when empty`)
	return cmd
}

// doctorMark returns the glyph for one Check's State from marks — the same
// theme.Marks launch_doctor.go renders from, so the two doctor surfaces
// render identically; StateSkip reuses the theme's neutral Skip glyph.
func doctorMark(s doctor.State, marks theme.Marks) string {
	switch s {
	case doctor.StateOK:
		return marks.OK
	case doctor.StateWarn:
		return marks.Warn
	case doctor.StateFail:
		return marks.Fail
	default: // doctor.StateSkip
		return marks.Skip
	}
}

// printDoctorReport writes one line per Check — glyph, name, detail — with
// the hint (when present) on an indented line underneath, mirroring
// launch_doctor.go's own per-line shape.
//
// Detail and Hint carry captured output from external commands (brew's
// outdated line, a CommandError's stderr) — an untrusted tap or a
// compromised gh session could embed a newline/CR or an ANSI CSI sequence
// there to forge an additional well-formed check line, or overwrite a real
// failure's line via a cursor-control escape. SafeLine visibly escapes both
// classes at this exact display boundary — the one place every check's output
// converges before reaching a terminal. The --json path needs no such
// treatment: encoding/json already escapes control bytes.
func printDoctorReport(out io.Writer, report doctor.Report, marks theme.Marks) error {
	for _, c := range report.Checks {
		if _, err := fmt.Fprintf(out, "%s %-18s %s\n", doctorMark(c.State, marks), c.Name, safeText(c.Detail)); err != nil {
			return err
		}
		if c.Hint != "" {
			if _, err := fmt.Fprintf(out, "  %s\n", safeText(c.Hint)); err != nil {
				return err
			}
		}
	}
	return nil
}

// doctorCheckJSON is one Check's --json wire shape.
type doctorCheckJSON struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	Hint   string `json:"hint,omitempty"`
}

// doctorReportJSON is `doctor --json`'s stdout wire shape.
type doctorReportJSON struct {
	Checks  []doctorCheckJSON `json:"checks"`
	Healthy bool              `json:"healthy"`
}

// writeDoctorJSON encodes report as doctorReportJSON to out.
func writeDoctorJSON(out io.Writer, report doctor.Report) error {
	j := doctorReportJSON{Checks: make([]doctorCheckJSON, 0, len(report.Checks)), Healthy: report.Healthy()}
	for _, c := range report.Checks {
		j.Checks = append(j.Checks, doctorCheckJSON{Name: c.Name, State: string(c.State), Detail: c.Detail, Hint: c.Hint})
	}
	enc := termsafe.JSONEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(j)
}

// doctorProblems is doctor's closing verdict. It names the failed checks so
// the operator need not rescan every row for the ✗ (forgectl#1148); each
// row's own hint carries the fix. Check names are fixed strings.
func doctorProblems(report doctor.Report) error {
	failed := report.Failed()
	noun := "problems"
	if len(failed) == 1 {
		noun = "problem"
	}
	return fmt.Errorf("doctor found %d %s: %s (each row's hint names the fix)", len(failed), noun, strings.Join(failed, ", "))
}
