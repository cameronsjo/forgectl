package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func TestChooseRepo_HeadlessWritesCandidatesThenReturnsModeSpecificExit(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickRepoFn
	isInteractiveTTY = func() bool { return interactiveTTY(false, true) }
	pickerCalls := 0
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) {
		pickerCalls++
		return projects.Repo{}, errors.New("picker reached")
	}
	t.Cleanup(func() { isInteractiveTTY, pickRepoFn = prevTTY, prevPicker })

	cmd := &cobra.Command{}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	repos := []projects.Repo{
		{Host: "github.com", Owner: "cameronsjo", Name: "forgectl", Cloned: false},
		{Host: "", LocalPath: "/work/local", Cloned: true, Status: projects.GitStatus{State: projects.StatusOK}},
	}
	_, err := chooseRepo(cmd, repos, projectSelectionClone, theme.Theme{}, nil)
	if got, want := stdout.String(), "github.com  cameronsjo/forgectl  uncloned\nlocal  path:/work/local  clean\n"; got != want {
		t.Errorf("candidate stdout = %q, want %q", got, want)
	}
	if got, want := err.Error(), "2 projects require a clone selection, and there is no interactive terminal — get the candidate's sshUrl from `forgectl projects list --json` and pass that URL; owner/repo is exact only for GitHub candidates, and any candidate without an sshUrl (including local-only) requires an interactive rerun; candidates are on stdout"; err == nil || got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if code := ExitCode(err); code != 1 {
		t.Errorf("ExitCode = %d, want 1", code)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestChooseRepo_HeadlessPreservesFirstWriterError(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickRepoFn
	isInteractiveTTY = func() bool { return interactiveTTY(true, false) }
	pickerCalls := 0
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) {
		pickerCalls++
		return projects.Repo{}, nil
	}
	t.Cleanup(func() { isInteractiveTTY, pickRepoFn = prevTTY, prevPicker })

	sentinel := errors.New("writer failed")
	cmd := &cobra.Command{}
	cmd.SetOut(failingWriter{err: sentinel})
	_, err := chooseRepo(cmd, []projects.Repo{{Host: "github.com", Owner: "c", Name: "one"}}, projectSelectionWorktree, theme.Theme{}, nil)
	if !errors.Is(err, sentinel) || err != sentinel {
		t.Errorf("error = %v, want original sentinel", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestChooseRepo_InteractiveCallsPickerOnceWithoutCandidateOutput(t *testing.T) {
	prevTTY, prevPicker := isPickerTTY, pickRepoFn
	isPickerTTY = func() bool { return interactiveTTY(true, true) }
	want := projects.Repo{Host: "github.com", Owner: "c", Name: "selected"}
	pickerCalls := 0
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) { pickerCalls++; return want, nil }
	t.Cleanup(func() { isPickerTTY, pickRepoFn = prevTTY, prevPicker })

	cmd := &cobra.Command{}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	got, err := chooseRepo(cmd, []projects.Repo{{Host: "github.com", Owner: "c", Name: "other"}}, projectSelectionPick, theme.Theme{}, nil)
	if err != nil || got != want {
		t.Errorf("chooseRepo = (%+v, %v), want (%+v, nil)", got, err, want)
	}
	if pickerCalls != 1 {
		t.Errorf("picker calls = %d, want 1", pickerCalls)
	}
	if stdout.Len() != 0 {
		t.Errorf("candidate stdout = %q, want empty", stdout.String())
	}
}

// stubPicker makes every picker in this package a counted stub: terminal says
// whether `projects pick` finds one to draw on.
func stubPicker(t *testing.T, terminal bool, choice projects.Repo) *int {
	t.Helper()
	prevTTY, prevPicker := isPickerTTY, pickRepoFn
	calls := 0
	isPickerTTY = func() bool { return terminal }
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) { calls++; return choice, nil }
	t.Cleanup(func() { isPickerTTY, pickRepoFn = prevTTY, prevPicker })
	return &calls
}

// TestProjectsPick_PrintsThePathAndNothingElse pins what makes
// cd "$(forgectl projects pick)" work: stdout is the chosen folder's path and a
// newline, whether the project was cloned already, cloned just now, matched by
// name, or chosen in the picker with stdout captured.
//
// Mutation that turns it red: print the clone note to stdout.
func TestProjectsPick_PrintsThePathAndNothingElse(t *testing.T) {
	ghJSON := `[{"name":"forgectl","sshUrl":"git@github.com:cameronsjo/forgectl.git","isPrivate":false},{"name":"forge-two","sshUrl":"git@github.com:cameronsjo/forge-two.git","isPrivate":false}]`
	onDisk := t.TempDir()
	for _, tt := range []struct {
		name   string
		args   []string
		choice projects.Repo
		picks  int
		want   func(root string) string
	}{
		{"unique name", []string{"forgectl"}, projects.Repo{}, 0, func(root string) string { return filepath.Join(root, "github.com", "cameronsjo", "forgectl") }},
		{"picked", nil, projects.Repo{Name: "thing", LocalPath: onDisk, Cloned: true}, 1, func(string) string { return onDisk }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := cloneFixture(t, twoHostRunFunc(ghJSON, "owner\tname\ttype\tssh\n"))
			picks := stubPicker(t, true, tt.choice)
			prev := isInteractiveTTY
			isInteractiveTTY = func() bool { return false } // stdout is captured
			t.Cleanup(func() { isInteractiveTTY = prev })
			for _, newCmd := range []func(*projects.Client, theme.Theme) *cobra.Command{newProjectsPickCmd, newProjectsCmd} {
				cmd := newCmd(client, theme.Theme{})
				if len(tt.args) > 0 && cmd.Name() == "projects" {
					continue // a bare `projects` takes no query
				}
				*picks = 0
				var stdout, stderr bytes.Buffer
				cmd.SetOut(&stdout)
				cmd.SetErr(&stderr)
				cmd.SetArgs(tt.args)
				if err := cmd.ExecuteContext(context.Background()); err != nil {
					t.Fatalf("%s: %v", cmd.Name(), err)
				}
				if got, want := stdout.String(), tt.want(client.ProjectsDir())+"\n"; got != want {
					t.Errorf("%s stdout = %q, want exactly %q", cmd.Name(), got, want)
				}
				if *picks != tt.picks {
					t.Errorf("%s opened the picker %d times, want %d", cmd.Name(), *picks, tt.picks)
				}
			}
		})
	}
}

