package cli

import (
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
)

// jsonContractExempt names the leaf commands that deliberately take no
// --json, each with the reason. Every other visible leaf (and every parent that also runs) MUST declare it.
// An entry here is a decision, not a to-do: add a leaf to the map only when
// it reports no state (it acts, opens a surface, serves, prints a static
// cheatsheet) or when its raw output is the payload.
//
// Flag arms are out of scope. The walk sees leaves, not flags, so a
// state-reporting arm of a mutating verb (`pr repair --history`, the
// `--dry-run` reports) is invisible to it; that is part of why #508 promoted
// `history` to a leaf. A state report that matters to agents belongs in its
// own leaf, where this walk enforces --json.
var jsonContractExempt = map[string]string{
	"events":                 "a bare `events` prints its help and reports no state; `events state --json` and `events feed --json` report it",
	"attention":              "a bare `attention` prints its help and reports no state; it runs only so that an unknown verb is refused (`attention list --json` reports the queue)",
	"creds":                  "a bare `creds` opens the interactive list on a terminal and prints the table elsewhere; `creds list --json` reports the credentials",
	"desk":                   "a bare `desk` runs the interactive dashboard (`--frame` prints one frame for the eye); `desk status --json` reports the queue",
	"desk layout":            "splits herdr panes and starts the desk in one; the exit code is the outcome and the printed pane ids are informational",
	"desk serve":             "a long-running local web server; it prints the URL to open and serves until interrupted, and `desk asks --json` reports the asks",
	"desk ui":                "an alias of `desk`: the interactive dashboard (`--frame` prints one frame for the eye); `desk asks --json` reports the asks",
	"env get":                "copies the value to the clipboard and prints nothing by design; there is no print path to wrap",
	"env redact":             "prints the file with values and comments masked; the redacted text is the payload (`env keys --json` reports key names)",
	"env set":                "writes a value read from stdin, a prompt or the clipboard; the exit code is the outcome and no value is ever echoed",
	"init":                   "scaffolds config.toml templates; the exit code is the outcome (`config --json` prints the effective configuration)",
	"launch":                 "a bare launch starts a session in the terminal; nothing to report (`launch which --json` and `launch stats --json` report state)",
	"launch edit":            "opens config.toml in $EDITOR; nothing to report",
	"launch init":            "scaffolds the [launch] section into config.toml; the exit code is the outcome",
	"launch migrate":         "imports a claunch.conf into config.toml; the exit code is the outcome",
	"pr":                     "a bare `pr <ref>` starts a clean-room review; nothing to report (`pr list --json` enumerates sessions)",
	"pr attach":              "shows a review in this terminal; nothing to report (`pr list --json` enumerates sessions)",
	"pr cleanup":             "discards a day's review sessions; the exit code is the outcome (`pr history --json` reads back the audit log)",
	"pr keys":                "a static cheatsheet; it reports no state",
	"pr local":               "starts an offline clean-room review of local commits; the exit code is the outcome",
	"pr open":                "opens a shell in the clean-room workspace; nothing to report",
	"pr pick":                "an interactive multiselect that spins up reviews for the selection; `pr list --json` reports what exists",
	"pr reviewed mark":       "records a reviewed mark; the exit code is the outcome",
	"pr reviewed sync":       "prunes reviewed marks for closed PRs; the exit code is the outcome",
	"pr reviewed unmark":     "clears a reviewed mark; the exit code is the outcome",
	"pr teardown":            "discards one review session or queue entry; the exit code is the outcome (`pr history --json` reads back the audit log)",
	"projects":               "a bare `projects` runs the interactive picker; `projects list --json` enumerates projects",
	"projects clone":         "clones a project or an org tree; the printed path is the payload (cd $(…)), and the exit code is the outcome",
	"projects pick":          "an interactive picker; the printed path is the payload (cd $(…)); `projects list --json` enumerates projects",
	"projects worktree":      "initializes a bare-repo worktree layout; the printed path is the payload (cd $(…)), and the exit code is the outcome",
	"resume":                 "a bare `resume` picks a session and resumes it; `resume ls --json` lists sessions",
	"resume hooks install":   "writes and loads a launchd agent; the exit code is the outcome (`resume hooks status --json` reports the state)",
	"resume hooks run":       "fires hooks on a version change, one log line per decision and hook; the exit code is the outcome (`resume hooks status --json` reads back the audit trail)",
	"resume hooks uninstall": "unloads and removes a launchd agent; the exit code is the outcome (`resume hooks status --json` reports the state)",
	"resume park":            "stops idle sessions, one line per session; the exit code is the outcome (`resume ls --parked --json` lists what is parked)",
	"resume unpark":          "opens parked sessions in tabs, one line per session; the exit code is the outcome (`resume ls --parked --json` lists what is still parked)",
	"resume restart":         "stops and resumes sessions in their panes, one progress line per state change; the exit code is the outcome (`resume outdated --json` reports the sessions it acts on)",
	"resume snapshot":        "writes a snapshot of what a live session's exit would destroy; the exit code is the outcome (`resume ls --json` lists sessions)",
	"review mark":            "records a reviewed mark; the exit code is the outcome",
	"review sync":            "prunes reviewed marks for closed work items; the exit code is the outcome",
	"review unmark":          "clears a reviewed mark; the exit code is the outcome",
	"schedule":               "a bare `schedule` prints its help and reports no state; `schedule list --json` reports the jobs",
	"schedule install":       "installs the agent; the exit code is the outcome (`schedule list --json` reports it)",
	"schedule log":           "prints a job's log, which is the payload; `schedule list --json` reports the last run",
	"schedule run":           "runs one job and prints its output; the exit code is the outcome (`schedule list --json` reports the last run)",
	"schedule tick":          "runs the due jobs, one line each; the exit code is the outcome (`schedule list --json` reports the runs)",
	"schedule uninstall":     "removes the agent; the exit code is the outcome (`schedule list --json` reports it)",
	"workflow bless":         "signs a workflow file's bytes with a user-presence signature; the exit code is the outcome (`workflow verify --json` reports blessing state)",
	"workflow run":           "an executor that runs steps and streams their output; `--dry-run` prints the plan (a flag arm, out of scope), while `workflow status --json` and `workflow list --json` report state",
	"workflow trust init":    "establishes the machine as trust anchor; the exit code is the outcome (`workflow trust list --json` reports the store)",
	"workflow trust rebuild": "rebuilds the trust store from the installed anchor; the exit code is the outcome (`workflow trust list --json` reports the store)",
}

