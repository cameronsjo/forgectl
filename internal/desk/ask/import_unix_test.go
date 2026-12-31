//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func importAsk(key, from string) Ask {
	issue := LinearIssue{ID: "ENG-1", URL: "https://linear.app/acme/issue/ENG-1"}
	return Ask{Title: "item " + key, Bucket: BucketNow, From: from, Links: []Link{issue.SourceLink(key)}}
}

func TestImport_SkipsWhatTheLogHolds(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Import([]Ask{importAsk("a", "w"), importAsk("b", "w")}, false)
	if err != nil || len(res.Added) != 2 || !ValidID(res.Added[0].ID) {
		t.Fatalf("first import = %+v, %v", res, err)
	}
	// An answered ask still counts: it must not be asked again.
	if _, _, _, err := s.Respond(t.Context(), Response{Ask: res.Added[0].ID, Kind: KindDone}); err != nil {
		t.Fatal(err)
	}
	again := []Ask{importAsk("a", "w"), importAsk("b", "w"), importAsk("c", "w")}
	res, err = s.Import(again, true)
	if err != nil || len(res.Added) != 1 || len(res.Known) != 2 {
		t.Fatalf("dry run = %+v, %v", res, err)
	}
	if items, _ := s.Items(); len(items) != 2 {
		t.Fatalf("a dry run recorded an ask: %d items", len(items))
	}
	res, err = s.Import(again, false)
	if err != nil || len(res.Added) != 1 || res.Added[0].Title != "item c" || len(res.Known) != 2 {
		t.Fatalf("second import = %+v, %v", res, err)
	}
}

func TestImport_StopsAtTheLimitAndContinues(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var asks []Ask
	for i := range MaxOpenPerAsker + 3 {
		asks = append(asks, importAsk(fmt.Sprintf("k%02d", i), "w"))
	}
	res, err := s.Import(asks, false)
	if !errors.Is(err, ErrTooMany) || len(res.Added) != MaxOpenPerAsker || len(res.Left) != 3 {
		t.Fatalf("added %d, left %d, err %v", len(res.Added), len(res.Left), err)
	}
	for _, a := range res.Added[:3] {
		if _, _, _, err := s.Respond(t.Context(), Response{Ask: a.ID, Kind: KindDone}); err != nil {
			t.Fatal(err)
		}
	}
	res, err = s.Import(asks, false)
	if err != nil || len(res.Added) != 3 || len(res.Known) != MaxOpenPerAsker {
		t.Fatalf("the rerun added %d, known %d, err %v", len(res.Added), len(res.Known), err)
	}
}

func TestImport_ChecksEveryAskFirst(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bad := importAsk("b", "w")
	bad.Title = ""
	if _, err := s.Import([]Ask{importAsk("a", "w"), bad}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if _, err := s.Import([]Ask{{Title: "x", Bucket: BucketNow}}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an ask with no source link: err = %v, want ErrInvalid", err)
	}
	if items, _ := s.Items(); len(items) != 0 {
		t.Fatalf("a refused import recorded %d asks", len(items))
	}
}

func TestImport_TwoAtOnceRecordEachItemOnce(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			s, err := Open(dir)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := s.Import([]Ask{importAsk("a", fmt.Sprint(i)), importAsk("b", fmt.Sprint(i))}, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	if items, err := s.Items(); err != nil || len(items) != 2 {
		t.Fatalf("%d asks recorded, want 2 (%v)", len(items), err)
	}
	if _, err := s.Import([]Ask{importAsk("c", "")}, false); err == nil {
		t.Fatal("a read-only store imported an ask")
	}
}
