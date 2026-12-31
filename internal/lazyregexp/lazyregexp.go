// Package lazyregexp declares package-level patterns that compile on first use.
//
// A package-level regexp.MustCompile runs before main on every forgectl
// command, whether or not that command matches anything. Together they took
// about half the start time of a command as small as --version
// (forgectl#1512). TestPackagePatternsAreLazy, at the repo root, keeps new
// ones out.
package lazyregexp

import (
	"os"
	"regexp"
	"strings"
	"sync"
)

// Regexp is a pattern compiled the first time a method needs it. It carries
// only the regexp.Regexp methods forgectl calls; add a forwarding method when
// a caller needs another. It is safe for concurrent use. A nil *Regexp is not
// a pattern: its methods panic, like a nil *regexp.Regexp's.
type Regexp struct {
	pattern string
	compile func() *regexp.Regexp
}

// underTest reports a `go test` binary, by the name go gives it. Importing
// testing to ask would link its flags into forgectl.
var underTest = len(os.Args) > 0 && strings.HasSuffix(strings.TrimSuffix(os.Args[0], ".exe"), ".test")

// New returns the lazy form of regexp.MustCompile(pattern). A pattern that
// does not compile panics on first use, so in a test binary New compiles at
// once: a bad pattern fails its package's tests even if none of them uses it.
func New(pattern string) *Regexp {
	re := &Regexp{
		pattern: pattern,
		compile: sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(pattern) }),
	}
	if underTest {
		re.compile()
	}
	return re
}

// FindAllString forwards to [regexp.Regexp.FindAllString].
func (r *Regexp) FindAllString(s string, n int) []string {
	return r.compile().FindAllString(s, n)
}

// FindAllStringIndex forwards to [regexp.Regexp.FindAllStringIndex].
func (r *Regexp) FindAllStringIndex(s string, n int) [][]int {
	return r.compile().FindAllStringIndex(s, n)
}

// FindAllStringSubmatch forwards to [regexp.Regexp.FindAllStringSubmatch].
func (r *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	return r.compile().FindAllStringSubmatch(s, n)
}

// FindString forwards to [regexp.Regexp.FindString].
func (r *Regexp) FindString(s string) string { return r.compile().FindString(s) }

// FindStringSubmatch forwards to [regexp.Regexp.FindStringSubmatch].
func (r *Regexp) FindStringSubmatch(s string) []string { return r.compile().FindStringSubmatch(s) }

// FindSubmatch forwards to [regexp.Regexp.FindSubmatch].
func (r *Regexp) FindSubmatch(b []byte) [][]byte { return r.compile().FindSubmatch(b) }

// MatchString forwards to [regexp.Regexp.MatchString].
func (r *Regexp) MatchString(s string) bool { return r.compile().MatchString(s) }

// ReplaceAllLiteralString forwards to [regexp.Regexp.ReplaceAllLiteralString].
func (r *Regexp) ReplaceAllLiteralString(src, repl string) string {
	return r.compile().ReplaceAllLiteralString(src, repl)
}

// ReplaceAllString forwards to [regexp.Regexp.ReplaceAllString].
func (r *Regexp) ReplaceAllString(src, repl string) string {
	return r.compile().ReplaceAllString(src, repl)
}

// ReplaceAllStringFunc forwards to [regexp.Regexp.ReplaceAllStringFunc].
func (r *Regexp) ReplaceAllStringFunc(src string, repl func(string) string) string {
	return r.compile().ReplaceAllStringFunc(src, repl)
}

// String forwards to [regexp.Regexp.String] without compiling the pattern.
func (r *Regexp) String() string { return r.pattern }