func TestProjectCandidateLine_SanitizesAndMarksMirror(t *testing.T) {
	got := projectCandidateLine(projects.Repo{Host: "git\x1b[31m\t", Owner: "cam\n", Name: "forge\x7f", Cloned: true, Mirror: true, Status: projects.GitStatus{State: projects.StatusOK, Modified: 2, Untracked: 1}})
	if strings.ContainsAny(got, "\x1b\t\n\x7f") {
		t.Errorf("candidate contains terminal control bytes: %q", got)
	}
	if want := "2 modified, 1 untracked, mirror"; !strings.Contains(got, want) {
		t.Errorf("candidate = %q, want %q", got, want)
	}
}

// TestSafeCandidate_QuotesBidiControlsAndLayoutBytes: the candidate sink
// used to need a tab rule of its own on top of the shared sanitizer. SafeLine
// quotes tab with everything else, so the whole hostile input renders as one
// legible escaped run and the fixed-column layout holds.
func TestSafeCandidate_QuotesBidiControlsAndLayoutBytes(t *testing.T) {
	rlo := string(rune(0x202e))
	if got, want := safeCandidate("left"+rlo+"\x1b\t\nright"), `left\u202e\x1b\t\nright`; got != want {
		t.Errorf("safeCandidate = %q, want %q", got, want)
	}
}

func TestProjectCandidateLine_UnclonedMirrorKeepsMirrorMarker(t *testing.T) {
	if got, want := projectCandidateLine(projects.Repo{Host: "git.sjo.lol", Owner: "c", Name: "mirror", Mirror: true}), "git.sjo.lol  c/mirror  uncloned, mirror"; got != want {
		t.Errorf("candidate = %q, want %q", got, want)
	}
}

