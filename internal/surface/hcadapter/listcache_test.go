package hcadapter

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

type lockedHC struct {
	mu          sync.Mutex
	coreID      string
	terminals   map[string]string
	lsReply     string
	lsFail      bool
	lsTruncated bool
	verbs       []string
	gets        []string
}

func (l *lockedHC) RunSensitive(_ context.Context, cmd exec.SensitiveCommand) (exec.SensitiveResult, error) {
	verb := verbOf(cmd)
	l.mu.Lock()
	l.verbs = append(l.verbs, verb)
	coreID := l.coreID
	lsReply, lsFail, lsTruncated := l.lsReply, l.lsFail, l.lsTruncated
	var getAddr, getReply string
	var getFound bool
	if verb == "get" {
		last := cmd.Args[len(cmd.Args)-1]
		for i := 1; i <= 20; i++ {
			cand := "t" + strconv.Itoa(i)
			if last.Equal(exec.Opaque(cand)) {
				getAddr = cand
				break
			}
		}
		l.gets = append(l.gets, getAddr)
		getReply, getFound = l.terminals[getAddr]
	}
	l.mu.Unlock()

	switch verb {
	case "server":
		return ok(`{"core":{"id":"` + coreID + `","name":"m"},"version":"0.1.21"}`), nil
	case "ls":
		if !slices.ContainsFunc(cmd.Args, exec.MustFixed("--all").Equal) {
			return fail(cmd.Kind, `{"error":{"kind":"invalid_params","message":"missing --all"}}`, 1)
		}
		if lsFail {
			return fail(cmd.Kind, `{"error":{"kind":"internal","message":"boom"}}`, 1)
		}
		if lsTruncated {
			return exec.SensitiveResult{
				Stdout: exec.BoundedOutputForTest([]byte(lsReply), exec.OutputOverflowed),
				Stderr: exec.BoundedOutputForTest(nil, exec.OutputComplete),
			}, nil
		}
		return ok(lsReply), nil
	case "get":
		if getFound {
			return ok(getReply), nil
		}
		return fail(cmd.Kind, `{"error":{"kind":"not_found","message":"no terminal"}}`, 3)
	}
	return fail(cmd.Kind, `{"error":{"kind":"internal","message":"unscripted"}}`, 1)
}

func makeTestRef(t *testing.T, coreID, addr string, createdMS int64) (backend.Ref, backend.RecoveryTag) {
	t.Helper()
	server, err := backend.FingerprintHcCore("default", coreID)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	id, err := backend.NewHcIdentity(addr, createdMS)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := backend.NewHcRef(backend.HcDefaultSessionServer(), server, tag, id)
	if err != nil {
		t.Fatal(err)
	}
	return ref, tag
}

