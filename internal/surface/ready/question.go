package ready

import (
	"strconv"
	"strings"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// Claude Code's question dialog (its AskUserQuestion tool), captured on
// 2.1.357. The rows are matched one by one rather than from the predicate
// table, because a caller presses a key on this answer: an operator's
// override file must not be able to widen it to another dialog.
//
// It is a list of what may be there, never of what may not. Claude Code
// rewords and reorders its permission and trust dialogs between releases
// (2.1.357 swapped the two hints in the permission footer), so a screen that
// only fails to match those is not known to be a question.
var (
	// The rule above the dialog.
	questionRule = lazyregexp.New(`^─{20,}$`)
	// The first row under it: `Ask · <header>` for one question, or
	// `Ask  <header>   <header>   Submit` for several.
	questionHeader = lazyregexp.New(`^  Ask(?: · |  )\S`)
	// The last row of the screen. A permission, trust, plan or MCP dialog
	// ends in a footer of its own, so text it quotes cannot stand in for this.
	questionFooter = lazyregexp.New(`^  ↑/↓ to navigate · (?:←/→ to switch · )?(?:enter to select|space to toggle|enter to (?:submit|confirm)(?: · ctrl\+g to edit in [^·]{1,40})?) · esc to cancel$`)
	// The free-text row while nothing is typed in it, or the review page's
	// submit row. Every untouched page of the dialog has one of the two.
	questionUntouched = lazyregexp.New(`^\s+(?:❯ )?\d+\. (?:(?:\[ \] )?Type something else|Submit answers)$`)
	// A numbered option row, and the row that counts the options a short
	// terminal hides.
	questionOption = lazyregexp.New(`^\s+(?:[❯↑↓] )?(\d+)\. `)
	questionHidden = lazyregexp.New(`^\s*\+\d+ more option`)
)

// questionPicked marks an option someone has toggled, and the tab of a
// question that has an answer.
const questionPicked = "✔"

// UntouchedQuestion reports whether text ends in a question dialog that
// nobody has started to answer. When it does not, reason says what is missing.
//
// It knows only Claude Code's dialog. Like every signal here (see the package
// doc) it reads what the terminal shows, so it catches an honest screen, not
// one drawn by a process that writes a false dialog over a real one. In a
// dialog of several questions it sees only the page shown and the tabs, which
// mark an answered question but not text typed on another page.
func UntouchedQuestion(harness, text string) (reason string, ok bool) {
	if harness != "claude" {
		return "only Claude Code's question dialog is recognized, and this worker runs " + harness, false
	}
	rows := strings.Split(strings.TrimRight(text, " \t\r\n"), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " \t\r")
	}
	const none = "the screen does not end in a question dialog"
	last := len(rows) - 1
	if !questionFooter.MatchString(rows[last]) {
		return none, false
	}
	top := last - 1
	for top >= 0 && !questionRule.MatchString(rows[top]) {
		top--
	}
	if top < 0 {
		return none, false
	}
	body := rows[top+1 : last]
	for len(body) > 0 && body[0] == "" {
		body = body[1:]
	}
	if len(body) == 0 || !questionHeader.MatchString(body[0]) {
		return none, false
	}
	untouched, options := false, 0
	for _, row := range body {
		if strings.Contains(row, questionPicked) {
			return "the question shows a ✔, so someone may have started to answer it", false
		}
		// An option out of view may be picked, and nothing else says so.
		m := questionOption.FindStringSubmatch(row)
		if m != nil {
			options++
		}
		if questionHidden.MatchString(row) || (m != nil && m[1] != strconv.Itoa(options)) {
			return "part of the question is scrolled out of view, so an answer may be hidden", false
		}
		untouched = untouched || questionUntouched.MatchString(row)
	}
	if !untouched {
		return "someone may be typing an answer to the question", false
	}
	return "", true
}