func TestProjectsCommands_HeadlessAmbiguityUsesEachModeAndNoPicker(t *testing.T) {
	prevPickerTTY := isPickerTTY
	isPickerTTY = func() bool { return false }
	t.Cleanup(func() { isPickerTTY = prevPickerTTY })
	prevTTY, prevPicker := isInteractiveTTY, pickRepoFn
	isInteractiveTTY = func() bool { return interactiveTTY(false, true) }
	pickerCalls := 0
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) {
		pickerCalls++
		return projects.Repo{}, errors.New("picker reached")
	}
	t.Cleanup(func() { isInteractiveTTY, pickRepoFn = prevTTY, prevPicker })

	ghJSON := `[{"name":"same","sshUrl":"git@github.com:cameronsjo/same.git","isPrivate":false},{"name":"same-other","sshUrl":"git@github.com:cameronsjo/same-other.git","isPrivate":false}]`
	for _, tt := range []struct {
		name string
		new  func(*projects.Client, theme.Theme) *cobra.Command
		args []string
		want string
		// onStderr: pick's stdout carries only a path, so its candidates go to
		// stderr.
		onStderr bool
	}{
		{"bare", newProjectsCmd, nil, "2 projects require a selection", true},
		{"pick", newProjectsPickCmd, nil, "2 projects require a selection", true},
		{"clone", newProjectsCloneCmd, nil, "2 projects require a clone selection", false},
		{"worktree", newProjectsWorktreeCmd, []string{"same"}, "2 projects require a worktree selection", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd := tt.new(cloneFixture(t, twoHostRunFunc(ghJSON, "owner\tname\ttype\tssh\n")), theme.Theme{})
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SilenceUsage = true
			cmd.SetArgs(tt.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) || ExitCode(err) != 1 {
				t.Errorf("error = %v, want coded %q", err, tt.want)
			}
			rows, other := &stdout, &stderr
			if tt.onStderr {
				rows, other = &stderr, &stdout
			}
			if n := strings.Count(rows.String(), "github.com  cameronsjo/same"); n != 2 {
				t.Errorf("candidates = %q, want two rows", rows.String())
			}
			if strings.Contains(other.String(), "github.com  cameronsjo/same") {
				t.Errorf("candidates went to both streams: stdout %q, stderr %q", stdout.String(), stderr.String())
			}
			if tt.onStderr && stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing: no path was chosen", stdout.String())
			}
			if strings.Contains(stderr.String(), "Cloning") || strings.Contains(stderr.String(), "Initializing") {
				t.Errorf("downstream action reached stderr: %q", stderr.String())
			}
		})
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestProjectsCloneCommand_HeadlessWriterErrorStopsBeforePickerOrClone(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickRepoFn
	isInteractiveTTY = func() bool { return interactiveTTY(false, true) }
	pickerCalls := 0
	pickRepoFn = func([]projects.Repo, theme.Theme, []string) (projects.Repo, error) {
		pickerCalls++
		return projects.Repo{}, nil
	}
	t.Cleanup(func() { isInteractiveTTY, pickRepoFn = prevTTY, prevPicker })
	sentinel := errors.New("candidate writer failed")
	cmd := newProjectsCloneCmd(cloneFixture(t, twoHostRunFunc(`[{"name":"a","sshUrl":"git@github.com:c/a.git"},{"name":"b","sshUrl":"git@github.com:c/b.git"}]`, "owner\tname\ttype\tssh\n")), theme.Theme{})
	cmd.SetOut(failingWriter{err: sentinel})
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	if err := cmd.ExecuteContext(context.Background()); err != sentinel || !errors.Is(err, sentinel) {
		t.Errorf("error = %v, want original writer sentinel", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestProjectAmbiguityError_HasCommandSpecificRecovery(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode projectSelectionMode
		want string
	}{
		{"pick", projectSelectionPick, "2 projects require a selection, and there is no interactive terminal — narrow to a unique project name when possible, or rerun interactively; inspect identities with `forgectl projects list --json`; candidates are on stderr"},
		{"clone", projectSelectionClone, "2 projects require a clone selection, and there is no interactive terminal — get the candidate's sshUrl from `forgectl projects list --json` and pass that URL; owner/repo is exact only for GitHub candidates, and any candidate without an sshUrl (including local-only) requires an interactive rerun; candidates are on stdout"},
		{"worktree", projectSelectionWorktree, "2 projects require a worktree selection, and there is no interactive terminal — get the candidate's sshUrl from `forgectl projects list --json` and pass that URL; owner/repo is exact only for GitHub candidates, and any candidate without an sshUrl (including local-only) requires an interactive rerun; candidates are on stdout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := projectAmbiguityError(tt.mode, 2).Error(); got != tt.want {
				t.Errorf("error = %q, want %q", got, tt.want)
			}
		})
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

var _ io.Writer = failingWriter{}
