// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
)

// deskAskOpts are `desk ask`'s flags.
type deskAskOpts struct {
	title, stepsFile, bucket, from, notify, allow string
	links, untilMerged                            []string
	asJSON                                        bool
	// watch makes the watch= line wait with no deadline (--deadline 0).
	watch bool
}

func newDeskAskCmd(dir *string, deps module.Deps) *cobra.Command {
	var o deskAskOpts
	cmd := &cobra.Command{
		Use:   "ask --title <text> [--steps-file FILE|-] [--bucket now|soon|optional|coming]",
		Short: "Ask the operator for something that is not a script",
		Long: `ask queues a request for the operator: a login, a purchase, a device check,
anything that needs a person and is not a script to run. The operator answers
it in ` + "`forgectl desk ui`" + ` or ` + "`forgectl desk serve`" + ` with one of the responses you
allow: done, a free-text reply, a link, or a snooze.

Each response is appended to the desk's asks log. Block on it with
  forgectl desk watch --responses ASK-ID --deadline 540
and, with --notify self, the answer is also typed into your own hc terminal
($HC_TERMINAL_ID) as one DESK-RESPONSE line, when it is at its prompt. The
line quotes its free text as data and names the front end that recorded the
answer; read the record with desk watch --responses before acting on it.

Titles are one line (at most 200 characters); steps are markdown (at most
16 KiB) and are shown with raw HTML off; links must be http or https. Pass a
link as URL or LABEL=URL.

When the ask is moot once a pull request merges, name it with
--until-merged OWNER/REPO#N: desk tidy then withdraws the ask by itself, so
the operator is not left with a question whose work is done.

ask prints id=, bucket= and watch= lines (or one JSON object with --json) and
exits 0 only when the ask is recorded. The watch= line carries --deadline 540.
With --watch it carries --deadline 0 instead, and --json adds a "watch"
field: run that command in the background to hear the answer however long the
operator takes. --deadline 0 turns off the 540-second bound a watch without a
terminal otherwise gets, so it ends only when the ask is answered (exit 0) or
withdrawn (79).`,
		Example: `  forgectl desk ask --title "Approve the new deploy key" --steps-file steps.md \
    --bucket now --link "Settings=https://example.com/keys" --notify self`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDeskAsk(cmd, deps, *dir, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.title, "title", "", "one line saying what you need (required)")
	f.StringVar(&o.stepsFile, "steps-file", "", "markdown file with the steps, or - for stdin")
	f.StringVar(&o.bucket, "bucket", "soon", "now, soon (\"when you have 10 minutes\"), optional, or coming")
	f.StringArrayVar(&o.links, "link", nil, "a link to show with the ask: URL or LABEL=URL (repeatable)")
	f.StringArrayVar(&o.untilMerged, "until-merged", nil, "OWNER/REPO#N: desk tidy withdraws the ask once it has merged (repeatable: once all have)")
	f.StringVar(&o.from, "from", "", "who is asking (default: $FORGECTL_WORKER, else the session)")
	f.StringVar(&o.notify, "notify", "", "tell your own hc terminal about each response: self, or the value of $HC_TERMINAL_ID; other addresses are refused")
	f.StringVar(&o.allow, "allow", "done,reply,link,snooze", "the responses the operator may give")
	f.BoolVar(&o.asJSON, "json", false, "print the recorded ask as JSON")
	f.BoolVar(&o.watch, "watch", false, "make the watch= line wait with no deadline (--deadline 0), to run in the background until the ask is answered")
	return cmd
}

func newDeskAsksCmd(dir *string, deps module.Deps) *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "asks [ASK-ID]",
		Short: "List open asks, or show one with its responses",
		Long: `asks lists the open and snoozed asks by bucket. --all adds answered ones
and ones their asker withdrew (with the reason). With an ASK-ID it shows that
ask, its responses (a withdrawal included) and every notify attempt.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			return runDeskAsks(cmd, deps, *dir, id, all, asJSON)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "include answered and withdrawn asks")
	cmd.Flags().BoolVar(&asJSON, "json", false, `print [{"ask","state","responses","answer","withdrawal","snoozed_until","notified"}], or one such object with ASK-ID`)
	return cmd
}

// deskRespondOpts are `desk respond`'s flags.
type deskRespondOpts struct {
	// via is "" or ask.ViaApp.
	via    string
	asJSON bool
}

func newDeskRespondCmd(dir *string, deps module.Deps) *cobra.Command {
	var o deskRespondOpts
	cmd := &cobra.Command{
		Use:   "respond <ask-id> <done|reply|link|snooze> [<text|url|duration>]",
		Short: "Answer an ask from the command line",
		Long: `respond records the operator's answer to an ask, as desk ui and desk serve
do, and tells the asking agent when the ask has a notify address. DURATION is
a Go duration (90m, 4h) or Nd for days, at most 30 days.

Any local process can run respond, so its answers are recorded with origin
"agent", and the asking agent is told it did not come through an operator
front end.
The operator answers in desk ui or desk serve. Agents must not answer their
own asks.

--via app is for an app that shows the ask itself and answers on the
operator's click. The answer is recorded with origin "operator", so it is
refused with exit 4, before the ask is read, when the environment belongs to
an agent session, a terminal pane or a desk item: the same check desk run
makes.

Exit codes: 0 recorded; 1 no such ask, or already answered or withdrawn;
2 usage, or a response the ask does not allow; 4 --via app from an agent
session, a terminal pane or a desk item.`,
		Example: `  forgectl desk respond ask-1a2b3c4d done
  forgectl desk respond ask-1a2b3c4d reply "Use the staging account"
  forgectl desk respond ask-1a2b3c4d snooze 4h`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskRespond(cmd, deps, *dir, args, o)
		},
	}
	cmd.Flags().StringVar(&o.via, "via", "", "app: record an answer the operator gave in an app; refused from an agent session")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, `print {"response","item","notify_error"}`)
	return cmd
}

func newDeskTidyCmd(dir *string, deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "tidy",
		Short: "Withdraw the asks whose pull requests have merged",
		Long: `tidy looks at every open or snoozed ask made with --until-merged and asks
GitHub (gh api) about its pull requests. When all of them have merged it
withdraws the ask with the reason "merged: OWNER/REPO#N". A withdrawn ask is
closed, not answered: nobody is notified, and a watcher exits 79. A pull
request that is open, or closed without merging, leaves its ask alone.

It reads GitHub and changes nothing there, and it is safe to run on a
schedule.

Exit codes: 0 done, also with nothing to withdraw; 1 a pull request or an
ask could not be read or withdrawn (the others are still done); 2 usage.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDeskTidy(cmd, deps, *dir, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"withdrawn":[{"ask","title","merged"}],"waiting","unread"}`)
	return cmd
}

// deskWithdrawOpts are `desk withdraw`'s flags.
type deskWithdrawOpts struct {
	reason            string
	fromOther, asJSON bool
}

func newDeskWithdrawCmd(dir *string, deps module.Deps) *cobra.Command {
	var o deskWithdrawOpts
	cmd := &cobra.Command{
		Use:   "withdraw <ask-id> --reason <text> [--from-other]",
		Short: "Take back your own ask: closed, not answered",
		Long: `withdraw closes an ask its asker no longer needs: the work behind it
finished another way, or the question went away. A withdrawn ask is not an
answer. Nobody is notified, the operator front ends show it under the closed
asks with its reason, and desk watch --responses ASK-ID exits 79 with a
withdrawn line, so a watcher waiting for approval never reads it as one.

Only the session that asked may withdraw: desk ask stores a token derived
from $CLAUDE_CODE_SESSION_ID, and withdraw must present the same one. To
withdraw another session's ask, or an ask that stored no token (made before
withdraw existed, or with no session id), pass --from-other; it is recorded
on the withdrawal. Without it such a withdraw is refused with exit 4.

