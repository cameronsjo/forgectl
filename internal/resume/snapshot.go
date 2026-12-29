package resume

import (
	"time"
)

// SnapshotResult reports what one capture pass did, so `resume snapshot` can
// say it plainly and the tests can assert on it.
type SnapshotResult struct {
	Sessions int // live sessions written to the store
	Tasks    int // task bodies held after the merge, across all of them
	Learned  int // session → task-directory pairings recorded for the first time
	Pruned   int // stale records retired this pass
	Swept    int // orphaned files deleted this pass — debris, not records
	Errs     []error
}

// Snapshot captures what a live session owns and Claude Code will discard.
//
// It runs from a Stop hook at every turn end, so it is built to be cheap and
// idempotent: one registry directory pass, direct store loads for live
// sessions whenever the daily prune is throttled, and atomic per-session
// writes elided when nothing changed and LastSeen is under 24h old. Nothing
// here can fail a turn — the caller reports errors and still exits 0.
//
// What it captures is exactly what does not survive on its own:
//
//   - the /rename name, which lives only in the live-process registry;
//   - the task bodies, which Claude Code deletes on exit;
//   - the session → task-directory pairing, which nothing on disk records.
//
// Identity is deliberately NOT snapshotted — history.jsonl and the transcripts
// already hold the id, cwd, branch and title indefinitely, and duplicating
// durable data is how a cache starts lying.
func Snapshot(p Paths, now time.Time) SnapshotResult {
	return snapshot(p, now, false)
}

func snapshot(p Paths, now time.Time, forceWrite bool) SnapshotResult {
	var res SnapshotResult
	live, holders := readLiveRegistry(p)
	willPrune := p.StoreDir != "" && !p.NoPrune && !prunedRecently(p.StoreDir, now)

	loadStore := func(entries []RegistryEntry) map[string]*Record {
		if willPrune {
			return LoadAll(p.StoreDir)
		}
		return loadForEntries(p.StoreDir, entries)
	}

	store := loadStore(live)
	settled := partlyEmptiedFor(p, live, holders, store)
	if len(settled) > 0 {
		settleWait()
		holders = liveHolders(p)
		live = LiveEntries(p)
		store = loadStore(live)
	}

	claimed := claimsFrom(store)
	allClaims := willPrune
	ensureClaims := func() {
		if allClaims {
			return
		}
		allClaims = true
		for dir, owner := range claimsFrom(LoadAll(p.StoreDir)) {
			if _, ok := claimed[dir]; !ok {
				claimed[dir] = owner
			}
		}
	}

	var teams teamDirIndex
	parked := LoadParked(p.StoreDir)
	keep := make(map[string]bool, len(live))
	for _, e := range live {
		prior, hadPrior := store[e.SessionID]

		rec := &Record{ID: e.SessionID, Cwd: e.Cwd, Version: e.Version, LastSeen: now}
		if hadPrior {
			rec.Branch = prior.Branch
			rec.TaskDir = prior.TaskDir
		}
		if e.Name != "" {
			rec.Name, rec.NameSource = e.Name, NameFromRename
		} else if hadPrior {
			rec.Name, rec.NameSource = prior.Name, prior.NameSource
		}

		priorDir := ""
		if hadPrior {
			priorDir = prior.TaskDir
		}
		dir := resolveTaskDirWith(p, e.SessionID, e.Cwd, priorDir, claimed, ensureClaims, &teams)
		if dir != "" {
			rec.TaskDir = dir
			if priorDir != dir {
				res.Learned++
				// Claim it for the rest of this pass, so two live
				// sessions in one checkout cannot both resolve to it.
				claimed[dir] = e.SessionID
			}
		}

		st := reconcileTasks(p, e, prior, dir, holders[e.SessionID], settled[e.SessionID], now)
		rec.Proc, rec.Tasks, rec.SeenTasks, rec.EmptySince = st.Proc, st.Tasks, st.SeenTasks, st.EmptySince

		// Claimed before the write, not after. A Save that fails must still
		// take this id off the prune table — a record this pass could not
		// rewrite is the last one it may delete.
		keep[e.SessionID] = true
		if err := unmarkResumedFrom(p.StoreDir, parked, e); err != nil {
			res.Errs = append(res.Errs, err)
		}
		if !forceWrite && recordUnchanged(prior, rec, now) {
			res.Sessions++
			res.Tasks += len(rec.Tasks)
			continue
		}
		if err := Save(p.StoreDir, rec); err != nil {
			res.Errs = append(res.Errs, err)
			continue
		}
		res.Sessions++
		res.Tasks += len(rec.Tasks)
	}
	// Kept as two numbers, never one. "Retired 3 stale records" and "deleted 3
	// files as debris" are different events with different blast radii, and a
	// sum makes them indistinguishable after the fact — which is exactly the
	// question anyone asks first when a record they wanted is gone.
	if willPrune {
		pr := Prune(p, store, keep, now)
		res.Pruned, res.Swept = pr.Removed, pr.Orphans
		res.Errs = append(res.Errs, pr.Errs...)
	}
	return res
}

// CaptureState reports how many sessions are live right now and how many
// records the snapshot store holds — the two numbers that decide whether
// capture is actually wired.
//
// It exists because a missing Stop hook is otherwise undetectable: Snapshot
// always exits 0 by design, so nothing distinguishes "never ran" from "ran and
// found nothing" until a session exits and takes its tasks with it. Live
// sessions beside an empty store is the signature.
func CaptureState(p Paths) (live, stored int) {
	return len(LiveEntries(p)), len(LoadAll(p.StoreDir))
}

// RestoreFor puts a session's snapshotted tasks back where the resumed session
// will read them, and reports what it did.
//
// The target is the per-session directory (tasks/<id>), not necessarily the
// one the tasks were captured from: a resumed session keeps its session id, so
// that is the directory it reads. A snapshot taken from a team directory is
// therefore replayed INTO the per-session directory, which is what makes rescue
// work across the team dialect at all.
func RestoreFor(p Paths, id string) (RestoreResult, error) {
	rec, ok := Load(p.StoreDir, id)
	if !ok || len(rec.Tasks) == 0 {
		return RestoreResult{}, nil
	}
	target := TaskDirFor(p, id)
	res, err := Restore(target, rec.Tasks)
	if err == nil {
		markRestored(p, rec, target)
	}
	return res, err
}
