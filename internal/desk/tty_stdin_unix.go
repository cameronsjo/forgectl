//go:build unix

package desk

import (
	"fmt"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

const ttyDevice = "/dev/tty"

// assignmentRe matches a "NAME=value" word, which may come before a command.
var assignmentRe = lazyregexp.New(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// ttyStdinWarnings are the warnings for a TTY item's script: one per line that
// redirects a command's stdin from /dev/tty. The item already runs on its own
// pty, so the redirect adds nothing, and on macOS a runtime that registers
// stdin with kqueue (Bun) fails at once on /dev/tty with EINVAL. The exception
// the text names is a command whose stdin the script itself replaced, such as
// a read inside "while …; done < file", which does need the redirect.
// Lines are counted in script, the file as the caller wrote it.
func ttyStdinWarnings(script []byte) []string {
	var out []string
	for _, n := range ttyStdinLines(string(script)) {
		out = append(out, fmt.Sprintf("line %d redirects stdin from %s, but a TTY item already has a terminal on stdin; drop the redirect unless a pipe, a loop's input or exec replaced stdin there (on macOS it can crash the command at once, as it does Bun)", n, ttyDevice))
	}
	return out
}

// ttyStdinLines returns the 1-based lines of script on which a command's stdin
// is redirected from /dev/tty, each once, in order. A redirect on ":", "true"
// or no command at all only checks that a terminal is there and is left out.
//
// debt: a small lexer, not a shell parser. It misses a redirect in a string
// another shell runs (bash -c '…') and in backquotes inside double quotes, and
// an unpaired ")" of a case pattern ends a "$(…)" early; use a real parser if a
// missed redirect matters, which it does not while this only warns.
func ttyStdinLines(script string) []int {
	s := shellScan{text: script, line: 1}
	s.commands(false)
	slices.Sort(s.found)
	return slices.Compact(s.found)
}

// shellScan is one pass over a script, each byte read once.
type shellScan struct {
	text  string
	pos   int
	line  int // the line text[pos] is on
	found []int
}

func (s *shellScan) done() bool { return s.pos >= len(s.text) }

func (s *shellScan) at(prefix string) bool { return strings.HasPrefix(s.text[s.pos:], prefix) }

// skip moves past the next n bytes, or to the end, and returns them.
func (s *shellScan) skip(n int) string {
	t := s.text[s.pos:min(s.pos+n, len(s.text))]
	s.pos += len(t)
	s.line += strings.Count(t, "\n")
	return t
}

// commands reads commands to the end of the text, or, when nested, through the
// ")" that closes the "$(" before them.
func (s *shellScan) commands(nested bool) {
	var c simpleCommand
	depth := 0
	for !s.done() {
		line := s.line
		ch := s.skip(1)
		switch ch {
		case "\n":
			s.endCommand(&c)
			s.skipHeredocs(c.docs)
			c.docs = nil
		case " ", "\t":
			c.endWord()
		case "#":
			if c.inWord {
				c.add(ch)
				break
			}
			for !s.done() && !s.at("\n") {
				s.skip(1)
			}
		case `\`:
			if t := s.skip(1); t != "\n" {
				c.add(t)
			}
		case "'":
			c.add(s.singleQuoted(strings.HasSuffix(c.word.String(), "$")))
		case `"`:
			c.add(s.doubleQuoted())
		case "$":
			c.add(ch)
			s.substitution()
		case "(":
			if s.at("(") {
				s.arithmetic()
				c.add(ch)
				break
			}
			depth++
			s.endCommand(&c)
		case ")":
			s.endCommand(&c)
			if nested && depth == 0 {
				return
			}
			depth--
			c.compound = true
		case "&":
			if s.at(">") { // "&>file"
				c.endWord()
				break
			}
			s.endCommand(&c)
		case ";", "|", "`":
			s.endCommand(&c)
		case "<", ">":
			c.opLine = line
			s.skip(c.redirect(ch, s.text[s.pos:]))
		default:
			c.add(ch)
		}
	}
	s.endCommand(&c)
}

func (s *shellScan) endCommand(c *simpleCommand) {
	c.endWord()
	presenceCheck := c.name == ":" || c.name == "true" || (c.name == "" && !c.compound)
	if c.redirLine > 0 && !presenceCheck {
		s.found = append(s.found, c.redirLine)
	}
	*c = simpleCommand{docs: c.docs}
}

// substitution reads the "(…)" or "((…))" that makes the "$" before it a
// substitution, if there is one.
func (s *shellScan) substitution() {
	switch {
	case s.at("(("):
		s.skip(1)
		s.arithmetic()
	case s.at("("):
		s.skip(1)
		s.commands(true)
	}
}

// arithmetic reads the rest of a "((…))" whose first "(" was already read.
// "<<" in it is a shift, not a here-document.
func (s *shellScan) arithmetic() {
	for depth := 1; depth > 0 && !s.done(); {
		switch s.skip(1) {
		case "(":
			depth++
		case ")":
			depth--
		}
	}
}

// singleQuoted reads through the closing quote and returns the text before it.
// Only "$'…'" has escapes.
func (s *shellScan) singleQuoted(escapes bool) string {
	start := s.pos
	for !s.done() {
		switch ch := s.skip(1); {
		case ch == "'":
			return s.text[start : s.pos-1]
		case ch == `\` && escapes:
			s.skip(1)
		}
	}
	return s.text[start:]
}

// doubleQuoted is singleQuoted for "…", whose substitutions hold commands with
// quotes of their own. Text with a substitution in it is no literal word, so
// only "$" is returned for it: copying it at each level of nesting would make
// the scan quadratic.
func (s *shellScan) doubleQuoted() string {
	start, literal := s.pos, true
	end := len(s.text)
scan:
	for !s.done() {
		switch s.skip(1) {
		case `"`:
			end = s.pos - 1
			break scan
		case `\`:
			s.skip(1)
		case "$":
			before := s.pos
			s.substitution()
			literal = literal && s.pos == before
		}
	}
	if !literal {
		return "$"
	}
	return s.text[start:end]
}

// skipHeredocs reads the bodies of docs, which start here. One that never ends
// runs to the end of the script, as in bash.
func (s *shellScan) skipHeredocs(docs []heredoc) {
	for _, doc := range docs {
		for !s.done() {
			body, _, _ := strings.Cut(s.text[s.pos:], "\n")
			s.skip(len(body) + 1)
			if doc.stripTabs {
				body = strings.TrimLeft(body, "\t")
			}
			if body == doc.delim {
				break
			}
		}
	}
}

type heredoc struct {
	delim     string
	stripTabs bool
}

// redirTarget says what the next word is, after a redirection operator.
type redirTarget int

const (
	targetNone      redirTarget = iota // an ordinary word
	targetStdin                        // the file stdin is read from
	targetHeredoc                      // a here-document's delimiter
	targetHeredocTo                    // the same for "<<-", which strips tabs
	targetOther                        // any other redirection's target
)

// simpleCommand is the command being read.
type simpleCommand struct {
	word   strings.Builder
	inWord bool
	target redirTarget
	docs   []heredoc // here-documents whose bodies start at the next newline

	name      string // its first word; "" until one is seen
	compound  bool   // it follows a ")", so a redirect applies to that group
	opLine    int    // the line of the redirection operator last read
	redirLine int    // the line of its first stdin redirect from /dev/tty, else 0
}

func (c *simpleCommand) add(text string) {
	c.inWord = true
	c.word.WriteString(text)
}

// redirect reads the redirection operator that starts with op and goes on in
// rest, and returns how many bytes of rest belong to it.
func (c *simpleCommand) redirect(op, rest string) int {
	stdin := op == "<"
	if w := c.word.String(); c.inWord && isRedirFD(w) {
		stdin = stdin && strings.Trim(w, "0") == ""
		c.word.Reset()
		c.inWord = false
	}
	c.endWord()
	c.target = targetOther
	if op == ">" {
		return len(rest) - len(strings.TrimLeft(rest, ">&|"))
	}
	switch {
	case strings.HasPrefix(rest, "<<"): // here-string
		return 2
	case strings.HasPrefix(rest, "<-"):
		c.target = targetHeredocTo
		return 2
	case strings.HasPrefix(rest, "<"):
		c.target = targetHeredoc
		return 1
	case strings.HasPrefix(rest, "&"):
		return 1
	case strings.HasPrefix(rest, "("): // process substitution: an argument
		c.target = targetNone
		return 0
	}
	if stdin {
		c.target = targetStdin
	}
	if strings.HasPrefix(rest, ">") { // "<>" opens stdin too
		return 1
	}
	return 0
}

// isRedirFD reports whether w, written right before a redirection operator,
// names its file descriptor: digits, or {var}.
func isRedirFD(w string) bool {
	return strings.Trim(w, "0123456789") == "" || (strings.HasPrefix(w, "{") && strings.HasSuffix(w, "}"))
}

func (c *simpleCommand) endWord() {
	if !c.inWord {
		return
	}
	w, target := c.word.String(), c.target
	c.word.Reset()
	c.inWord, c.target = false, targetNone
	switch target {
	case targetStdin:
		if w == ttyDevice && c.redirLine == 0 {
			c.redirLine = c.opLine
		}
	case targetHeredoc, targetHeredocTo:
		c.docs = append(c.docs, heredoc{delim: w, stripTabs: target == targetHeredocTo})
	case targetNone:
		switch {
		case c.name != "" || assignmentRe.MatchString(w):
		case precedesCommand(w):
			c.compound = false // the ")" before it was a function's "name()"
		default:
			c.name = w
		}
	case targetOther:
	}
}

// precedesCommand reports whether w is a reserved word that a command follows.
func precedesCommand(w string) bool {
	switch w {
	case "if", "elif", "then", "else", "while", "until", "do", "!", "{", "time":
		return true
	}
	return false
}
