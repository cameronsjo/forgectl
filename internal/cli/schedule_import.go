// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/schedule"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// scheduleCandidateDTO is one entry in `schedule import --json`.
type scheduleCandidateDTO struct {
	ID         string   `json:"id"`
	Source     string   `json:"source"`
	Importable bool     `json:"importable"`
	Reason     string   `json:"reason"`
	Name       string   `json:"name"`
	Schedule   string   `json:"schedule"`
	Command    []string `json:"command"`
	Notes      []string `json:"notes"`
	// Block is the config.toml text, and SwitchOff how to stop the original.
	Block     string `json:"block"`
	SwitchOff string `json:"switch_off"`
}

// scheduleImportDTO is `schedule import --json`, with and without an ID.
type scheduleImportDTO struct {
	Entries []scheduleCandidateDTO `json:"entries"`
	Notes   []string               `json:"notes"`
}

// scheduleWithheldNote tells the reader to complete a block whose command
// ShownArgv changed.
const scheduleWithheldNote = redact.ArgMarker + " stands in for an argument that was withheld because it looks like a credential; put the real one back when you paste, from the original entry, or no job runs"

func newScheduleCandidateDTO(im schedule.Importer, c schedule.Candidate) scheduleCandidateDTO {
	d := scheduleCandidateDTO{ID: c.ID, Source: c.Source, Importable: c.Refusal == "", Reason: c.Refusal,
		Name: c.Job.Name, Command: schedule.ShownArgv(c.Job.Command), Notes: append([]string{}, c.Notes...)}
	if d.Importable {
		d.Schedule = schedule.When(c.Job)
		if !slices.Equal(d.Command, c.Job.Command) {
			d.Notes = append(d.Notes, scheduleWithheldNote)
		}
		shown := c.Job
		shown.Command = d.Command
		d.Block, d.SwitchOff = schedule.TOML(shown), im.SwitchOff(c)
	}
	return d
}

func newScheduleImportCmd(deps module.Deps) *cobra.Command {
	var asJSON bool
	var name string
	cmd := &cobra.Command{
		Use:   "import [id]",
		Short: "Show LaunchAgents and crontab entries as jobs to declare",
		Long: `import lists your own LaunchAgents and crontab entries with an id each, and the
job each would become or why it cannot be one. import ID prints the config
block to paste, what will differ, and how to switch the original off once the
new job has run. It only reads: config.toml, the crontab and the LaunchAgents
are yours to edit.

An entry with a setting a job has no equivalent for is refused, and a smaller
difference is a note. The notes cannot name every difference between cron or
launchd and forgectl, so check the job's first run. The job runs for real: if
it deletes things, consider setting destructive on it, and dry_run to the whole
command to run instead until you enable it.

An argument that looks like a credential shows as [redacted-arg], and no job
runs while config.toml holds that text: put the real argument back. Hiding is
best effort: a password in a form forgectl does not know is printed as it is.

--json prints {"entries": [{"id", "source", "importable", "reason", "name",
"schedule", "command", "notes", "block", "switch_off"}], "notes"}.`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && name != "" {
				return scheduleUsage(errors.New("schedule import: --name needs an id"))
			}
			jobs, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			im := schedule.Importer{Agent: agent}
			found, notes := im.Find(cmd.Context())
			res := scheduleImportDTO{Entries: []scheduleCandidateDTO{}, Notes: append([]string{}, notes...)}
			out := cmd.OutOrStdout()
			if len(args) == 0 {
				for _, c := range found {
					res.Entries = append(res.Entries, newScheduleCandidateDTO(im, c))
				}
				if asJSON {
					return writeJSON(out, res)
				}
				return printScheduleCandidates(out, res)
			}

			c, err := pickScheduleCandidate(found, args[0], name)
			if err != nil {
				return scheduleUsage(err)
			}
			entry := newScheduleCandidateDTO(im, c)
			if slices.ContainsFunc(jobs, func(j config.ScheduleJob) bool { return j.Name == c.Job.Name }) {
				entry.Notes = append(entry.Notes, "config.toml already declares a job named "+c.Job.Name+", and two with one name stop every job; if that is another job, pass --name")
			}
			res.Entries = append(res.Entries, entry)
			if asJSON {
				return writeJSON(out, res)
			}
			return printScheduleImport(out, entry, res.Notes)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"entries","notes"} as JSON`)
	cmd.Flags().StringVar(&name, "name", "", "name the job this instead")
	return cmd
}

func pickScheduleCandidate(found []schedule.Candidate, id, name string) (schedule.Candidate, error) {
	var match []schedule.Candidate
	for _, c := range found {
		if c.ID == id {
			match = append(match, c)
		}
	}
	shown := termsafe.QuoteArgMax(id, 0)
	switch {
	case len(match) == 0:
		return schedule.Candidate{}, fmt.Errorf("nothing to import has the id %s; `forgectl schedule import` lists the ids", shown)
	case len(match) > 1:
		return schedule.Candidate{}, fmt.Errorf("the crontab holds the line %s more than once; remove the copies first", shown)
	}
	c := match[0]
	if c.Refusal != "" {
		return c, fmt.Errorf("%s cannot be imported: %s", shown, c.Refusal)
	}
	if name != "" {
		if !config.ValidScheduleName(name) {
			return c, fmt.Errorf("--name %s must be 1 to 40 of a-z, 0-9 and '-', starting with a letter or digit", termsafe.QuoteArgMax(name, 0))
		}
		c.Job.Name = name
	}
	return c, nil
}

func printScheduleCandidates(out io.Writer, res scheduleImportDTO) error {
	var lines []string
	if len(res.Entries) == 0 {
		lines = append(lines, "no LaunchAgents or crontab entries of yours to import")
	}
	for _, e := range res.Entries {
		lines = append(lines, e.ID+"  ("+e.Source+")")
		if len(e.Command) > 0 {
			lines = append(lines, scheduleCommandLine(e.Command))
		}
		if e.Importable {
			lines = append(lines, "  becomes: "+e.Name+", "+e.Schedule)
		} else {
			lines = append(lines, "  not importable: "+e.Reason)
		}
		for _, n := range e.Notes {
			lines = append(lines, "  note: "+n)
		}
	}
	for _, n := range res.Notes {
		lines = append(lines, "note: "+n)
	}
	return printSafeLines(out, lines)
}

func printScheduleImport(out io.Writer, e scheduleCandidateDTO, notes []string) error {
	lines := strings.Split(e.Block, "\n") // it ends in a newline, so in an empty line here
	for _, n := range slices.Concat(e.Notes, notes) {
		lines = append(lines, "note: "+n)
	}
	return printSafeLines(out, append(lines, "",
		"Nothing was changed. To move this entry:",
		"1. Paste the block at the end of config.toml. If `forgectl schedule list` shows no loaded agent, run `forgectl schedule install`.",
		"2. Wait for the job's first run, and check it with `forgectl schedule list` and `forgectl schedule log "+e.Name+"`. Until step 3 the old entry runs too.",
		"3. Switch the old entry off: "+e.SwitchOff+"."))
}
