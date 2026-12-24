package docs

import (
	"strings"
	"testing"
)

// vaultHeadings scans body as a vault note, so each heading's Text and Slug
// are the ones the index holds.
func vaultHeadings(t *testing.T, body string) *Doc {
	t.Helper()
	scan, err := scanBodyFor(RootVault, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return &Doc{Headings: scan.headings}
}

// TestMatchFragment_VaultColonIsSpace: Obsidian writes a colon in a heading
// as a space in a link to it, so both spellings reach the heading. An
// exact match anywhere in the note wins over a colon match.
func TestMatchFragment_VaultColonIsSpace(t *testing.T) {
	cases := []struct{ name, body, fragment, want string }{
		{"colon then space", "## Step 1: Install\n", "Step 1 Install", "step-1-install"},
		{"colon as written", "## Step 1: Install\n", "Step 1: Install", "step-1-install"},
		{"no space after colon", "## foo:bar\n", "foo bar", "foobar"},
		{"trailing colon", "## Before you start:\n", "Before you start", "before-you-start"},
		{"case and spacing", "## Step 1: Install\n", "step  1  INSTALL", "step-1-install"},
		{"last nested segment", "## Setup\n\n### Step 1: Install\n", "Setup#Step 1 Install", "step-1-install"},
		{"markup in the heading", "## Run: ==now==\n", "Run now", "run-now"},
		{"markup in the link", "## Run: ==now==\n", "Run ==now==", "run-now"},
		{"markup byte that renders as written", "## Set: snake_case\n", "Set snake_case", "set-snake-case"},
		{"colon only in the link", "## Step 1 Install\n", "Step 1: Install", "step-1-install"},
		{"heading that renders as colons", "## `::`\n", "`::`", "heading"},
		{"first of two colon matches", "## a:b\n\n## a: b\n", "a b", "ab"},
		{"written match wins", "## a: b\n\n## a b\n", "a b", "a-b-1"},
		{"rendered match wins", "## a: b\n\n## a b\n", "==a== b", "a-b-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := matchFragment(RootVault, vaultHeadings(t, c.body), c.fragment, nil)
			if !ok || got != c.want {
				t.Errorf("%q against %q: %q, %v, want %q", c.fragment, c.body, got, ok, c.want)
			}
		})
	}
}

// TestMatchFragment_ColonStaysStrict: only a colon folds, only to a space,
// and only in a vault.
func TestMatchFragment_ColonStaysStrict(t *testing.T) {
	cases := []struct {
		name           string
		kind           RootKind
		body, fragment string
	}{
		{"docs root", RootDocs, "## Step 1: Install\n", "Step 1 Install"},
		{"colon dropped, not spaced", RootVault, "## see foo: bar:baz\n", "see foo barbaz"},
		{"other punctuation", RootVault, "## Step 1. Install\n", "Step 1 Install"},
		{"other punctuation beside a colon", RootVault, "## Step 1: Install, now\n", "Step 1 Install now"},
		{"colon-only fragment", RootVault, "## Step\n\n## :\n", " : :"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, ok := matchFragment(c.kind, vaultHeadings(t, c.body), c.fragment, nil); ok {
				t.Errorf("%q matched %q in %q, want a miss", c.fragment, got, c.body)
			}
		})
	}
}

// TestMatchFragment_ColonNeedsTheParse: a fragment whose markup was not
// parsed gets no colon match either. Its rendered text could be another
// heading's, so docs check must keep calling the link unchecked. A fragment
// with no markup costs no budget and still matches.
func TestMatchFragment_ColonNeedsTheParse(t *testing.T) {
	doc := vaultHeadings(t, "## Set: snake_case\n\n## Step 1: Install\n")
	spent := &fragmentBudget{}
	if got, ok := matchFragment(RootVault, doc, "Set snake_case", spent); ok {
		t.Errorf("over budget: matched %q", got)
	}
	if spent.refused != 1 {
		t.Errorf("refused = %d, want 1", spent.refused)
	}
	if _, ok := matchFragment(RootVault, doc, "Step 1 Install", spent); !ok {
		t.Error("a fragment without markup needs no budget but missed")
	}
	if spent.refused != 1 {
		t.Errorf("refused = %d after a fragment without markup, want 1", spent.refused)
	}

	long := strings.Repeat("a", maxRenderedFragment) + " _b"
	if got, ok := matchFragment(RootVault, vaultHeadings(t, "## "+strings.Replace(long, " ", ": ", 1)+"\n"), long, nil); ok {
		t.Errorf("past maxRenderedFragment: matched %q", got)
	}
}
