package termsafe_test

// External test package: termsafetest imports termsafe, so an in-package test
// cannot use AssertInert without an import cycle.

import (
	"testing"

	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
)

func TestQuoteArgv(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"pr", "owner/repo#12"}, "pr owner/repo#12"},
		{[]string{"pr", "https://github.com/o/r/pull/1"}, "pr https://github.com/o/r/pull/1"},
		{[]string{"projects", "clone", "a b"}, "projects clone 'a b'"},
		{[]string{"x", "it's"}, `x 'it'\''s'`},
		{[]string{"x", "$(id)"}, "x '$(id)'"},
		{[]string{"x", "#comment"}, "x '#comment'"},
		{[]string{"x", ""}, "x ''"},
		{[]string{"x", "=ls"}, "x '=ls'"},
		{[]string{"x", "a\x1b[2Jb"}, `x "a\x1b[2Jb"`},
		{[]string{"x", "~x"}, "x '~x'"},
		{[]string{"x", "a\xffb"}, `x "a\xffb"`},
		{[]string{}, ""},
		{nil, ""},
	} {
		if got := termsafe.QuoteArgv(tc.argv); got != tc.want {
			t.Errorf("QuoteArgv(%q) = %q, want %q", tc.argv, got, tc.want)
		}
	}
	termsafetest.AssertInert(t, "QuoteArgv", termsafe.QuoteArgv([]string{"x", termsafetest.Hostile("y")}))
}
