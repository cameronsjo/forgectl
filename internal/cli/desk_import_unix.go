//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// maxChecklistBytes caps the issue text import-linear reads.
const maxChecklistBytes = 1 << 20

// deskImportJSON is `desk import-linear --json`.
type deskImportJSON struct {
	Issue  string           `json:"issue"`
	DryRun bool             `json:"dry_run"`
	Added  []deskImportItem `json:"added"`
	// Known are the items whose key is already on an ask.
	Known []deskImportItem `json:"known"`
	// Left are the items an open-ask limit or a failed write kept out.
	Left []deskImportItem `json:"left"`
	// Skipped are the items under no bucket heading, and the repeats of an
	// earlier item's text.
	Skipped []deskImportSkip `json:"skipped"`
	// Empty counts the unchecked items with no text.
	Empty int `json:"empty"`
}

type deskImportItem struct {
	ID     string     `json:"id,omitempty"`
	Bucket ask.Bucket `json:"bucket"`
	Title  string     `json:"title"`
}

type deskImportSkip struct {
	Heading string `json:"heading"`
	Title   string `json:"title"`
	// Reason is skipNoBucket or skipRepeat.
	Reason string `json:"reason"`
}

const (
	skipNoBucket = "no_bucket"
	skipRepeat   = "repeat"
)

func runDeskImportLinear(cmd *cobra.Command, dirFlag, rawIssue string, o deskImportOpts) error {
	issue, err := ask.ParseLinearIssue(rawIssue)
	if err != nil {
		return deskUsage("desk import-linear: %w", err)
	}
	var fallback ask.Bucket
	if o.bucket != "" {
		if fallback, err = ask.ParseBucket(o.bucket); err != nil {
			return deskUsage("desk import-linear: --bucket: %w", err)
		}
	}
	text, err := readChecklist(o.file)
	if err != nil {
		return deskUsage("desk import-linear: %w", err)
	}
	from := o.from
	if from == "" {
		from = defaultAskFrom(deskGetenv)
	}
	asker, err := deskAskerToken(deskGetenv)
	if err != nil {
		return err
	}
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		return runDeskAsksRemoteAs(cmd, remote, "desk import-linear", asker, importRemoteWords(issue, o, from), strings.NewReader(text),
			"the import did not finish; it is safe to run again")
	}

	list := ask.ParseChecklist(text)
	if len(list.Items)+list.Checked+list.Empty == 0 {
		return errors.New(`desk import-linear: the text holds no checklist item ("- [ ] …"); pass the issue's description as markdown`)
	}
	out := deskImportJSON{Issue: issue.URL, DryRun: o.dryRun, Empty: list.Empty, Added: []deskImportItem{}, Known: []deskImportItem{}, Left: []deskImportItem{}, Skipped: []deskImportSkip{}}
	var asks []ask.Ask
	taken := map[string]bool{} // the keys of the items in asks
	for _, it := range list.Items {
		bucket := it.Bucket
		if bucket == "" {
			bucket = fallback
		}
		if bucket == "" {
			out.Skipped = append(out.Skipped, deskImportSkip{Heading: it.Heading, Title: it.Title, Reason: skipNoBucket})
			continue
		}
		if taken[it.Key] {
			out.Skipped = append(out.Skipped, deskImportSkip{Heading: it.Heading, Title: it.Title, Reason: skipRepeat})
			continue
		}
		taken[it.Key] = true
		asks = append(asks, ask.Ask{
			Title: it.Title, Steps: it.Steps, Bucket: bucket, From: from, Asker: asker,
			Links: []ask.Link{issue.SourceLink(it.Key)},
		})
	}

	res, importErr := importAsks(dirFlag, asks, o.dryRun)
	if errors.Is(importErr, ask.ErrInvalid) {
		return deskUsage("desk import-linear: %w", importErr)
	}
	for _, a := range res.Known {
		out.Known = append(out.Known, deskImportItem{Bucket: a.Bucket, Title: a.Title})
	}
	for _, a := range res.Added {
		out.Added = append(out.Added, deskImportItem{ID: a.ID, Bucket: a.Bucket, Title: a.Title})
	}
	for _, a := range res.Left {
		out.Left = append(out.Left, deskImportItem{Bucket: a.Bucket, Title: a.Title})
	}
	limited := errors.Is(importErr, ask.ErrTooMany)
	if importErr != nil && !limited && len(res.Added) == 0 {
		return fmt.Errorf("desk import-linear: %w", importErr)
	}
	if importErr != nil {
		importErr = fmt.Errorf("desk import-linear: %w", importErr)
	}
	if o.asJSON {
		// The object goes out even when the import stopped part way: it says
		// which asks were recorded. For a limit it says everything; a failed
		// write's error still follows on stderr.
		if err := termsafe.JSONEncoder(cmd.OutOrStdout()).Encode(out); err != nil {
			return err
		}
		return jsonVerdict(importErr, limited)
	}
	if err := writeDeskImport(cmd, out); err != nil {
		return err
	}
	return importErr
}

