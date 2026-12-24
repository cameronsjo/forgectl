//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"errors"
	"fmt"
)

// ImportResult is what [Store.Import] did with each ask, in order.
type ImportResult struct {
	// Added are the asks recorded, with their ids and times.
	Added []Ask
	// Known are the asks whose source link the log already holds, whatever
	// became of that ask: an answered one is not asked again.
	Known []Ask
	// Left are the asks not recorded because of an open-ask limit, or
	// because a write failed at the first of them.
	Left []Ask
}

// Import records the asks whose source link, each one's first link, is on no
// ask in the log. The check and the appends happen under one lock, so two
// imports at once cannot record an item twice. It stops adding at the same
// open-ask limits as [Store.Add] and returns ErrTooMany with the rest in
// Left; a later run continues from there. With dryRun it records nothing, and
// the asks in Added have no id. Every ask is checked before any is recorded.
func (s *Store) Import(asks []Ask, dryRun bool) (ImportResult, error) {
	checked := make([]Ask, len(asks))
	for i, a := range asks {
		if len(a.Links) == 0 {
			return ImportResult{}, invalid("imported ask %d has no source link", i+1)
		}
		n, err := Normalize(a)
		if err != nil {
			return ImportResult{}, fmt.Errorf("item %d: %w", i+1, err)
		}
		checked[i] = n
	}
	var res ImportResult
	run := func() error {
		recs, err := s.Records()
		if err != nil {
			return err
		}
		usedIDs, sources := map[string]bool{}, map[string]bool{}
		for _, r := range recs {
			if r.Ask == nil {
				continue
			}
			usedIDs[r.Ask.ID] = true
			for _, l := range r.Ask.Links {
				sources[l.URL] = true
			}
		}
		total, byAsker := 0, map[string]int{}
		for _, it := range Fold(recs, s.now()) {
			if !it.State.Terminal() {
				total++
				byAsker[it.Ask.From]++
			}
		}
		for i, a := range checked {
			src := a.Links[0].URL
			switch {
			case sources[src]:
				res.Known = append(res.Known, a)
				continue
			case total >= MaxOpenAsks || byAsker[a.From] >= MaxOpenPerAsker:
				res.Left = append(res.Left, a)
				continue
			}
			if !dryRun {
				a.ID, err = newID("ask-", func(id string) bool { return usedIDs[id] })
				if err != nil {
					return err
				}
				a.At = s.now().UTC()
				if err := s.appendRecord(Record{Ask: &a}, maxAskLogBytes); err != nil {
					res.Left = append(res.Left, checked[i:]...)
					return err
				}
				usedIDs[a.ID] = true
			}
			sources[src] = true
			total++
			byAsker[a.From]++
			res.Added = append(res.Added, a)
		}
		if len(res.Left) > 0 {
			return fmt.Errorf("%w: the limit is %d for one asker and %d for the desk; answer some and import again to add the rest", ErrTooMany, MaxOpenPerAsker, MaxOpenAsks)
		}
		return nil
	}
	if dryRun {
		// A dry run reads without the lock, as every reader does.
		err := run()
		return res, err
	}
	if s.readOnly {
		return res, errors.New("ask: the store was opened read-only")
	}
	err := s.withLock(run)
	return res, err
}
