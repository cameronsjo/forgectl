package merge

import (
	"context"
	"os"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
)

// TestLiveRead runs the real reads against cameronsjo/forgectl#1204, the
// merged worker PR the fixtures were captured from. It is read-only
// and runs only with FORGECTL_MERGE_LIVE=1:
//
//	FORGECTL_MERGE_LIVE=1 go test ./internal/surface/merge/ -run TestLiveRead -v
func TestLiveRead(t *testing.T) {
	if os.Getenv("FORGECTL_MERGE_LIVE") != "1" {
		t.Skip("set FORGECTL_MERGE_LIVE=1 to read cameronsjo/forgectl#1204 from GitHub")
	}
	r := Reader{GH: githubauth.Runner(exec.OSRunner{}, githubauth.DefaultHost)}
	snap, err := r.Read(context.Background(), row1204())
	if err != nil {
		t.Fatal(err)
	}
	f := snap.Facts
	if !snap.HasPR || f.PR.Number != 1204 || f.PR.HeadRefOid != head1204 || f.PR.State != "MERGED" {
		t.Fatalf("snapshot %+v", snap)
	}
}