// TestStateVerbsDeclareJSON enforces ADR-0008's --json rule over the whole
// command tree. It walks every visible leaf and requires --json (own or
// inherited) or a jsonContractExempt entry with a reason, so a new verb cannot
// ship without a conscious choice. The earlier name list (list, status, ...)
// missed `version`, `k8s ns`, `ghostty themes` and `pip path` (#538).
func TestStateVerbsDeclareJSON(t *testing.T) {
	root := newRoot(module.Deps{})
	var missing []string
	seen := map[string]bool{}
	checked := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		// A parent that also runs (launch, pr, projects, quarantine, resume)
		// is a leaf-like verb in its own right, so it is checked too.
		// A pure grouping parent, with no Run/RunE of its own, is not.
		if c == root || c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			return
		}
		if c.HasSubCommands() && c.Run == nil && c.RunE == nil {
			return
		}
		path := strings.TrimPrefix(c.CommandPath(), root.Name()+" ")
		seen[path] = true
		hasJSON := c.Flags().Lookup("json") != nil || c.InheritedFlags().Lookup("json") != nil
		if _, ok := jsonContractExempt[path]; ok {
			if hasJSON {
				t.Errorf("leaf %q declares --json but is still in jsonContractExempt; drop the stale entry", path)
			}
			return
		}
		checked++
		if !hasJSON {
			missing = append(missing, path)
		}
	}
	walk(root)
	if checked == 0 {
		t.Fatal("no leaves found; the walk is vacuous")
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("leaf %q has no --json flag (ADR-0008); add one or list it in jsonContractExempt with a reason", m)
	}
	for path, reason := range jsonContractExempt {
		if !seen[path] {
			t.Errorf("jsonContractExempt names %q, which is not a visible leaf; drop the stale entry", path)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("jsonContractExempt[%q] has no reason", path)
		}
	}
}
