//go:build unix

package desk

import (
	"fmt"
	"strings"
)

const ttyDevice = "/dev/tty"

// ttyStdinWarnings are the planner warnings for a TTY item's script: one per
// line that redirects a command's stdin from /dev/tty. The item already runs
// on its own pty, so the redirect adds nothing, and on macOS a runtime that
// registers stdin with kqueue (Bun) fails at once on /dev/tty with EINVAL.
// Lines are counted in script, the file as the caller wrote it.
func ttyStdinWarnings(script []byte) []string {
	var out []string
	for _, n := range ttyStdinLines(string(script)) {
		out = append(out, fmt.Sprintf("line %d redirects stdin from %s, but a TTY item already has a terminal on stdin; drop the redirect (on macOS it can crash the command at once, as it does Bun)", n, ttyDevice))
	}
	return out
}

// redirTarget says what the next word is, after a redirection operator.
type redirTarget int

const (
	targetNone    redirTarget = iota // an ordinary word
	targetStdin                      // the file stdin is read from
	targetHeredoc                    // a here-document's delimiter
	targetOther                      // any other redirection's target
)

type heredoc struct {
	delim     string
	stripTabs bool
}

// shellScan is the state of one pass of ttyStdinLines over a script.
type shellScan struct {
	word   strings.Builder
	inWord bool
	target redirTarget
	docs   []heredoc // here-documents whose bodies start at the next newline
	strip  bool      // the pending here-document is <<-

	// The simple command being read.
	name      string // its first word; "" until one is seen
	compound  bool   // it follows a ")", so a redirect applies to that group
	redirLine int    // the line of its first stdin redirect from /dev/tty, else 0

	opLine int // the line of the redirection operator last read
	lines  []int
}

// ttyStdinLines returns the 1-based lines of script on which a command's stdin
// is redirected from /dev/tty, each once, in order. A redirect on ":", "true"
// or no command at all only checks that a terminal is there and is left out.
//
// debt: a small lexer, not a shell parser. It does not look inside quoted text
// (bash -c '…', "$(…)"); use a real parser if a missed redirect matters, which
// it does not while this only warns.
func ttyStdinLines(script string) []int {
	var s shellScan
	line := 1
	for i := 0; i < len(script); i++ {
		c, rest := script[i], script[i+1:]
		switch {
		case c == '\n':
			s.endCommand()
			line++
			skipped := s.skipHeredocs(rest)
			line += strings.Count(rest[:skipped], "\n")
			i += skipped
		case c == ' ' || c == '\t':
			s.endWord()
		case c == '#' && !s.inWord:
			if n := strings.IndexByte(rest, '\n'); n >= 0 {
				i += n
			} else {
				i = len(script)
			}
		case c == '\\':
			if strings.HasPrefix(rest, "\n") {
				line++
			} else if rest != "" {
				s.add(rest[:1])
			}
			i++
		case c == '\'' || c == '"':
			ansiC := c == '\'' && strings.HasSuffix(s.word.String(), "$")
			n := quotedLen(rest, c, c == '"' || ansiC)
			s.add(rest[:n])
			line += strings.Count(rest[:n], "\n")
			i += n + 1
		case c == '(' && strings.HasPrefix(rest, "("):
			// Arithmetic: "<<" in it is a shift, not a here-document.
			n := arithmeticLen(rest)
			s.add(rest[:n])
			line += strings.Count(rest[:n], "\n")
			i += n
		case c == ')':
			s.endCommand()
			s.compound = true
		case c == '&' && strings.HasPrefix(rest, ">"): // "&>file"
			s.endWord()
		case strings.IndexByte(";|&(`", c) >= 0:
			s.endCommand()
		case c == '<' || c == '>':
			s.opLine = line
			i += s.redirect(c, rest)
		default:
			s.add(script[i : i+1])
		}
	}
	s.endCommand()
	return s.lines
}

func (s *shellScan) add(text string) {
	s.inWord = true
	s.word.WriteString(text)
}

// redirect reads the redirection operator that starts with c and goes on in
// rest, and returns how many bytes of rest belong to it.
func (s *shellScan) redirect(c byte, rest string) int {
	stdin := c == '<'
	if w := s.word.String(); s.inWord && isRedirFD(w) {
		stdin = stdin && strings.Trim(w, "0") == ""
		s.word.Reset()
		s.inWord = false
	}
	s.endWord()
	s.target = targetOther
	if c == '>' {
		return len(rest) - len(strings.TrimLeft(rest, ">&|"))
	}
	switch {
	case strings.HasPrefix(rest, "<<"): // here-string
		return 2
	case strings.HasPrefix(rest, "<"):
		s.target, s.strip = targetHeredoc, strings.HasPrefix(rest, "<-")
		if s.strip {
			return 2
		}
		return 1
	case strings.HasPrefix(rest, "&"):
		return 1
	case strings.HasPrefix(rest, "("): // process substitution: an argument
		s.target = targetNone
		return 0
	}
	if stdin {
		s.target = targetStdin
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

func (s *shellScan) endWord() {
	if !s.inWord {
		return
	}
	w := s.word.String()
	s.word.Reset()
	s.inWord = false
	target := s.target
	s.target = targetNone
	switch target {
	case targetStdin:
		if w == ttyDevice && s.redirLine == 0 {
			s.redirLine = s.opLine
		}
	case targetHeredoc:
		s.docs = append(s.docs, heredoc{delim: w, stripTabs: s.strip})
	case targetNone:
		if s.name == "" && !precedesCommand(w) {
			s.name = w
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

func (s *shellScan) endCommand() {
	s.endWord()
	presenceCheck := s.name == ":" || s.name == "true" || (s.name == "" && !s.compound)
	if s.redirLine > 0 && !presenceCheck && (len(s.lines) == 0 || s.lines[len(s.lines)-1] != s.redirLine) {
		s.lines = append(s.lines, s.redirLine)
	}
	s.name, s.compound, s.redirLine, s.target = "", false, 0, targetNone
}

// skipHeredocs returns the length of the pending here-documents' bodies, which
// start at text. One that never ends runs to the end of the script, as in bash.
func (s *shellScan) skipHeredocs(text string) int {
	pos := 0
	for _, doc := range s.docs {
		for pos < len(text) {
			l, _, found := strings.Cut(text[pos:], "\n")
			pos += len(l)
			if found {
				pos++
			}
			if doc.stripTabs {
				l = strings.TrimLeft(l, "\t")
			}
			if l == doc.delim {
				break
			}
		}
	}
	s.docs = nil
	return pos
}

// quotedLen is the length of the quoted text at the start of text, up to its
// closing quote, or all of text when it is never closed.
func quotedLen(text string, quote byte, escapes bool) int {
	for i := 0; i < len(text); i++ {
		switch {
		case escapes && text[i] == '\\':
			i++
		case text[i] == quote:
			return i
		}
	}
	return len(text)
}

// arithmeticLen is the length of the rest of an arithmetic "((…))" whose first
// "(" was already read, or all of text when its parentheses never balance.
func arithmeticLen(text string) int {
	depth := 1
	for i := range len(text) {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 {
			return i + 1
		}
	}
	return len(text)
}
