//go:build unix

package desk

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testSession = "1e5af1a4-336d-4dd8-98a3-72947b0d8b02"

// Meta's staging and run_by fields survive a JSON round trip under their
// documented keys, and are left out when empty.
func TestMetaStagingFieldsRoundTrip(t *testing.T) {
	m := Meta{Folder: "/work/app", Session: testSession, RunBy: RunByCLI}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	if keys["folder"] != "/work/app" || keys["session"] != testSession || keys["run_by"] != "cli" {
		t.Errorf("meta JSON = %s", data)
	}
	var back Meta
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Folder != m.Folder || back.Session != m.Session || back.RunBy != m.RunBy {
		t.Errorf("round trip = %+v, want %+v", back, m)
	}
	empty, err := json.Marshal(Meta{})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"folder", "session", "run_by"} {
		if strings.Contains(string(empty), `"`+k+`"`) {
			t.Errorf("empty meta carries %q: %s", k, empty)
		}
	}
}

// Add records the stager's folder and session in the item's meta, and the
// facts move with the item when it is claimed.
func TestAddRecordsStagingFacts(t *testing.T) {
	d := openDesk(t)
	d.SetStaging("/work/app", testSession)
	a := addScript(t, d, "hello.sh", "echo hi\n")
	m, ok, err := d.readMeta(DirPending, a.Name)
	if err != nil || !ok {
		t.Fatalf("readMeta: ok=%v err=%v", ok, err)
	}
	if m.Folder != "/work/app" || m.Session != testSession {
		t.Errorf("pending meta folder %q session %q", m.Folder, m.Session)
	}
	if _, err := d.Claim(a.Name, a.SHA256); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	m, ok, err = d.readMeta(DirRunning, a.Name)
	if err != nil || !ok || m.Folder != "/work/app" || m.Session != testSession {
		t.Errorf("running meta %+v ok=%v err=%v", m, ok, err)
	}
}

// A folder that is not absolute, or holds a control, bidi or invisible
// character, and a session id that is not UUID-shaped, are recorded empty.
func TestSetStagingDropsUnsafeValues(t *testing.T) {
	for _, tc := range []struct {
		label, folder, session string
		wantFolder, wantSess   string
	}{
		{"clean", "/work/app", testSession, "/work/app", testSession},
		{"upper-case uuid", "/w", strings.ToUpper(testSession), "/w", strings.ToUpper(testSession)},
		{"relative folder", "work/app", testSession, "", testSession},
		{"empty", "", "", "", ""},
		{"newline", "/work/app\nrm -rf", testSession, "", testSession},
		{"escape", "/work/\x1b[31mapp", testSession, "", testSession},
		{"bidi override", "/work/\u202eppa", testSession, "", testSession},
		{"zero width", "/work/a\u200bpp", testSession, "", testSession},
		{"invalid utf-8", "/work/\xffapp", testSession, "", testSession},
		{"non-uuid session", "/work/app", "not-a-session", "/work/app", ""},
		{"uuid with suffix", "/work/app", testSession + "x", "/work/app", ""},
		{"uuid with newline", "/work/app", testSession + "\n", "/work/app", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			d := openDesk(t)
			d.SetStaging(tc.folder, tc.session)
			a := addScript(t, d, "hello.sh", "echo hi\n")
			m, _, err := d.readMeta(DirPending, a.Name)
			if err != nil {
				t.Fatal(err)
			}
			if m.Folder != tc.wantFolder || m.Session != tc.wantSess {
				t.Errorf("folder %q session %q, want %q %q", m.Folder, m.Session, tc.wantFolder, tc.wantSess)
			}
		})
	}
}

// A claim records who claimed the item: the value SetRunBy set, or nothing
// when none or an unknown one was set.
func TestClaimRecordsRunBy(t *testing.T) {
	for _, tc := range []struct{ set, want string }{
		{RunByDashboard, "dashboard"},
		{RunByCLI, "cli"},
		{"", ""},
		{"someone\x1b[31m", ""},
	} {
		d := openDesk(t)
		d.SetRunBy(tc.set)
		a := addScript(t, d, "hello.sh", "echo hi\n")
		scan(t, d)
		if _, err := d.Claim(a.Name, a.SHA256); err != nil {
			t.Fatalf("Claim: %v", err)
		}
		m, ok, err := d.readMeta(DirRunning, a.Name)
		if err != nil || !ok || m.RunBy != tc.want {
			t.Errorf("SetRunBy(%q): running meta run_by %q ok=%v err=%v, want %q", tc.set, m.RunBy, ok, err, tc.want)
		}
	}
}

