// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package creds

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Date is when a slot last changed. OrEarlier means Git can't see further back:
// the clone is shallow there, or one commit re-encrypted many slots at once.
type Date struct {
	At        time.Time
	OrEarlier bool
}

// String renders the day, in the operator's own zone.
func (d Date) String() string {
	if d.At.IsZero() {
		return "unknown"
	}
	day := d.At.Local().Format("2006-01-02")
	if d.OrEarlier {
		return day + " or earlier"
	}
	return day
}

// Git runs git with args and returns its output. remote says that the call
// reaches a remote, or may, so the caller can keep every other one offline.
type Git func(ctx context.Context, remote bool, args ...string) (string, error)

// Runner is the part of the command seam this package uses for everything but
// git. forgectl's own exec.Runner satisfies it. No value ever goes into an
// argument.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// massChange is how many slots one commit must have touched last before its
// date reads as "or earlier": nobody replaces a dozen by hand in one commit,
// and a change of the encryption key rewrites them all.
const massChange = 12

// AddHistory fills Changed from Git, one call for each store.
func (c *Catalog) AddHistory(ctx context.Context, git Git) error {
	for _, store := range c.Stores {
		out, err := git(ctx, false, "-C", c.Root, "blame", "--porcelain", "--", store)
		if err != nil {
			return fmt.Errorf("read the history of %s: %w", store, err)
		}
		lines := parseBlame(out)
		slots := map[string]int{}
		for _, e := range c.Entries {
			if e.Store == store {
				slots[lines[e.Line].commit]++
			}
		}
		for i := range c.Entries {
			e := &c.Entries[i]
			l, ok := lines[e.Line]
			if e.Store != store || !ok || l.at.IsZero() {
				continue
			}
			e.Changed = Date{At: l.at, OrEarlier: l.boundary || slots[l.commit] >= massChange}
		}
	}
	return nil
}

type blameLine struct {
	commit   string
	at       time.Time
	boundary bool
}

// parseBlame reads `git blame --porcelain`. A commit's details come only with
// its first line, so they are kept by commit.
func parseBlame(out string) map[int]blameLine {
	commits := map[string]*blameLine{}
	at := map[int]string{}
	current := ""
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "\t") {
			continue // the file's own text
		}
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 3 && len(fields[0]) >= 40 && isHex(fields[0]):
			current = fields[0]
			if commits[current] == nil {
				commits[current] = &blameLine{commit: current}
			}
			if n, err := strconv.Atoi(fields[2]); err == nil {
				at[n] = current
			}
		case current == "" || len(fields) == 0:
		case fields[0] == "committer-time" && len(fields) == 2:
			// All zeros is a line that isn't committed yet: git gives the time now.
			if n, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				commits[current].at = time.Unix(n, 0)
			}
		case line == "boundary":
			commits[current].boundary = true
		}
	}
	lines := make(map[int]blameLine, len(at))
	for n, commit := range at {
		lines[n] = *commits[commit]
	}
	return lines
}

func isHex(s string) bool {
	return strings.Trim(s, "0123456789abcdef") == ""
}
