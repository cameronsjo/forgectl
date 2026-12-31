package ready

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fixture loads a captured screen and the herdr status read beside it. The
// screens were captured from live panes on herdr 0.9.1 (Claude Code 2.1.289,
// Codex 0.160.0) and herdr 0.9.3 (Pi 1.0.4), and sanitized of paths,
// hostnames, and session ids. claude-trust-dialog-lowercase was drawn by Claude
// Code 2.1.346 in a bare pty, so its status file is copied from the 2.1.289
// capture. claude-permission-prompt-lowercase is not a capture: it is the
// 2.1.289 screen with its footer lower-cased, as the 2.1.341 changelog describes.
func fixture(t *testing.T, name string) Screen {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", name+".screen")) //nolint:gosec // G304: name is a literal at every call site
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", name+".status.json")) //nolint:gosec // G304: name is a literal at every call site
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Agent  *string `json:"agent"`
		Status string  `json:"agent_status"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	s := Screen{Text: strings.TrimRight(string(text), "\n"), Status: st.Status}
	if st.Agent != nil {
		s.Agent = *st.Agent
	}
	return s
}

func defaultTable(t *testing.T) *Table {
	t.Helper()
	tab, err := Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	return tab
}

// TestEvaluate_CapturedScreens pins every captured screen to its verdict:
// each ready screen passes, and each blocking screen fails naming itself.
func TestEvaluate_CapturedScreens(t *testing.T) {
	tab := defaultTable(t)
	cases := []struct {
		fixture  string
		harness  string
		state    State
		blocking string
		input    string
	}{
		{"claude-ready-acceptedits", "claude", StateReady, "", ""},
		{"claude-ready-plan", "claude", StateReady, "", ""},
		{"claude-typed-unsent", "claude", StateReady, "", "Run the shell command `date -u` once. Do nothing else."},
		{"claude-permission-prompt", "claude", StateBlocked, "permission prompt", ""},
		{"claude-plan-approval", "claude", StateBlocked, "plan-approval dialog", ""},
		{"claude-trust-dialog", "claude", StateBlocked, "folder-trust dialog", ""},
		{"claude-permission-prompt-lowercase", "claude", StateBlocked, "permission prompt", ""},
		{"claude-trust-dialog-lowercase", "claude", StateBlocked, "folder-trust dialog", ""},
		{"npm-ok-to-proceed", "claude", StateBlocked, "npm install prompt", ""},
		{"npm-ok-to-proceed", "codex", StateBlocked, "npm install prompt", ""},
		{"shell-idle", "claude", StateNotReady, "", ""},
		{"shell-idle", "codex", StateNotReady, "", ""},
		// The placeholder in an empty composer is not input.
		{"codex-ready", "codex", StateReady, "", ""},
		// Codex 0.162.1 in a worker worktree: the long branch name cuts the
		// model line off before "Context N% left"; the shortcuts row under it
		// still marks the footer (forgectl#1242).
		{"codex-ready-long-branch", "codex", StateReady, "", ""},
		// Typing hides the shortcuts row, so the model row alone marks the
		// footer; this is the read-back of a real typed brief.
		{"codex-typed-long-branch", "codex", StateReady, "", "Read .paperclip/brief-5f1ca350-2015-4a42-bc26-f6765f69782f.md and do what it asks. When you finish, end your final message with one line made of: the word REPORT, a space, the code 51056b2def1b, a colon, then a one-line summary of what you did and where it is (branch, commit, PR)."},
		// Claude Code 2.1.289 after a first auto-mode turn, with interactive
		// mods drawing above the box: ready, nothing typed.
		{"claude-after-first-auto-turn", "claude", StateReady, "", ""},
		// A named session draws its name into the box's top rule
		// ("──── cos-pr-misc ─", forgectl#1524). Captured from a named
		// worker at its empty prompt (Claude Code, 2026-11-26), transcript
		// trimmed and host name replaced; the tip above the box is transcript.
		{"claude-ready-named-session", "claude", StateReady, "", ""},
		{"codex-typed-unsent", "codex", StateReady, "", "Run exactly this shell command once and nothing else: mkdir -p /tmp/fxcap/codex-made"},
		// The turn failed on a model error and Codex is back at its composer.
		{"codex-model-error", "codex", StateReady, "", ""},
		// Input that wraps inside the box is joined back into one line.
		{"claude-typed-wrapped", "claude", StateReady, "", "1. Read the README first. This line is deliberately long so that it wraps inside the input box of the terminal user interface and continues onto a second visual row, and then onto a third row as well to be sure."},
		{"codex-typed-wrapped", "codex", StateReady, "", "This codex composer line is deliberately long so that it wraps onto a second visual row inside the composer area of the codex terminal interface, and then a third. Adding more words here so that the composer definitely has to wrap to another row now."},
		// A past message starting "1." is transcript, not a menu: the input
		// box at the bottom of the screen wins for claude.
		{"claude-idle-numbered-history", "claude", StateReady, "", ""},
		// A claude screen is never a ready codex, and the reverse.
		{"claude-ready-acceptedits", "codex", StateNotReady, "", ""},
		{"codex-ready", "claude", StateNotReady, "", ""},
		// Pi 1.0.4: an empty editor, after a turn (herdr says done), typed
		// input, and input that wraps (continuation rows are not indented).
		{"pi-ready", "pi", StateReady, "", ""},
		{"pi-ready-after-turn", "pi", StateReady, "", ""},
		{"pi-typed-unsent", "pi", StateReady, "", "Run the shell command date -u once. Do nothing else."},
		{"pi-typed-wrapped", "pi", StateReady, "", "Run the shell command date -u once. Do nothing else. This pi editor line is deliberately long so that it wraps onto a second visual row inside the editor area of the pi terminal interface, and then a third row as well. Adding more words here so that the editor definitely has to wrap to another row now, and keep going a little longer to be very sure of it."},
		// Pi keeps its editor on screen while a turn runs; herdr's working
		// status is what keeps it not ready.
		{"pi-working", "pi", StateNotReady, "", ""},
		{"pi-trust-dialog", "pi", StateBlocked, "project trust dialog", ""},
		{"npm-ok-to-proceed", "pi", StateBlocked, "npm install prompt", ""},
		{"shell-idle", "pi", StateNotReady, "", ""},
		// Another harness's screen is never a ready pi, and the reverse.
		{"claude-ready-acceptedits", "pi", StateNotReady, "", ""},
		{"codex-ready", "pi", StateNotReady, "", ""},
		{"pi-ready", "claude", StateNotReady, "", ""},
		{"pi-ready", "codex", StateNotReady, "", ""},
	}
	for _, c := range cases {
		t.Run(c.fixture+"/"+c.harness, func(t *testing.T) {
			v := tab.Evaluate(c.harness, fixture(t, c.fixture))
			if v.State != c.state || v.Blocking != c.blocking {
				t.Fatalf("verdict %+v, want state %q blocking %q", v, c.state, c.blocking)
			}
			if c.state == StateReady && v.Input != c.input {
				t.Errorf("input %q, want %q", v.Input, c.input)
			}
			if c.state != StateReady && v.Reason == "" {
				t.Errorf("a refusal must say why: %+v", v)
			}
		})
	}
}

// TestEvaluate_SignalsMustAgree: a visible prompt is not enough. Each
// disagreeing herdr signal keeps the worker not ready, and says which.
func TestEvaluate_SignalsMustAgree(t *testing.T) {
	tab := defaultTable(t)
	base := fixture(t, "claude-ready-acceptedits")
	for name, mutate := range map[string]func(*Screen){
		"herdr reports blocked": func(s *Screen) { s.Status = "blocked" },
		"herdr reports working": func(s *Screen) { s.Status = "working" },
		"herdr reports unknown": func(s *Screen) { s.Status = "unknown" },
		"herdr sees no agent":   func(s *Screen) { s.Agent = "" },
		"herdr sees codex":      func(s *Screen) { s.Agent = "codex" },
	} {
		t.Run(name, func(t *testing.T) {
			s := base
			mutate(&s)
			v := tab.Evaluate("claude", s)
			if v.State != StateNotReady || v.Reason == "" {
				t.Fatalf("verdict %+v, want not-ready with a reason", v)
			}
		})
	}
}

// TestEvaluate_DialogOverPromptIsBlocked: a dialog that leaves the input
// box's rule lines on screen is still a dialog. Blocking wins.
func TestEvaluate_DialogOverPromptIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-acceptedits")
	s.Text += "\n Do you want to proceed?\n ❯ 1. Yes\n   2. No"
	if v := tab.Evaluate("claude", s); v.State != StateBlocked {
		t.Fatalf("verdict %+v, want blocked", v)
	}
}

// TestEvaluate_TranscriptAboveThePromptIsNotADialog: a claude reply that
// mentions a dialog's wording sits above the input box. The box at the
// bottom wins; the words are transcript.
func TestEvaluate_TranscriptAboveThePromptIsNotADialog(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-idle-numbered-history")
	box := strings.Index(s.Text, "\n─")
	s.Text = s.Text[:box] + "\n  Do you want to proceed with option A? [y/N]\n  Esc to cancel · Tab to amend" + s.Text[box:]
	if v := tab.Evaluate("claude", s); !v.Ready() {
		t.Fatalf("verdict %+v, want ready", v)
	}
}

// TestEvaluate_OverlayWithTheBoxVisibleIsBlocked: a with_prompt row applies
// even when a prompt_first harness shows its input box, for an overlay drawn
// above the box (Claude's session feedback survey; a digit typed into the
// box answers it).
func TestEvaluate_OverlayWithTheBoxVisibleIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-acceptedits")
	box := strings.Index(s.Text, "\n─")
	s.Text = s.Text[:box] + "\n● How is Claude doing this session? (optional)\n  1: Bad    2: Fine   3: Good   0: Dismiss" + s.Text[box:]
	v := tab.Evaluate("claude", s)
	if v.State != StateBlocked || v.Blocking != "session feedback survey" {
		t.Fatalf("verdict %+v, want blocked by the survey", v)
	}
}

// TestEvaluate_IdleSplashAndUpdateBannerAboveTheBoxIsReady pins the screen
// forgectl#1506 was refused on: an idle worker whose box sits under a
// compaction notice, the idle splash and a right-aligned update banner, with
// its session name in the top rule. Everything above the box is transcript
// for a prompt_first harness, so the worker is ready with nothing typed. The
// rows are spliced from the issue's description into the captured
// named-session screen; no capture of that exact screen exists.
func TestEvaluate_IdleSplashAndUpdateBannerAboveTheBoxIsReady(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-named-session")
	box := claudeBoxStart(t, s.Text)
	above := "\n※ recap: the PR is open and CI is green" +
		"\n✻ Compacted while idle, before the prompt cache expired" +
		"\n" +
		"\n ▐▛███▜▌   ▐▛███▜▌   ▐▛███▜▌" +
		"\n▝▜█████▛▘ ▝▜█████▛▘ ▝▜█████▛▘" +
		"\n  ▘▘ ▝▝     ▘▘ ▝▝     ▘▘ ▝▝      zzz" +
		"\n" +
		"\n" + strings.Repeat(" ", 120) + "✔ Update installed · Restart to update"
	s.Text = s.Text[:box] + above + s.Text[box:]
	v := tab.Evaluate("claude", s)
	if v.State != StateReady || v.Input != "" {
		t.Fatalf("verdict %+v, want ready with no input (forgectl#1506)", v)
	}
	// hc reads the screen through EvaluateText; it must agree.
	if v := tab.EvaluateText("claude", s.Text); v.State != StateReady || v.Input != "" {
		t.Fatalf("EvaluateText verdict %+v, want ready with no input (forgectl#1506)", v)
	}
}

// TestEvaluate_LabeledRuleOverDialogIsBlocked: the label must be closed by a
// rule run. A dialog row drawn as a rule with a trailing title (no closing
// rule) directly above a `❯` line is not the input box, so the dialog text
// above it still blocks. A label group that accepted any trailing text would
// read this screen as the prompt and the dialog as transcript: ready.
func TestEvaluate_LabeledRuleOverDialogIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-named-session")
	box := claudeBoxStart(t, s.Text)
	rule := strings.Index(s.Text[box+1:], " cos-pr-misc ─")
	if rule < 0 {
		t.Fatal("fixture has no labeled rule above the input box")
	}
	s.Text = s.Text[:box] + "\n Do you want to make this edit to ready.go?\n" + s.Text[box+1:box+1+rule] + " ready.go" + s.Text[box+1+rule+len(" cos-pr-misc ─"):]
	if strings.Contains(s.Text, "cos-pr-misc ─\n❯") || !strings.Contains(s.Text, "─ ready.go\n❯") {
		t.Fatal("splice did not replace the label with an unclosed title")
	}
	v := tab.Evaluate("claude", s)
	if v.State != StateBlocked || v.Blocking != "permission prompt" {
		t.Fatalf("verdict %+v, want blocked by the permission prompt", v)
	}
}

// TestEvaluate_MenuRowInTheBoxIsBlocked: a dialog drawn as a closed titled
// rule, a numbered option row on the `❯` line, then a bottom rule has the
// input box's shape. Its option row has a plain space after `❯`, as dialogs
// and transcript rows do; the input box has a no-break space. So it is not
// the box, and the numbered menu blocks.
func TestEvaluate_MenuRowInTheBoxIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-named-session")
	box := claudeBoxStart(t, s.Text)
	i := strings.Index(s.Text[box:], "\n❯\n")
	if i < 0 {
		t.Fatal("fixture has no empty input box")
	}
	at := box + i
	s.Text = s.Text[:at] + "\n❯ 1. Yes\n  2. No" + s.Text[at+len("\n❯"):]
	s.Text = strings.Replace(s.Text, " cos-pr-misc ─\n", " Run this command? ─\n", 1)
	if !strings.Contains(s.Text, " Run this command? ─\n❯ 1. Yes\n  2. No\n─") {
		t.Fatal("splice did not draw the menu in the box")
	}
	v := tab.Evaluate("claude", s)
	if v.State != StateBlocked || v.Blocking != "selection menu" {
		t.Fatalf("verdict %+v, want blocked by the selection menu", v)
	}
}

// claudeBoxStart returns the offset of the rule line above Claude's input box.
func claudeBoxStart(t *testing.T, text string) int {
	t.Helper()
	i := strings.LastIndex(text, "\n❯")
	if i < 0 {
		t.Fatal("fixture has no Claude input box")
	}
	box := strings.LastIndex(text[:i], "\n")
	if box < 0 {
		t.Fatal("fixture has no rule line above the input box")
	}
	return box
}

// The auto-mode setup dialog is drawn above Claude's input box with the box
// still showing, and it takes every keystroke, so a typed brief vanishes
// (forgectl#1235). The rows were read from a live worker pane on 2026-10-12
// and are spliced into a captured screen.
//
// The lower-case footer is inferred from the Claude Code 2.1.341 changelog.
func TestEvaluate_AutoModeSetupDialogIsBlocked(t *testing.T) {
	for _, footer := range []string{"Enter to confirm · Esc to cancel", "enter to confirm · esc to cancel"} {
		t.Run(footer, func(t *testing.T) {
			s := fixture(t, "claude-after-first-auto-turn")
			box := claudeBoxStart(t, s.Text)
			s.Text = s.Text[:box] + "\n" + strings.Repeat("─", 119) +
				"\n  Teach auto mode about your environment?" +
				"\n  Auto mode works better when it knows your environment. Takes about a minute." +
				"\n  ❯ 1. Yes\n    2. Not now\n    3. Don't show again\n  " + footer +
				s.Text[box:]
			v := defaultTable(t).Evaluate("claude", s)
			if v.State != StateBlocked || v.Blocking != "auto-mode setup dialog" {
				t.Fatalf("verdict %+v, want blocked by the auto-mode setup dialog", v)
			}
		})
	}
}

// TestEvaluate_DialogFooterAloneIsBlocked: the footer row by itself names the
// dialog, in the capitalised wording and in the lower-case wording Claude Code
// 2.1.341 switched to. The rest of each screen is dropped because its question
// or menu rows block on their own and would hide a footer that no longer
// matches.
func TestEvaluate_DialogFooterAloneIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	for _, c := range []struct{ fixture, footer, blocking string }{
		{"claude-permission-prompt", " Esc to cancel · Tab to amend", "permission prompt"},
		{"claude-permission-prompt-lowercase", " esc to cancel · tab to amend", "permission prompt"},
		{"claude-trust-dialog", " Enter to confirm · Esc to cancel", "selection menu"},
		{"claude-trust-dialog-lowercase", " enter to confirm · esc to cancel", "selection menu"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			s := fixture(t, c.fixture)
			s.Text = s.Text[strings.LastIndex(s.Text, "\n")+1:]
			if s.Text != c.footer {
				t.Fatalf("fixture's last row is %q, want %q", s.Text, c.footer)
			}
			v := tab.Evaluate("claude", s)
			if v.State != StateBlocked || v.Blocking != c.blocking {
				t.Fatalf("verdict %+v, want blocked by %q", v, c.blocking)
			}
		})
	}
}

// TestEvaluate_FooterWordsMidSentenceAreNotADialog: the footer patterns match
// from the start of a row, so a sentence that mentions a key hint is not a
// dialog. No input box is drawn, so every blocking pattern is checked.
func TestEvaluate_FooterWordsMidSentenceAreNotADialog(t *testing.T) {
	tab := defaultTable(t)
	for _, line := range []string{
		"  Press esc to cancel the running command.",
		"  Press Esc to cancel the running command.",
		"  Use enter to confirm · esc to cancel in that dialog.",
		"  The row reads esc to cancel · tab to amend.",
	} {
		t.Run(line, func(t *testing.T) {
			v := tab.Evaluate("claude", Screen{Text: line, Agent: "claude", Status: "idle"})
			if v.State != StateNotReady || v.Blocking != "" {
				t.Fatalf("verdict %+v, want not-ready with no dialog named", v)
			}
		})
	}
}

// Claude Code sometimes shows a dim example prompt in an empty box. The screen
// text cannot tell it from typed input, so it is matched by its shape
// (forgectl#1236). The row was read from a live worker pane on 2026-10-12;
// Claude Code puts a no-break space after the prompt mark.
func TestEvaluate_ClaudePlaceholderIsNotInput(t *testing.T) {
	s := fixture(t, "claude-after-first-auto-turn")
	i := strings.LastIndex(s.Text, "\n❯\n")
	if i < 0 {
		t.Fatal("fixture has no empty Claude input box")
	}
	s.Text = s.Text[:i] + "\n❯ Try \"refactor <filepath>\"\n" + s.Text[i+len("\n❯\n"):]
	v := defaultTable(t).Evaluate("claude", s)
	if v.State != StateReady || v.Input != "" {
		t.Fatalf("verdict %+v, want ready with no input", v)
	}
}

// TestEvaluate_DialogRowInTheFooterIsBlocked: every blocking row is checked
// against the rows under the box, where no dialog text belongs.
func TestEvaluate_DialogRowInTheFooterIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-acceptedits")
	s.Text += "\n  Esc to cancel · Tab to amend"
	if v := tab.Evaluate("claude", s); v.State != StateBlocked {
		t.Fatalf("verdict %+v, want blocked", v)
	}
}

// TestEvaluate_TextBelowThePromptIsNotFooter: the box must sit at the bottom
// with only footer rows under it. Unindented text below means something is
// drawn under the box, so the box is not the live input.
func TestEvaluate_TextBelowThePromptIsNotFooter(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "claude-ready-acceptedits")
	s.Text += "\nsomething drawn below the input box"
	if v := tab.Evaluate("claude", s); v.Ready() {
		t.Fatalf("verdict %+v, want not ready", v)
	}
}

// TestEvaluate_ShellPromptIsNotClaude: starship draws the same `❯` glyph
// claude uses. Without the input box's rule lines it is not a claude prompt,
// even if herdr were to misreport the agent.
func TestEvaluate_ShellPromptIsNotClaude(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "shell-idle")
	s.Agent, s.Status = "claude", "idle"
	if v := tab.Evaluate("claude", s); v.State != StateNotReady {
		t.Fatalf("verdict %+v, want not-ready", v)
	}
}

// TestEvaluate_PiTranscriptIsNotADialog: pi draws transcript rows indented
// one space, as it draws its dialogs. With the editor at the bottom, a reply
// that quotes a dialog's wording is transcript.
func TestEvaluate_PiTranscriptIsNotADialog(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "pi-ready-after-turn")
	box := strings.LastIndex(s.Text, "\n─")
	box = strings.LastIndex(s.Text[:box], "\n─")
	s.Text = s.Text[:box] + "\n Trust project folder?\n → Trust\n ↑↓ navigate  enter select  escape/ctrl+c cancel" + s.Text[box:]
	if v := tab.Evaluate("pi", s); !v.Ready() {
		t.Fatalf("verdict %+v, want ready", v)
	}
}

// TestEvaluate_PiDialogRowInTheFooterIsBlocked: a selector footer under the
// editor is checked, as for claude.
func TestEvaluate_PiDialogRowInTheFooterIsBlocked(t *testing.T) {
	tab := defaultTable(t)
	s := fixture(t, "pi-ready")
	s.Text += "\n ↑↓ navigate  enter select  escape/ctrl+c cancel"
	if v := tab.Evaluate("pi", s); v.State != StateBlocked {
		t.Fatalf("verdict %+v, want blocked", v)
	}
}

func TestEvaluate_UnknownHarness(t *testing.T) {
	v := defaultTable(t).Evaluate("gemini", fixture(t, "claude-ready-acceptedits"))
	if v.State != StateNotReady || !strings.Contains(v.Reason, `"gemini"`) {
		t.Fatalf("verdict %+v, want not-ready naming the harness", v)
	}
}

func TestParse_Refusals(t *testing.T) {
	for name, src := range map[string]string{
		"wrong version":  "version = 2\n[harness.claude]\nagent='claude'\nprompt='x'\n",
		"unknown key":    "version = 1\nsurprise = true\n[harness.claude]\nagent='claude'\nprompt='x'\n",
		"no harness":     "version = 1\n",
		"no agent":       "version = 1\n[harness.claude]\nprompt='x'\n",
		"no prompt":      "version = 1\n[harness.claude]\nagent='claude'\n",
		"bad prompt":     "version = 1\n[harness.claude]\nagent='claude'\nprompt='('\n",
		"nameless block": "version = 1\n[[blocking]]\nany=['x']\n[harness.claude]\nagent='claude'\nprompt='x'\n",
		"empty block":    "version = 1\n[[blocking]]\nname='x'\n[harness.claude]\nagent='claude'\nprompt='x'\n",
		"bad block":      "version = 1\n[[blocking]]\nname='x'\nany=['(']\n[harness.claude]\nagent='claude'\nprompt='x(?P<footer>)'\n",
		"no footer":      "version = 1\n[harness.claude]\nagent='claude'\nprompt='x'\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(src)); !errors.Is(err, ErrTable) {
				t.Fatalf("err = %v, want ErrTable", err)
			}
		})
	}
}

// skipWithoutOverride skips where the override is refused outright: it needs
// O_NOFOLLOW and an owner check (table_other.go).
func skipWithoutOverride(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("predicate overrides are unix-only")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	good := "version = 1\n[harness.claude]\nagent='claude'\nprompt='(?m)^READY(?P<footer>)$'\n"

	t.Run("missing file uses the built-in table", func(t *testing.T) {
		tab, err := Load(filepath.Join(dir, "absent.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if v := tab.Evaluate("codex", fixture(t, "codex-ready")); !v.Ready() {
			t.Fatalf("built-in table lost codex: %+v", v)
		}
	})

	t.Run("override replaces the table whole", func(t *testing.T) {
		skipWithoutOverride(t)
		p := filepath.Join(dir, "override.toml")
		if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		tab, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if v := tab.Evaluate("codex", fixture(t, "codex-ready")); v.Ready() {
			t.Fatal("an override without codex still knew codex")
		}
		if v := tab.Evaluate("claude", Screen{Text: "READY", Agent: "claude", Status: "idle"}); !v.Ready() {
			t.Fatalf("override not applied: %+v", v)
		}
	})

	t.Run("symlink refused", func(t *testing.T) {
		skipWithoutOverride(t)
		target := filepath.Join(dir, "target.toml")
		if err := os.WriteFile(target, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.toml")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(link); !errors.Is(err, ErrTable) {
			t.Fatalf("err = %v, want ErrTable", err)
		}
	})

	t.Run("group-writable refused", func(t *testing.T) {
		skipWithoutOverride(t)
		p := filepath.Join(dir, "loose.toml")
		if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o620); err != nil { //nolint:gosec // G302: the test needs a group-writable file to prove Load refuses it
			t.Fatal(err)
		}
		if _, err := Load(p); !errors.Is(err, ErrTable) {
			t.Fatalf("err = %v, want ErrTable", err)
		}
	})
}
