package env

// Test plan for env.go
//
// Client.CopyValue (Classification: domain, clipboard-touching)
//   [x] Happy: copies KEY's value to the clipboard — fake pbcopy sees
//       Input == the value
//   [x] Unhappy: a missing key errors, never touches the clipboard
//   [x] Unhappy: a clipboard (pbcopy) failure is surfaced with no value in
//       the error
//
// Client.SetFromClipboard (Classification: domain, clipboard-touching)
//   [x] Happy: pastes from the clipboard and writes the file
//   [x] Unhappy: a clipboard (pbpaste) failure is surfaced with no value in
//       the error
//   [x] Unhappy: an invalid key is refused before the clipboard is ever
//       touched ("ValidKey first, refuse before … reading input" applies
//       to the clipboard source exactly as it does to stdin)

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/clip"
	"github.com/cameronsjo/forgectl/internal/exec"
)

func TestCopyValue_CopiesToClipboard(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	const sentinel = "s3ntinel-VALUE-77x"
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("KEY="+sentinel+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	fake := &exec.FakeRunner{}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	if err := client.CopyValue(context.Background(), mustTarget(t, ".env", repo), "KEY"); err != nil {
		t.Fatalf("CopyValue: %v", err)
	}

	call := fake.Last()
	if call.Name != "pbcopy" {
		t.Errorf("call.Name = %q, want %q", call.Name, "pbcopy")
	}
	if call.Input != sentinel {
		t.Errorf("call.Input = %q, want %q", call.Input, sentinel)
	}
}

func TestCopyValue_MissingKey_Errors(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("OTHER=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	fake := &exec.FakeRunner{}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	err := client.CopyValue(context.Background(), mustTarget(t, ".env", repo), "MISSING")
	if err == nil {
		t.Fatal("CopyValue with a missing key returned nil error, want a refusal")
	}
	if len(fake.Calls) != 0 {
		t.Errorf("clipboard was touched %d times, want 0 (missing key must fail before pbcopy)", len(fake.Calls))
	}
	if strings.Contains(err.Error(), "MISSING") {
		t.Errorf("error %q echoes the missing key; a not-found token may be a secret pasted into the key slot", err.Error())
	}
	// forgectl#481: the file name in the message must be repo-relative, not
	// the absolute path Locate resolved to — the absolute form can name a
	// directory the caller never typed and would otherwise land verbatim in
	// a rendered error or an agent transcript.
	if strings.Contains(err.Error(), repo) {
		t.Errorf("error %q leaked the absolute repo path %q", err.Error(), repo)
	}
	if !strings.Contains(err.Error(), `".env" `) {
		t.Errorf("error %q, want the repo-relative name %q", err.Error(), ".env")
	}
}

func TestCopyValue_MissingFile_ErrorsWithRepoRelativePath(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)

	fake := &exec.FakeRunner{}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	err := client.CopyValue(context.Background(), mustTarget(t, ".env", repo), "KEY")
	if err == nil {
		t.Fatal("CopyValue against a missing file returned nil error, want a refusal")
	}
	if strings.Contains(err.Error(), repo) {
		t.Errorf("error %q leaked the absolute repo path %q", err.Error(), repo)
	}
	if !strings.Contains(err.Error(), `env file ".env" not found`) {
		t.Errorf("error = %q, want %q", err.Error(), `env file ".env" not found`)
	}
}

func TestCopyValue_ClipboardFailure_Surfaced(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	const sentinel = "s3ntinel-VALUE-77x"
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("KEY="+sentinel+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	fake := &exec.FakeRunner{
		RunFunc: func(name string, _ []string) (string, error) {
			if name == "pbcopy" {
				return "", errors.New("pbcopy: no such device")
			}
			return "", nil
		},
	}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	err := client.CopyValue(context.Background(), mustTarget(t, ".env", repo), "KEY")
	if err == nil {
		t.Fatal("CopyValue with a failing pbcopy returned nil error, want it surfaced")
	}
	assertNoSecretInOutput(t, sentinel, "", err.Error())
}

func TestSetFromClipboard_PastesAndWrites(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	const sentinel = "s3ntinel-VALUE-77x"

	fake := &exec.FakeRunner{
		RunFunc: func(name string, _ []string) (string, error) {
			if name == "pbpaste" {
				return sentinel, nil
			}
			return "", nil
		},
	}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	tightened, err := client.SetFromClipboard(context.Background(), mustTarget(t, ".env", repo), "KEY")
	if err != nil {
		t.Fatalf("SetFromClipboard: %v", err)
	}
	if tightened {
		t.Error("tightened = true, want false for a brand-new file")
	}

	got, err := os.ReadFile(filepath.Join(repo, ".env"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "KEY=" + sentinel + "\n"; string(got) != want {
		t.Errorf("file content = %q, want %q", got, want)
	}
}

// TestSetFromClipboard_StripsCRLeftByTheRunnersNewlineTrim pins #1692: the
// runner trims every trailing "\n" from pbpaste's stdout, so a CRLF clipboard
// arrives with a lone trailing "\r". The clipboard path strips it and writes
// the value; the stdin path, which still sees the whole "\r\n" pair, is
// unchanged and keeps refusing a lone "\r".
//
// Mutation: drop StripPastedCR from SetFromClipboard and the carriage-return
// refusal fires here.
func TestSetFromClipboard_StripsCRLeftByTheRunnersNewlineTrim(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)

	fake := &exec.FakeRunner{
		RunFunc: func(name string, _ []string) (string, error) {
			if name == "pbpaste" {
				return "s3cret\r", nil
			}
			return "", nil
		},
	}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	if _, err := client.SetFromClipboard(context.Background(), mustTarget(t, ".env", repo), "KEY"); err != nil {
		t.Fatalf("SetFromClipboard: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(repo, ".env")) //nolint:gosec // G304: a fixture this test created
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := "KEY=s3cret\n"; string(got) != want {
		t.Errorf("file content = %q, want %q", got, want)
	}

	// The stdin source is unchanged: a lone trailing \r there is still a
	// paste accident and still refused.
	if _, err := client.SetValue(mustTarget(t, ".env", repo), "OTHER", "s3cret\r"); err == nil {
		t.Error("SetValue with a lone trailing \\r succeeded, want the carriage-return refusal")
	}
}

func TestSetFromClipboard_ClipboardFailure_Surfaced(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)

	fake := &exec.FakeRunner{
		RunFunc: func(name string, _ []string) (string, error) {
			if name == "pbpaste" {
				return "", errors.New("pbpaste: no such device")
			}
			return "", nil
		},
	}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	_, err := client.SetFromClipboard(context.Background(), mustTarget(t, ".env", repo), "KEY")
	if err == nil {
		t.Fatal("SetFromClipboard with a failing pbpaste returned nil error, want it surfaced")
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".env")); !os.IsNotExist(statErr) {
		t.Error("file was written despite the clipboard paste failing")
	}
}

func TestSetFromClipboard_InvalidKey_NeverTouchesClipboard(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)

	fake := &exec.FakeRunner{}
	client := NewClient(clip.New(fake, clip.WithGOOS("darwin")))

	_, err := client.SetFromClipboard(context.Background(), mustTarget(t, ".env", repo), "not a valid key")
	if err == nil {
		t.Fatal("SetFromClipboard with an invalid key returned nil error, want a refusal")
	}
	if len(fake.Calls) != 0 {
		t.Errorf("clipboard was touched %d times, want 0 (invalid key must fail before pbpaste)", len(fake.Calls))
	}
}

// TestSetValue_RefusesCarriageReturn pins #566(c): a \r inside a value is
// refused on a new write, names no value in the error, and leaves the file
// untouched. A trailing CRLF pair is the producing command's line ending and
// still strips cleanly.
func TestSetValue_RefusesCarriageReturn(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	client := NewClient(clip.New(&exec.FakeRunner{}, clip.WithGOOS("darwin")))
	target := mustTarget(t, ".env", repo)
	const secret = "s3cr3t\rTAIL"

	_, err := client.SetValue(target, "KEY", secret)
	if err == nil {
		t.Fatal("SetValue with an interior \\r succeeded; want a refusal")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "TAIL") {
		t.Errorf("error echoes the value: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".env")); !os.IsNotExist(statErr) {
		t.Errorf(".env exists after a refused write (stat err = %v)", statErr)
	}

	if _, err := client.SetValue(target, "KEY", "plain\r\n"); err != nil {
		t.Fatalf("a trailing CRLF must still strip and write: %v", err)
	}
	got, err := os.ReadFile(filepath.Clean(filepath.Join(repo, ".env")))
	if err != nil {
		t.Fatal(err)
	}
	if want := "KEY=plain\n"; string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}
