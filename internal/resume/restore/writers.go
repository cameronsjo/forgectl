// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

// WriterStatus compares, for one harness, the live terminals running it with
// the ones carrying a session label a restore can use.
type WriterStatus struct {
	Harness string `json:"harness"`
	Running int    `json:"running"`
	Labeled int    `json:"labeled"`
}

// Wired reports whether the harness's writer shows signs of life: nothing is
// running, or at least one running session is labelled. A session labels
// itself on its first turn, so a few unlabelled ones are normal; none at all
// with sessions running means the writer is not installed.
func (w WriterStatus) Wired() bool { return w.Running == 0 || w.Labeled > 0 }

// CheckWriters reports every harness, in Harnesses order.
func CheckWriters(terms []Terminal) []WriterStatus {
	out := make([]WriterStatus, len(Harnesses))
	idx := map[string]int{}
	for i, h := range Harnesses {
		out[i] = WriterStatus{Harness: h}
		idx[h] = i
	}
	for _, t := range terms {
		kind := t.RunningKind()
		i, ok := idx[kind]
		if !ok {
			continue
		}
		out[i].Running++
		if id, ok := t.Identity(); ok && id.Kind == kind {
			out[i].Labeled++
		}
	}
	return out
}
