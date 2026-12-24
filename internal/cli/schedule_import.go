// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"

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
}

// scheduleImportDTO is `schedule import --json`, with and without an ID.
type scheduleImportDTO struct {
	Entries []scheduleCandidateDTO `json:"entries"`
	Notes   []string               `json:"notes"`
	// Applied and Backup are set only by --apply.
	Applied bool   `json:"applied"`
	Backup  string `json:"backup"`
}

// scheduleWithheldNote tells the reader not to paste a block whose command
// ShownArgv changed.
const scheduleWithheldNote = redact.ArgMarker + " stands in for an argument that looks like a credential; --apply writes the argument itself, but a pasted copy of this would not work"

func newScheduleCandidateDTO(c schedule.Candidate) scheduleCandidateDTO {
	d := scheduleCandidateDTO{ID: c.ID, Source: c.Source, Importable: c.Refusal == "", Reason: c.Refusal,
		Name: c.Job.Name, Command: schedule.ShownArgv(c.Job.Command), Notes: append([]string{}, c.Notes...)}
	if d.Importable {
		d.Schedule = schedule.When(c.Job)
		if !slices.Equal(d.Command, c.Job.Command) {
			d.Notes = append(d.Notes, scheduleWithheldNote)
		}
	}
	return d
}

func newScheduleImportCmd(deps module.Deps) *cobra.Command {
	var asJSON, apply bool
	var name string
	cmd := &cobra.Command{
		Use:   "import [id]",
		Short: "Find LaunchAgents and crontab entries, and move one into config",
		Long: `import lists your own LaunchAgents and crontab entries with an id each, and the
job each would become or why it cannot be one. It changes nothing.

  forgectl schedule import ID           print the config block it would add
  forgectl schedule import ID --apply   add it to config.toml, then remove the original

--apply needs the agent installed, or the job would stop running. It keeps a
copy of the plist, or of the whole crontab, under schedule/imported in
forgectl's config directory. If the original cannot be removed after the job
is declared, it says so and exits 1; run the same command again.

An entry with a setting a job has no equivalent for is refused, and a smaller
difference is a note. An imported job runs for real: if it deletes things,
consider setting destructive on it, and dry_run to the whole command to run
instead until you enable it.

--json prints {"entries": [{"id", "source", "importable", "reason", "name",
"schedule", "command", "notes"}], "notes", "applied", "backup"}.`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && (apply || name != "") {
				return scheduleUsage(errors.New("schedule import: --apply and --name need an id"))
			}
			_, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			im := schedule.Importer{Agent: agent, Now: scheduleNow}
			found, notes := im.Find(cmd.Context())
			res := scheduleImportDTO{Entries: []scheduleCandidateDTO{}, Notes: append([]string{}, notes...)}
			out := cmd.OutOrStdout()
			if len(args) == 0 {
				for _, c := range found {
					res.Entries = append(res.Entries, newScheduleCandidateDTO(c))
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
			if apply {
				if res.Backup, err = applyScheduleImport(cmd, deps, im, c); err != nil {
					return err
				}
				res.Applied = true
			}
			res.Entries = append(res.Entries, newScheduleCandidateDTO(c))
			if asJSON {
				return writeJSON(out, res)
			}
			return printScheduleImport(out, c, res)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"entries","notes","applied","backup"} as JSON`)
	cmd.Flags().BoolVar(&apply, "apply", false, "add the job to config.toml, then remove the original")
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

// applyScheduleImport declares the job and then removes the original. In that
// order a failure between the two leaves the job running twice, which this reports,
// rather than not at all.
func applyScheduleImport(cmd *cobra.Command, deps module.Deps, im schedule.Importer, c schedule.Candidate) (backup string, err error) {
	if !im.Agent.Status(cmd.Context()).Working() {
		return "", scheduleUsage(errors.New("the schedule agent is not running, so the imported job would stop; run `forgectl schedule install` first"))
	}
	if err := deps.Cfg.ScheduleFileError(); err != nil {
		return "", scheduleUsage(err)
	}
	if err := refuseConfigMutationForLegacyBoundary(deps.LegacyBoundary); err != nil {
		return "", err
	}
	path, err := config.ConfigPath()
	if err != nil {
		return "", termsafe.Error(err)
	}
	action, err := updateConfigLocked(path, nativeConfigWriterOps(), func(raw []byte) ([]byte, error) {
		return addScheduleJob(raw, c.Job)
	})
	if err != nil && !visibleWithoutDirectoryDurability(action, err) {
		return "", termsafe.Error(err)
	}
	backup, err = im.Remove(cmd.Context(), c)
	if err != nil {
		return backup, fmt.Errorf("%s is declared in config.toml, but the original is still in place and both will run: %w; run the same command again, or remove %s by hand", c.Job.Name, err, termsafe.QuotePath(c.Source))
	}
	return backup, nil
}

// addScheduleJob appends job to a config file's text, and proves the result
// reads back as the same job. The same job already there is no change, so a
// repeated import can finish what a failed one started.
func addScheduleJob(raw []byte, job config.ScheduleJob) ([]byte, error) {
	cfg, err := config.DecodeStrict(raw)
	if err != nil {
		return nil, err
	}
	for _, have := range cfg.Schedule.Jobs {
		if have.Name != job.Name {
			continue
		}
		if reflect.DeepEqual(have, job) {
			return raw, nil
		}
		return nil, scheduleUsage(fmt.Errorf("config.toml already has a different job named %s; pass --name", job.Name))
	}
	next := bytes.Clone(raw)
	if len(next) > 0 && !bytes.HasSuffix(next, []byte("\n")) {
		next = append(next, '\n')
	}
	next = append(next, "\n"+schedule.TOML(job)...)
	cfg, err = config.DecodeStrict(next)
	if err != nil {
		return nil, fmt.Errorf("config.toml cannot take another [[schedule.job]]; add the block by hand: %w", err)
	}
	jobs, err := cfg.ScheduleJobs()
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 || !reflect.DeepEqual(jobs[len(jobs)-1], job) {
		return nil, errors.New("the job does not read back from config.toml as written; add the block by hand")
	}
	return next, nil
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

func printScheduleImport(out io.Writer, c schedule.Candidate, res scheduleImportDTO) error {
	shown := c.Job
	shown.Command = schedule.ShownArgv(shown.Command)
	var lines []string
	for _, line := range bytes.Split(bytes.TrimSuffix([]byte(schedule.TOML(shown)), []byte("\n")), []byte("\n")) {
		lines = append(lines, string(line))
	}
	lines = append(lines, "")
	for _, n := range res.Entries[0].Notes {
		lines = append(lines, "note: "+n)
	}
	if res.Applied {
		lines = append(lines, "added to config.toml and removed from "+c.Source, "a copy of the original is at "+res.Backup)
	} else {
		lines = append(lines, "nothing changed; --apply adds this to config.toml and removes the original from "+c.Source)
	}
	return printSafeLines(out, lines)
}