// TestListPrefilterCoalescesThirteenGoneRowsToTwoSpawns pins Rank 2: probing 13
// closed/gone worker rows concurrently runs 1 `hc server status --json` and 1
// `hc ls --all --json` (2 spawns total instead of 26) and 0 `hc get` calls.
func TestListPrefilterCoalescesThirteenGoneRowsToTwoSpawns(t *testing.T) {
	h := &lockedHC{
		coreID:    "core1",
		terminals: map[string]string{},
		lsReply:   `{"hidden_finished":0,"terminals":[{"address":"t20"},{"address":"m5/t1"}]}`,
	}
	a, err := New(h, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	a.EnableListPrefilter()

	const rows = 13
	refs := make([]backend.Ref, rows)
	for i := range refs {
		refs[i], _ = makeTestRef(t, "core1", fmt.Sprintf("t%d", i+1), int64(1700000000000+i))
	}

	results := make([]backend.ProbeResult, rows)
	var wg sync.WaitGroup
	for i := range refs {
		wg.Go(func() {
			results[i] = a.Probe(t.Context(), refs[i])
		})
	}
	wg.Wait()

	for i, res := range results {
		if res.State() != backend.ProbeGone {
			t.Errorf("row %d: Probe = %v, want gone", i, res.State())
		}
		if _, fin := res.Finished(); fin {
			t.Errorf("row %d: absent terminal reported Finished", i)
		}
	}
	if len(h.verbs) != 2 || !slices.Contains(h.verbs, "server") || !slices.Contains(h.verbs, "ls") {
		t.Fatalf("verbs = %v (gets = %v), want [server ls] and no get", h.verbs, h.gets)
	}
}

// TestListPrefilterStillGetsPresentFinishedAndReusedAddresses proves that any
// address still present in `hc ls --all` goes through `hc get` for full
// `isWorker` ownership/created_ms verification and CleanExit status.
func TestListPrefilterStillGetsPresentFinishedAndReusedAddresses(t *testing.T) {
	liveRef, liveTag := makeTestRef(t, "core1", "t1", 1001)
	finRef, finTag := makeTestRef(t, "core1", "t2", 1002)
	reusedRef, _ := makeTestRef(t, "core1", "t3", 1003)
	goneRef, _ := makeTestRef(t, "core1", "t4", 1004)

	h := &lockedHC{
		coreID:  "core1",
		lsReply: `{"hidden_finished":0,"terminals":[{"address":"t1"},{"address":"t2"},{"address":"t3"}]}`,
		terminals: map[string]string{
			"t1": fmt.Sprintf(`{"address":"t1","created_ms":1001,"state":"live","labels":{%q:%q}}`, ownerLabel, liveTag.OwnershipName()),
			"t2": fmt.Sprintf(`{"address":"t2","created_ms":1002,"state":"finished","exit_code":0,"signal":null,"labels":{%q:%q}}`, ownerLabel, finTag.OwnershipName()),
			"t3": `{"address":"t3","created_ms":9999,"state":"live","labels":{"forgectl.surface":"someone-else"}}`,
		},
	}
	a, err := New(h, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	a.EnableListPrefilter()

	if got := a.Probe(t.Context(), liveRef); got.State() != backend.ProbePresent {
		t.Errorf("live t1: Probe = %v, want present", got.State())
	}
	fin := a.Probe(t.Context(), finRef)
	if code, ok := fin.Finished(); fin.State() != backend.ProbeGone || !ok || code != 0 {
		t.Errorf("finished t2: Probe = %v (finished=%v,%d), want gone with clean exit 0", fin.State(), ok, code)
	}
	if got := a.Probe(t.Context(), reusedRef); got.State() != backend.ProbeIdentityMismatch {
		t.Errorf("reused t3: Probe = %v, want identity-mismatch", got.State())
	}
	if got := a.Probe(t.Context(), goneRef); got.State() != backend.ProbeGone {
		t.Errorf("gone t4: Probe = %v, want gone", got.State())
	}
	if slices.Contains(h.gets, "t4") {
		t.Errorf("gets = %v, want t4 skipped via ls prefilter", h.gets)
	}
	for _, want := range []string{"t1", "t2", "t3"} {
		if !slices.Contains(h.gets, want) {
			t.Errorf("gets = %v, missing %s", h.gets, want)
		}
	}
}

// TestListPrefilterFallsBackWhenListingUnusable ensures a failed, truncated, or
// incomplete `hc ls --all` never fabricates ProbeGone and instead falls back to
// per-row `hc get`.
func TestListPrefilterFallsBackWhenListingUnusable(t *testing.T) {
	liveRef, liveTag := makeTestRef(t, "core1", "t1", 1001)
	goneRef, _ := makeTestRef(t, "core1", "t2", 1002)
	liveJSON := fmt.Sprintf(`{"address":"t1","created_ms":1001,"state":"live","labels":{%q:%q}}`, ownerLabel, liveTag.OwnershipName())

	for name, tc := range map[string]struct {
		fail      bool
		truncated bool
		reply     string
	}{
		"command failed":  {fail: true},
		"truncated":       {truncated: true, reply: `{"hidden_finished":0,"terminals":[]}`},
		"malformed json":  {reply: `not-json`},
		"hidden finished": {reply: `{"hidden_finished":1,"terminals":[]}`},
		"empty address":   {reply: `{"hidden_finished":0,"terminals":[{"address":""}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := &lockedHC{
				coreID:      "core1",
				lsFail:      tc.fail,
				lsTruncated: tc.truncated,
				lsReply:     tc.reply,
				terminals:   map[string]string{"t1": liveJSON},
			}
			a, err := New(h, "/usr/local/bin/hc", func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			a.EnableListPrefilter()

			if got := a.Probe(t.Context(), liveRef); got.State() != backend.ProbePresent {
				t.Errorf("live t1: Probe = %v, want present", got.State())
			}
			if got := a.Probe(t.Context(), goneRef); got.State() != backend.ProbeGone {
				t.Errorf("gone t2: Probe = %v, want gone", got.State())
			}
			if len(h.gets) != 2 {
				t.Errorf("gets = %v, want fallback to both [t1 t2]", h.gets)
			}
		})
	}
}

// TestListPrefilterDoesNotMaskCoreMismatch ensures core identity is checked
// before consulting `hc ls --all`.
func TestListPrefilterDoesNotMaskCoreMismatch(t *testing.T) {
	ref, _ := makeTestRef(t, "core1", "t1", 1001)
	h := &lockedHC{
		coreID:  "other-core",
		lsReply: `{"hidden_finished":0,"terminals":[]}`,
	}
	a, err := New(h, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	a.EnableListPrefilter()

	if got := a.Probe(t.Context(), ref); got.State() != backend.ProbeIdentityMismatch {
		t.Fatalf("Probe = %v, want identity-mismatch", got.State())
	}
	if strings.Contains(strings.Join(h.verbs, ","), "ls") {
		t.Fatalf("verbs = %v, want no ls on mismatched core", h.verbs)
	}
}