// importAsks opens the store and imports asks. A dry run opens it read-only,
// so it creates nothing.
func importAsks(dirFlag string, asks []ask.Ask, dryRun bool) (ask.ImportResult, error) {
	if !dryRun {
		s, _, err := openAskStore(dirFlag)
		if err != nil {
			return ask.ImportResult{}, err
		}
		return s.Import(asks, false)
	}
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return ask.ImportResult{}, err
	}
	s, err := ask.OpenReadOnly(dir, ask.WithClock(deskNow))
	if err != nil {
		return ask.ImportResult{}, err
	}
	return s.Import(asks, true)
}

func writeDeskImport(cmd *cobra.Command, out deskImportJSON) error {
	w := &stickyWriter{w: cmd.OutOrStdout()}
	for _, a := range out.Added {
		id := a.ID
		if out.DryRun {
			id = "(dry run)"
		}
		w.printf("%s  %-8s  %s\n", id, a.Bucket, safeText(a.Title))
	}
	verb := "added"
	if out.DryRun {
		verb = "would_add"
	}
	w.printf("%s=%d\nknown=%d\nleft=%d\nskipped=%d\n", verb, len(out.Added), len(out.Known), len(out.Left), len(out.Skipped))
	e := &stickyWriter{w: cmd.ErrOrStderr()}
	if len(out.Known) > 0 {
		e.printf("note: %s already asked; reword an item to ask it again:\n", plural(len(out.Known), "item was", "items were"))
		for _, k := range out.Known {
			e.printf("  %s\n", safeText(k.Title))
		}
	}
	writeDeskImportSkips(e, out.Skipped, skipNoBucket, "under no bucket heading; pass --bucket to import")
	writeDeskImportSkips(e, out.Skipped, skipRepeat, "a repeat of an earlier item's text; word them differently to ask each")
	if out.Empty > 0 {
		e.printf("note: %s no text and cannot be an ask\n", plural(out.Empty, "unchecked item has", "unchecked items have"))
	}
	return errors.Join(w.err, e.err)
}

// writeDeskImportSkips lists the skipped items that have one reason.
func writeDeskImportSkips(e *stickyWriter, skipped []deskImportSkip, reason, why string) {
	var lines []string
	for _, s := range skipped {
		if s.Reason != reason {
			continue
		}
		heading := "(no heading)"
		if s.Heading != "" {
			heading = safeLabel(s.Heading)
		}
		lines = append(lines, fmt.Sprintf("  %s: %s\n", heading, safeText(s.Title)))
	}
	if len(lines) > 0 {
		e.printf("note: %s %s:\n%s", plural(len(lines), "item is", "items are"), why, strings.Join(lines, ""))
	}
}

// readChecklist reads the issue text from path, or stdin for "-".
func readChecklist(path string) (string, error) {
	r := deskAskStdin
	if path == "-" {
		if deskStdinIsTerminal() {
			return "", errors.New("give the issue's description on stdin or with --file; stdin is a terminal")
		}
	} else {
		f, err := os.Open(path) //nolint:gosec // G304: the caller names its own file
		if err != nil {
			return "", fmt.Errorf("--file: %w", termsafe.Error(err))
		}
		defer f.Close() //nolint:errcheck // read-only
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxChecklistBytes+1))
	switch {
	case err != nil:
		return "", fmt.Errorf("--file: %w", termsafe.Error(err))
	case len(data) > maxChecklistBytes:
		return "", fmt.Errorf("the text is larger than %d MiB", maxChecklistBytes>>20)
	case !utf8.Valid(data):
		return "", errors.New("the text is not UTF-8")
	}
	return string(data), nil
}

// importRemoteWords are the remote words for desk import-linear; the text
// travels on ssh's stdin.
func importRemoteWords(issue ask.LinearIssue, o deskImportOpts, from string) []string {
	w := []string{"import-linear", "--file=-"}
	if o.bucket != "" {
		w = append(w, "--bucket="+o.bucket)
	}
	if from != "" {
		w = append(w, "--from="+from)
	}
	if o.dryRun {
		w = append(w, "--dry-run")
	}
	if o.asJSON {
		w = append(w, "--json")
	}
	return append(w, "--", issue.URL)
}
