package workerwatch

import (
	"context"
	"testing"
)

func intp(n int) *int { return &n }

// A worker whose program exited cleanly (exit 0 or 130, no signal) is a clean
// finish; one that exited any other way, or was killed, is not.
func TestCleanFinish(t *testing.T) {
	for _, c := range []struct {
		name string
		t    Terminal
		want bool
	}{
		{"exit 0", Terminal{State: "finished", ExitCode: intp(0)}, true},
		{"exit 130", Terminal{State: "finished", ExitCode: intp(130)}, true},
		{"exit 1", Terminal{State: "finished", ExitCode: intp(1)}, false},
		{"killed by signal", Terminal{State: "finished", Signal: intp(9)}, false},
		{"exit 0 with a signal", Terminal{State: "finished", ExitCode: intp(0), Signal: intp(9)}, false},
		{"no exit report", Terminal{State: "finished"}, false},
		{"live", Terminal{State: "live", ExitCode: intp(0)}, false},
	} {
		if got := c.t.CleanFinish(); got != c.want {
			t.Errorf("%s: CleanFinish = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCollectorFinishedAndRemoved(t *testing.T) {
	collect := func(c *Collector) Worker {
		return c.Collect(context.Background(), false).Workers[0]
	}
	ended := func(code, sig *int) Terminal {
		return Terminal{Address: "t1", Name: "cos-x", State: "finished", Status: StatusDone, ExitCode: code, Signal: sig}
	}

	t.Run("a clean finish reads finished, with its exit code", func(t *testing.T) {
		hc := &fakeHC{terms: map[string]Terminal{"cos-x": ended(intp(0), nil)}}
		w := collect(&Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}})
		if !w.Finished || w.ExitCode == nil || *w.ExitCode != 0 || w.Removed || w.Gone() {
			t.Fatalf("worker = %+v", w)
		}
	})

	t.Run("exit 1 and a signal are not clean finishes", func(t *testing.T) {
		for name, term := range map[string]Terminal{"exit 1": ended(intp(1), nil), "signal": ended(nil, intp(9))} {
			hc := &fakeHC{terms: map[string]Terminal{"cos-x": term}}
			w := collect(&Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}})
			if w.Finished || w.ExitCode != nil || w.State != "finished" {
				t.Errorf("%s: worker = %+v", name, w)
			}
		}
	})

	t.Run("a clean finish that leaves hc reads finished, removed", func(t *testing.T) {
		hc := &fakeHC{terms: map[string]Terminal{"cos-x": ended(intp(0), nil)}}
		c := &Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}}
		collect(c)
		delete(hc.terms, "cos-x")
		w := collect(c)
		if !w.Gone() || !w.Removed || !w.Finished || w.ExitCode == nil || *w.ExitCode != 0 {
			t.Fatalf("worker = %+v, want gone, removed and finished", w)
		}
	})

	t.Run("a worker seen live at done, then removed, stays gone", func(t *testing.T) {
		hc := &fakeHC{
			terms: map[string]Terminal{"cos-x": {Address: "t1", Name: "cos-x", State: "live", Status: StatusDone}},
		}
		c := &Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}}
		collect(c)
		delete(hc.terms, "cos-x")
		w := collect(c)
		if !w.Gone() || w.Removed || w.Finished {
			t.Fatalf("worker = %+v, want plain gone", w)
		}
	})

	t.Run("a watch started after the removal has no history and reads gone", func(t *testing.T) {
		w := collect(&Collector{HC: &fakeHC{terms: map[string]Terminal{}}, Entries: []Entry{{Name: "cos-x"}}})
		if !w.Gone() || w.Removed || w.Finished {
			t.Fatalf("worker = %+v, want plain gone", w)
		}
	})

	t.Run("a failed exit that leaves hc stays gone", func(t *testing.T) {
		hc := &fakeHC{terms: map[string]Terminal{"cos-x": ended(intp(1), nil)}}
		c := &Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}}
		collect(c)
		delete(hc.terms, "cos-x")
		if w := collect(c); !w.Gone() || w.Removed || w.Finished {
			t.Fatalf("worker = %+v, want plain gone", w)
		}
	})

	t.Run("hc ls without exit info takes it from the cached get", func(t *testing.T) {
		hc := &fakeHC{
			terms: map[string]Terminal{"t1": ended(intp(0), nil)},
			list:  []Terminal{{Address: "t1", Name: "cos-x", State: "finished", Status: StatusDone}},
		}
		w := collect(&Collector{HC: hc, Entries: []Entry{{Name: "cos-x"}}})
		if !w.Finished || w.ExitCode == nil || *w.ExitCode != 0 {
			t.Fatalf("worker = %+v", w)
		}
	})
}
