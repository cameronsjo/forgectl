// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
)

// withDeskImport adds `desk import-linear` to the desk module. The verb is
// attached here rather than in newDeskCmd's own list, so it reads --dir from
// the parent's persistent flag.
func withDeskImport(m module.Manifest) module.Manifest {
	build := m.New
	m.New = func(deps module.Deps) *cobra.Command {
		cmd := build(deps)
		cmd.AddCommand(newDeskImportLinearCmd())
		return cmd
	}
	return m
}

// deskImportOpts are `desk import-linear`'s flags.
type deskImportOpts struct {
	file, bucket, from string
	dryRun, asJSON     bool
}

func newDeskImportLinearCmd() *cobra.Command {
	var o deskImportOpts
	cmd := &cobra.Command{
		Use:   "import-linear <issue-url>",
		Short: "Add an ask for each unchecked item of a Linear checklist issue",
		Long: `import-linear reads a Linear issue's description on stdin (or from --file) and
records one ask for each unchecked "- [ ]" item. ISSUE-URL says which issue it
is, https://linear.app/WORKSPACE/issue/ID.

forgectl does not call Linear and keeps no Linear credential. Whoever can
already read the issue supplies the text: an agent with a Linear connector, or
you, by copying the description as markdown.

The heading above an item picks its bucket:

  Now                         now
  When you have 10 minutes    soon
  Optional                    optional
  Coming                      coming

A bucket's own name (now, soon, optional, coming) works too, and a subheading
keeps the bucket of the heading above it. An item under any other heading is
left out and listed on stderr, because a checklist is not always a list of
asks; --bucket imports those items into the bucket it names.

The item's line becomes the title. The lines nested under it, checkboxes
included, become the steps. A ticked item is left out.

Run it again whenever the issue changes: an item already imported is not added
twice, whether its ask is open, answered or withdrawn. The ask's first link
records its item (ISSUE-URL#ask-KEY) and opens the issue. The key comes only
from the text of the item's own line, link targets included, so a moved item
is not asked again and a reworded one is a new ask. When several items have the
same text, the first is imported and the others are listed as skipped: word
them differently to ask each. Ticking an item in Linear does not close its ask.

The open-ask limits hold (20 for one asker, 200 for the desk). Items past them
are reported as left, and a later run adds them.

With $FORGECTL_DESK_ASKS_HOST set, the import runs on that host, like desk ask.

Exit codes: 0 imported, also when nothing was new; 1 the text has no checklist
item, or items were left by a limit or a failed write; 2 usage.`,
		Example: `  forgectl desk import-linear https://linear.app/acme/issue/ENG-12 < issue.md
  forgectl desk import-linear https://linear.app/acme/issue/ENG-12 --file issue.md --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := cmd.Flags().GetString("dir")
			if err != nil {
				return err
			}
			return runDeskImportLinear(cmd, dir, args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.file, "file", "-", "markdown file with the issue's description, or - for stdin")
	f.StringVar(&o.bucket, "bucket", "", "bucket for items under no bucket heading: now, soon, optional or coming (default: leave them out)")
	f.StringVar(&o.from, "from", "", "who is asking (default: $FORGECTL_WORKER, else the session)")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what would be imported and record nothing")
	f.BoolVar(&o.asJSON, "json", false, `print {"issue","dry_run","added":[{"id","bucket","title"}],"known","left","skipped":[{"heading","title","reason"}],"empty"} as one JSON object`)
	return cmd
}
