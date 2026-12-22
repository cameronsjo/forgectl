// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/module"
)

// deskTidyMaxPRs bounds the GitHub calls of one tidy; the rest wait for the
// next run.
const deskTidyMaxPRs = 60

// deskTidyJSON is desk tidy's --json object.
type deskTidyJSON struct {
	Withdrawn []deskTidyItem `json:"withdrawn"`
	// Waiting counts the asks whose pull requests have not all merged.
	Waiting int `json:"waiting"`
	// Unread names the pull requests GitHub gave no answer for, and the asks
	// that could not be withdrawn.
	Unread []string `json:"unread"`
}

type deskTidyItem struct {
	Ask    string   `json:"ask"`
	Title  string   `json:"title"`
	Merged []string `json:"merged"`
}

func runDeskTidy(cmd *cobra.Command, deps module.Deps, dirFlag string, asJSON bool) error {
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		words := []string{"tidy"}
		if asJSON {
			words = append(words, "--json")
		}
		return runDeskAsksRemote(cmd, remote, "desk tidy", words, nil, "no ask was withdrawn, unless the connection dropped after it started")
	}
	s, _, err := openAskStore(dirFlag)
	if err != nil {
		return err
	}
	items, err := s.Items()
	if err != nil {
		return fmt.Errorf("desk tidy: %w", err)
	}
	out := deskTidyJSON{Withdrawn: []deskTidyItem{}, Unread: []string{}}
	var named []ask.Item
	for _, it := range items {
		if !it.State.Terminal() && len(it.Ask.UntilMerged) > 0 {
			named = append(named, it)
		}
	}
	if len(named) > 0 {
		if deps.Runner == nil {
			return errors.New("desk tidy: no command runner available")
		}
		host, err := githubauth.ResolveHost(deps.Cfg.Github.Host)
		if err != nil {
			return deskUsage("desk tidy: invalid [github] host")
		}
		tidyAsks(cmd.Context(), s, githubauth.Runner(deps.Runner, host), named, &out)
	}
	if err := printDeskTidy(cmd, out, asJSON); err != nil {
		return err
	}
	if len(out.Unread) > 0 {
		return newSilentCodedError(1)
	}
	return nil
}

// tidyAsks withdraws each of named whose pull requests have all merged. Each
// pull request is read once. One GitHub gives no answer for keeps its ask.
func tidyAsks(ctx context.Context, s *ask.Store, run exec.Runner, named []ask.Item, out *deskTidyJSON) {
	merged := map[string]bool{}
	read := func(ref string) bool {
		if v, ok := merged[ref]; ok {
			return v
		}
		if len(merged) >= deskTidyMaxPRs {
			return false
		}
		yes, err := prMerged(ctx, run, ref)
		if err != nil {
			out.Unread = append(out.Unread, ref)
		}
		merged[ref] = yes
		return yes
	}
	for _, it := range named {
		all := true
		for _, ref := range it.Ask.UntilMerged {
			if !read(ref) {
				all = false
				break
			}
		}
		if !all {
			out.Waiting++
			continue
		}
		// An answer that landed meanwhile stands: the store refuses this one.
		_, _, err := s.Withdraw(ask.WithdrawRequest{Ask: it.Ask.ID, Merged: true})
		switch {
		case errors.Is(err, ask.ErrClosed):
		case err != nil:
			out.Unread = append(out.Unread, it.Ask.ID)
		default:
			out.Withdrawn = append(out.Withdrawn, deskTidyItem{Ask: it.Ask.ID, Title: it.Ask.Title, Merged: it.Ask.UntilMerged})
		}
	}
}

// prMerged reports whether ref (OWNER/REPO#N) has merged.
func prMerged(ctx context.Context, run exec.Runner, ref string) (bool, error) {
	repo, number, ok := ask.ParsePR(ref)
	if !ok {
		return false, fmt.Errorf("%q is not OWNER/REPO#NUMBER", ref)
	}
	got, err := run.Run(ctx, "gh", "api", "repos/"+repo+"/pulls/"+number, "--jq", ".merged")
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(got) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New("gh gave no merged state")
}

func printDeskTidy(cmd *cobra.Command, out deskTidyJSON, asJSON bool) error {
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), out)
	}
	w := &stickyWriter{w: cmd.OutOrStdout()}
	for _, it := range out.Withdrawn {
		w.printf("withdrawn=%s title=%s merged=%s\n", it.Ask, safeText(it.Title), strings.Join(it.Merged, ","))
	}
	for _, u := range out.Unread {
		w.printf("unread=%s\n", safeText(u))
	}
	w.printf("waiting=%d\n", out.Waiting)
	return w.err
}