// A refused claim records no run_by: the pending meta is unchanged.
func TestWrongSHALeavesTheMetaAlone(t *testing.T) {
	d := openDesk(t)
	d.SetRunBy(RunByCLI)
	a := addScript(t, d, "hello.sh", "echo hi\n")
	if _, err := d.Claim(a.Name, SHA256Hex([]byte("other"))); !errors.Is(err, ErrWrongSHA) {
		t.Fatalf("Claim = %v, want ErrWrongSHA", err)
	}
	m, ok, err := d.readMeta(DirPending, a.Name)
	if err != nil || !ok || m.RunBy != "" || m.ClaimedAt != nil {
		t.Errorf("pending meta %+v ok=%v err=%v; want it untouched", m, ok, err)
	}
}

// Changed bytes are ErrChanged and not ErrWrongSHA: the item has moved.
func TestChangedBytesAreNotErrWrongSHA(t *testing.T) {
	d := openDesk(t)
	a := addScript(t, d, "hello.sh", "echo hi\n")
	writeFile(t, filepath.Join(d.Path(), DirPending, a.Name+".sh"), "echo changed\n", 0o600)
	_, err := d.Claim(a.Name, a.SHA256)
	if !errors.Is(err, ErrChanged) || errors.Is(err, ErrWrongSHA) {
		t.Fatalf("Claim = %v, want ErrChanged and not ErrWrongSHA", err)
	}
	if _, err := os.Stat(filepath.Join(d.Path(), DirSkipped, a.Name+".sh")); err != nil {
		t.Errorf("changed item not in skipped/: %v", err)
	}
}

// ApplyItemEnv marks the item: FORGECTL_DESK_ITEM is the item's name, once,
// whatever the caller's environment held, and a caller's own variable that is
// not on the drop list still reaches the item.
func TestApplyItemEnvMarksTheItem(t *testing.T) {
	t.Setenv(EnvItem, "99-outer")
	t.Setenv("FORGECTL_TEST_PASSTHROUGH", "kept")
	cmd := exec.Command("/bin/true") //nolint:noctx // never started
	if err := ApplyItemEnv(cmd, "07-fix"); err != nil {
		t.Fatal(err)
	}
	var marks []string
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, EnvItem+"=") {
			marks = append(marks, kv)
		}
	}
	if !slices.Equal(marks, []string{EnvItem + "=07-fix"}) {
		t.Errorf("marker entries = %q, want exactly %s=07-fix", marks, EnvItem)
	}
	if !slices.Contains(cmd.Env, "FORGECTL_TEST_PASSTHROUGH=kept") {
		t.Error("a caller's variable did not reach the item")
	}
}

// A detached item runs with the marker set to its own name.
func TestSupervisedScriptCarriesTheItemMarker(t *testing.T) {
	t.Setenv(EnvItem, "99-outer")
	d := openDesk(t)
	c := queue(t, d, "mark.sh", "echo \"item=$"+EnvItem+"\"\n")
	if _, err := d.Launch(c); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if _, state := watchUntil(t, d, c.Name, 20*time.Second); state != WatchEnded {
		t.Fatalf("state = %s", state)
	}
	if log := readFile(t, d.LogPath(c.Name)); !strings.Contains(log, "item="+c.Name+"\n") {
		t.Errorf("log = %q, want item=%s", log, c.Name)
	}
}

// A batch step runs with the marker set to the batch's item name.
func TestBatchStepCarriesTheItemMarker(t *testing.T) {
	t.Setenv(EnvItem, "99-outer")
	o := runBatch(t, "a -- echo \"item=$"+EnvItem+"\"\n", BatchOptions{}, nil)
	if !strings.Contains(o.log, "item=t\n") {
		t.Errorf("log = %q, want the step to see item=t", o.log)
	}
}