Agents must never answer asks with desk respond. Withdraw is how an agent
closes an ask it made.

Exit codes: 0 withdrawn; 1 no such ask, or already answered or withdrawn;
2 usage; 4 not the asking session (pass --from-other).`,
		Example: `  forgectl desk withdraw ask-1a2b3c4d --reason "merged in PR 12; no approval needed"
  forgectl desk withdraw ask-1a2b3c4d --reason "orchestrator cleanup" --from-other`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskWithdraw(cmd, deps, *dir, args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.reason, "reason", "", "one line saying why the ask is no longer needed (required)")
	f.BoolVar(&o.fromOther, "from-other", false, "withdraw an ask this session did not make, or one with no asker token; recorded on the withdrawal")
	f.BoolVar(&o.asJSON, "json", false, `print {"response","item"}`)
	return cmd
}

// deskWatchResponsesHelp is the --responses paragraph of `desk watch --help`.
const deskWatchResponsesHelp = `

With --responses, watch follows the asks log instead of a run. Given an
ASK-ID it prints that ask's responses as JSON lines and exits 0 once the ask
is answered (done, reply or link; a snooze is printed and the watch goes on),
79 when its asker withdrew it (a "withdrawn" line: closed, never an answer),
1 when there is no such ask. With no ASK-ID it prints each new response as
it arrives (--since 0 replays the log first). On the deadline it exits 75
with a resume= line whose --since is the log offset to continue from.`
