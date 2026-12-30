package termsafe_test

import (
	"bytes"
	"testing"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

func TestCleanLineMaxAndValidators(t *testing.T) {
	if got := termsafe.CleanLineMax("  two\n\t\u202e\u200blines  ", 0); got != "two lines" {
		t.Errorf("CleanLineMax = %q, want %q", got, "two lines")
	}
	if got := termsafe.CleanLineMax("ab   cdef", 4); got != "ab…" {
		t.Errorf("CleanLineMax(4) = %q, want %q", got, "ab…")
	}
	if !termsafe.ValidSingleLine("plain-title 123") || !termsafe.ValidSingleLine("warn \u26a0\ufe0f") ||
		termsafe.ValidSingleLine("has\nnewline") || termsafe.ValidSingleLine("bidi\u202e") ||
		termsafe.ValidSingleLine("zw\u200bj") || termsafe.ValidSingleLine("ls\u2028") {
		t.Error("ValidSingleLine misclassified input")
	}
	if got := termsafe.StripFormatKeeping("a\u200b\tb\nc\u202e\ufe0f", true, true); got != "a\tb\nc\ufe0f" {
		t.Errorf("StripFormatKeeping = %q", got)
	}
	if !termsafe.ValidMultiLine("line1\n\tline2") || termsafe.ValidMultiLine("c1\u009b31m") {
		t.Error("ValidMultiLine misclassified input")
	}
}

func TestStripANSIAndTrailingTrimWriter(t *testing.T) {
	in := "\x1b]0;title\x07\x1b[31mFAIL\x1b[0m \u009b1mbold\u009dt\a\x1bM"
	if got := termsafe.StripANSI(in); got != "FAIL bold" {
		t.Errorf("StripANSI(%q) = %q, want %q", in, got, "FAIL bold")
	}

	var buf bytes.Buffer
	w := termsafe.NewTrailingTrimWriter(&buf)
	if _, err := w.Write([]byte("hello   \x1b[0m\nworld\t \n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "hello\x1b[0m\nworld\n" {
		t.Errorf("TrailingTrimWriter = %q, want %q", got, "hello\x1b[0m\nworld\n")
	}
}