// PendingBytes reads a pending item's bytes as queued and changes nothing.
func TestPendingBytesIsReadOnly(t *testing.T) {
	d := openDesk(t)
	a := addScript(t, d, "hello.sh", "echo hi\n")
	before := treeState(t, d.Path())
	data, err := d.PendingBytes(a.Name)
	if err != nil {
		t.Fatal(err)
	}
	if SHA256Hex(data) != a.SHA256 {
		t.Errorf("bytes hash %s, want %s", SHA256Hex(data), a.SHA256)
	}
	if after := treeState(t, d.Path()); before != after {
		t.Errorf("PendingBytes changed the desk:\nbefore %q\nafter  %q", before, after)
	}
	if _, err := d.PendingBytes("77-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v, want ErrNotFound", err)
	}
	if _, err := d.PendingBytes("not a name"); err == nil {
		t.Error("an invalid name was read")
	}
}

// PendingBytes refuses a symlink and a hard link, as a claim would.
func TestPendingBytesRefusesLinks(t *testing.T) {
	d := openDesk(t)
	target := filepath.Join(t.TempDir(), "elsewhere.sh")
	writeFile(t, target, "# WHAT: x\n# WHY: y\necho x\n", 0o600)
	if err := os.Symlink(target, filepath.Join(d.Path(), DirPending, "05-sym.sh")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PendingBytes("05-sym"); !errors.Is(err, ErrRefused) {
		t.Errorf("symlink: %v, want ErrRefused", err)
	}
	if err := os.Link(target, filepath.Join(d.Path(), DirPending, "06-hard.sh")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PendingBytes("06-hard"); !errors.Is(err, ErrRefused) {
		t.Errorf("hard link: %v, want ErrRefused", err)
	}
}

// PendingItem says what a pre-claim check needs, read-only: the kind, the
// meta and its hash, the TTY header, and whether the item is in pending/.
func TestPendingItem(t *testing.T) {
	d := openDesk(t)
	plain := addScript(t, d, "plain.sh", "echo hi\n")
	src := filepath.Join(t.TempDir(), "console.sh")
	writeFile(t, src, "echo console\n", 0o600)
	tty, err := d.Add(src, "a console", "it asks", true)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(d.Path(), DirPending, "40-dropped.sh"), "# WHAT: x\n# WHY: y\necho dropped\n", 0o600)
	ran := addScript(t, d, "ran.sh", "echo ran\n")
	scan(t, d)
	if _, err := d.Claim(ran.Name, ran.SHA256); err != nil {
		t.Fatal(err)
	}
	// The hand-dropped item was hashed by the scan above; drop a second one
	// after it so one item has no meta.
	writeFile(t, filepath.Join(d.Path(), DirPending, "41-fresh.sh"), "# WHAT: x\n# WHY: y\necho fresh\n", 0o600)
	before := treeState(t, d.Path())

	p, err := d.PendingItem(plain.Name)
	if err != nil || !p.InPending || !p.HasMeta || p.Meta.SHA256 != plain.SHA256 || p.Kind != KindScript || p.TTY || p.SHA256 != plain.SHA256 {
		t.Errorf("plain: %+v err %v", p, err)
	}
	p, err = d.PendingItem(tty.Name)
	if err != nil || !p.InPending || !p.TTY {
		t.Errorf("tty: %+v err %v", p, err)
	}
	p, err = d.PendingItem("41-fresh")
	if err != nil || !p.InPending || p.HasMeta || p.Meta.SHA256 != "" {
		t.Errorf("no meta: %+v err %v", p, err)
	}
	p, err = d.PendingItem(ran.Name)
	if err != nil || p.InPending {
		t.Errorf("running: %+v err %v, want found and not in pending/", p, err)
	}
	if _, err := d.PendingItem("77-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v, want ErrNotFound", err)
	}
	if after := treeState(t, d.Path()); before != after {
		t.Errorf("PendingItem changed the desk:\nbefore %q\nafter  %q", before, after)
	}
}
