// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// wireHookTimeout is the timeout, in seconds, on every hook entry wire writes.
const wireHookTimeout = 5

// wireHarness is one harness whose hook file wire edits: where the file is,
// and which events run which mark.
type wireHarness struct {
	Name string
	// Events in the order wire adds them, each with the mark arguments after
	// the forgectl path.
	Events []wireEvent
	// FirstRun reports whether a missing file is a first run (create it) or a
	// harness that is not set up (refuse).
	FirstRun bool
}

type wireEvent struct {
	Name, Args string
}

// wireHarnesses are the harnesses wire installs hooks for. Pi and agy are
// wired outside forgectl (wireOutside).
var wireHarnesses = []wireHarness{
	{
		Name: "claude",
		Events: []wireEvent{
			{"SessionStart", "resume mark --harness claude --hook-stdin"},
			{"Stop", "resume mark --harness claude --hook-stdin"},
			// mark reads SessionEnd's reason and ends only an explicit exit.
			{"SessionEnd", "resume mark --harness claude --hook-stdin --state ended"},
		},
	},
	{
		// Codex never marks ended: a closed herdr space must leave its
		// session restorable.
		Name: "codex",
		Events: []wireEvent{
			{"SessionStart", "resume mark --harness codex --hook-stdin"},
			{"Stop", "resume mark --harness codex --hook-stdin"},
		},
		FirstRun: true,
	},
}

// wireOutside names the writers that live in other repos.
var wireOutside = []struct{ Name, Where string }{
	{"pi", "pi-extensions (pi-memory/continuity)"},
	{"agy", "dotfiles-core (statusline.sh)"},
}

// Seams for wire, so no test reads the real settings files or this test
// binary's go-build path.
var (
	wireLookupEnv = os.LookupEnv
	wireHomeDir   = os.UserHomeDir
)

func newResumeWireCmd() *cobra.Command {
	var harness string
	var check, dryRun bool
	cmd := &cobra.Command{
		Use:   "wire",
		Short: "Install the Claude Code and Codex hooks that run resume mark",
		Long: `wire adds the hook entries that run forgectl resume mark to Claude Code's
settings.json ($CLAUDE_CONFIG_DIR, else ~/.claude) and Codex's hooks.json
($CODEX_HOME, else ~/.codex), so forgectl resume restore can find their
sessions after a reboot or a closed herdr space.

  Claude Code  SessionStart, Stop: mark; SessionEnd: mark --state ended
               (ended only for an explicit exit; mark reads the reason)
  Codex        SessionStart, Stop: mark (Codex never marks ended)

Each entry runs this forgectl by absolute path (the Homebrew link on PATH
when it is the same file, so an upgrade does not break it), with a 5 second
timeout. An entry is wire's when its whole command is a forgectl path (any)
followed by exactly the mark arguments above: one with another forgectl path
is replaced, never duplicated. A hook that runs resume mark inside a longer
command (foo && forgectl resume mark ...) is the operator's: wire leaves it
and prints a note naming it. Every
other hook and setting is kept; a second run changes nothing. The file is
written through a temp file and a rename and keeps its mode. A symlinked
file is refused, and so is a missing Claude settings.json (Claude Code is
not set up); a missing Codex hooks.json is created.

Pi and agy are wired outside forgectl (pi-extensions and dotfiles-core);
wire only names them.

--check reports each harness wired, missing or stale and exits 1 unless
every one is wired. --dry-run prints the entries it would add and remove and
writes nothing.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runResumeWire(cmd.OutOrStdout(), cmd.ErrOrStderr(), harness, check, dryRun)
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "only this harness: claude or codex (default both)")
	cmd.Flags().BoolVar(&check, "check", false, "report wired, missing or stale; exit 1 unless all are wired; write nothing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the entries that would change; write nothing")
	return cmd
}

// wireStatus is a harness's hook file state.
type wireStatus string

const (
	wireWired   wireStatus = "wired"
	wireMissing wireStatus = "missing"
	wireStale   wireStatus = "stale"
)

// wireChange is one hook entry wire adds or removes.
type wireChange struct {
	Event, Command string
	Add            bool
}

// wirePlan is what merging a harness's entries into its hook file decides.
type wirePlan struct {
	Status  wireStatus
	Changes []wireChange
	// Foreign are hook entries that run resume mark inside a longer command
	// (a user's own compound hook). wire leaves them as they are.
	Foreign []wireChange
	// Out is the new file content; nil when nothing changes.
	Out []byte
}

func runResumeWire(out, warn io.Writer, only string, check, dryRun bool) error {
	harnesses, err := selectWireHarnesses(only)
	if err != nil {
		return err
	}
	var exe string
	if !check {
		exe, err = wireExecutable(warn)
		if err != nil {
			return err
		}
	}
	failed := false
	for _, h := range harnesses {
		path, err := wireHookPath(h.Name)
		if err != nil {
			return err
		}
		if check {
			st, foreign, err := checkWireFile(h, path)
			if err != nil {
				return err
			}
			printWireForeign(out, h, foreign)
			if st != wireWired {
				failed = true
			}
			_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("%s: %s (%s)", h.Name, st, path)))
			continue
		}
		if err := applyWireFile(out, h, path, exe, dryRun); err != nil {
			return err
		}
	}
	if only == "" {
		for _, o := range wireOutside {
			_, _ = fmt.Fprintf(out, "%s: wired outside forgectl, in %s\n", o.Name, o.Where)
		}
	}
	if failed {
		return errors.New("a harness's resume mark hooks are missing or stale; run forgectl resume wire")
	}
	return nil
}

func selectWireHarnesses(only string) ([]wireHarness, error) {
	if only == "" {
		return wireHarnesses, nil
	}
	for _, h := range wireHarnesses {
		if h.Name == only {
			return []wireHarness{h}, nil
		}
	}
	for _, o := range wireOutside {
		if o.Name == only {
			return nil, fmt.Errorf("--harness %s is wired outside forgectl, in %s", only, o.Where)
		}
	}
	return nil, fmt.Errorf("--harness must be claude or codex, got %s", termsafe.QuoteTextMax(only, labelMaxRunes))
}

// wireHookPath is the hook file a harness reads.
func wireHookPath(harness string) (string, error) {
	envKey, sub, name := "CLAUDE_CONFIG_DIR", ".claude", "settings.json"
	if harness == "codex" {
		envKey, sub, name = "CODEX_HOME", ".codex", "hooks.json"
	}
	if v, ok := wireLookupEnv(envKey); ok && v != "" {
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("%s=%s is not an absolute path", envKey, termsafe.QuotePath(v))
		}
		return filepath.Join(v, name), nil
	}
	home, err := wireHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate the home directory: %w", err)
	}
	return filepath.Join(home, sub, name), nil
}

// wireExecutable is the forgectl the hooks run: this binary (never a go run
// build), or the forgectl on PATH when that is the same file under a path an
// upgrade does not move (Homebrew's bin link rather than its Cellar or
// Caskroom target).
func wireExecutable(warn io.Writer) (string, error) {
	exe, err := hooksExecutable()
	if err != nil {
		return "", fmt.Errorf("locate this forgectl binary: %w", err)
	}
	if err := resume.CheckAgentBinary(exe); err != nil {
		return "", err
	}
	if lp, err := hooksLookPath("forgectl"); err == nil && filepath.IsAbs(lp) && lp != exe && !wireVersionedPath(lp) {
		a, aerr := hooksStat(lp)
		b, berr := hooksStat(exe)
		if aerr == nil && berr == nil && os.SameFile(a, b) {
			exe = lp
		}
	}
	if wireVersionedPath(exe) {
		_, _ = fmt.Fprintln(warn, safeText("forgectl: WARNING: "+exe+" is inside a versioned install directory; an upgrade will break the hooks until wire is run again (run wire from the forgectl on PATH)"))
	}
	return exe, nil
}

// wireVersionedPath reports a path inside a Homebrew versioned directory.
func wireVersionedPath(p string) bool {
	s := filepath.ToSlash(p)
	return strings.Contains(s, "/Cellar/") || strings.Contains(s, "/Caskroom/")
}

// wireCommand is the hook command for one event.
func wireCommand(exe string, e wireEvent) (string, error) {
	q, err := shellQuote(exe)
	if err != nil {
		return "", fmt.Errorf("forgectl path %s %w", termsafe.QuotePath(exe), err)
	}
	return q + " " + e.Args, nil
}

// readWireFile reads a hook file, refusing anything but a regular file. A
// missing file reads as nil with exists false.
func readWireFile(path string) (data []byte, mode fs.FileMode, exists bool, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("inspect %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, 0, false, fmt.Errorf("%s is a symlink; wire edits only a regular file (edit the file it points to, or point the harness's config directory at it)", termsafe.QuotePath(path))
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%s is not a regular file", termsafe.QuotePath(path))
	}
	data, err = os.ReadFile(path) //nolint:gosec // G304: the harness's own hook file, at the path its config directory names
	if err != nil {
		return nil, 0, false, fmt.Errorf("read %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	return data, fi.Mode().Perm(), true, nil
}

func checkWireFile(h wireHarness, path string) (wireStatus, []wireChange, error) {
	data, _, exists, err := readWireFile(path)
	if err != nil {
		return "", nil, err
	}
	if !exists {
		return wireMissing, nil, nil
	}
	exe, err := wireExecutable(io.Discard)
	if err != nil {
		return "", nil, err
	}
	plan, err := planWire(h, data, exists, exe)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", termsafe.QuotePath(path), err)
	}
	return plan.Status, plan.Foreign, nil
}

// printWireForeign names the hooks wire leaves alone though they run mark.
func printWireForeign(out io.Writer, h wireHarness, foreign []wireChange) {
	for _, c := range foreign {
		_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("note %s %s: left as is, runs resume mark inside a longer command: %s", h.Name, c.Event, c.Command)))
	}
}

func applyWireFile(out io.Writer, h wireHarness, path, exe string, dryRun bool) error {
	data, mode, exists, err := readWireFile(path)
	if err != nil {
		return err
	}
	if !exists && !h.FirstRun {
		return fmt.Errorf("%s does not exist; start Claude Code once so it is set up, then run wire again", termsafe.QuotePath(path))
	}
	if !exists {
		mode = 0o600
		if _, err := os.Stat(filepath.Dir(path)); err != nil {
			return fmt.Errorf("%s: %w; is %s set up?", termsafe.QuotePath(filepath.Dir(path)), termsafe.Error(err), h.Name)
		}
	}
	plan, err := planWire(h, data, exists, exe)
	if err != nil {
		return fmt.Errorf("%s: %w", termsafe.QuotePath(path), err)
	}
	printWireForeign(out, h, plan.Foreign)
	for _, c := range plan.Changes {
		sign := "-"
		if c.Add {
			sign = "+"
		}
		_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("%s %s %s: %s", sign, h.Name, c.Event, c.Command)))
	}
	switch {
	case plan.Out == nil:
		_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("%s: already wired (%s)", h.Name, path)))
		return nil
	case dryRun:
		_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("%s: %s; would write %s", h.Name, plan.Status, path)))
		return nil
	}
	if err := writeWireFile(path, data, plan.Out, mode, exists); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("%s: wired (%s)", h.Name, path)))
	return nil
}

// writeWireFile replaces path with data through a temp file and a rename in
// the same directory, keeping mode. It refuses when the file changed since it
// was read (the harness rewrote it meanwhile), so that write is not lost.
func writeWireFile(path string, was, data []byte, mode fs.FileMode, existed bool) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".wire-*")
	if err != nil {
		return fmt.Errorf("create a temp file in %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName) // a failed write leaves no temp behind
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // the write error is the one worth reporting
		return termsafe.Error(err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close() // the chmod error is the one worth reporting
		return termsafe.Error(err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() // the sync error is the one worth reporting
		return termsafe.Error(err)
	}
	if err := tmp.Close(); err != nil {
		return termsafe.Error(err)
	}
	now, _, exists, err := readWireFile(path)
	if err != nil {
		return err
	}
	if exists != existed || !bytes.Equal(now, was) {
		return fmt.Errorf("%s changed while wire ran; run it again", termsafe.QuotePath(path))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	return nil
}

// planWire merges h's entries into a hook file's content. It does no I/O.
//
// An entry is ours when its whole command is one wire would write, with any
// forgectl path (wireOwnedCommand). One that runs mark inside a longer
// command is the operator's: it is kept and listed in Foreign.
// An event is wired when it holds exactly one of ours, equal to the wanted
// entry, alone in a group with no matcher. Otherwise every one of ours in
// that event is removed (a group left with no hooks goes too) and one fresh
// group is appended. Everything else keeps its value and key order; the
// file is re-indented with two spaces only when something changes.
func planWire(h wireHarness, data []byte, exists bool, exe string) (wirePlan, error) {
	top, err := parseJSONObject(data, exists)
	if err != nil {
		return wirePlan{}, err
	}
	hooksRaw, hasHooks := top.get("hooks")
	hooks := jsonObject{}
	if hasHooks {
		if hooks, err = parseJSONObject(hooksRaw, true); err != nil {
			return wirePlan{}, fmt.Errorf("hooks: %w", err)
		}
	}
	marker := " resume mark --harness " + h.Name
	var changes, foreign []wireChange
	wired, ours := 0, 0
	for _, e := range h.Events {
		want, err := wireCommand(exe, e)
		if err != nil {
			return wirePlan{}, err
		}
		arrRaw, hasEvent := hooks.get(e.Name)
		var groups []json.RawMessage
		if hasEvent {
			if err := json.Unmarshal(arrRaw, &groups); err != nil {
				return wirePlan{}, fmt.Errorf("hooks.%s is not an array: %w", e.Name, err)
			}
		}
		found, exact := []string{}, 0
		kept := make([]json.RawMessage, 0, len(groups))
		for gi, g := range groups {
			group, err := parseJSONObject(g, true)
			if err != nil {
				return wirePlan{}, fmt.Errorf("hooks.%s[%d]: %w", e.Name, gi, err)
			}
			innerRaw, ok := group.get("hooks")
			if !ok {
				kept = append(kept, g)
				continue
			}
			var inner []json.RawMessage
			if err := json.Unmarshal(innerRaw, &inner); err != nil {
				return wirePlan{}, fmt.Errorf("hooks.%s[%d].hooks is not an array: %w", e.Name, gi, err)
			}
			_, hasMatcher := group.get("matcher")
			rest := make([]json.RawMessage, 0, len(inner))
			for _, hk := range inner {
				var entry struct {
					Type    string   `json:"type"`
					Command string   `json:"command"`
					Timeout *float64 `json:"timeout"`
				}
				if json.Unmarshal(hk, &entry) != nil || !wireOwnedCommand(h, entry.Command) {
					if strings.Contains(entry.Command, marker) {
						foreign = append(foreign, wireChange{Event: e.Name, Command: entry.Command})
					}
					rest = append(rest, hk)
					continue
				}
				found = append(found, entry.Command)
				if entry.Type == "command" && entry.Command == want && entry.Timeout != nil && *entry.Timeout == wireHookTimeout && len(inner) == 1 && !hasMatcher {
					exact++
				}
			}
			switch {
			case len(rest) == len(inner):
				kept = append(kept, g)
			case len(rest) > 0:
				group.set("hooks", encodeJSONArray(rest))
				kept = append(kept, group.encode())
			}
		}
		ours += len(found)
		if len(found) == 1 && exact == 1 {
			wired++
			continue
		}
		for _, f := range found {
			changes = append(changes, wireChange{Event: e.Name, Command: f})
		}
		changes = append(changes, wireChange{Event: e.Name, Command: want, Add: true})
		fresh, err := wireGroup(want)
		if err != nil {
			return wirePlan{}, err
		}
		kept = append(kept, fresh)
		hooks.set(e.Name, encodeJSONArray(kept))
	}
	plan := wirePlan{Status: wireStale, Changes: changes, Foreign: foreign}
	switch {
	case wired == len(h.Events):
		plan.Status = wireWired
		return plan, nil
	case ours == 0:
		plan.Status = wireMissing
	}
	top.set("hooks", hooks.encode())
	var buf bytes.Buffer
	if err := json.Indent(&buf, top.encode(), "", "  "); err != nil {
		return wirePlan{}, err
	}
	buf.WriteByte('\n')
	plan.Out = buf.Bytes()
	return plan, nil
}

// wireOwnedCommand reports whether command is one wire would write for h:
// a forgectl binary (one shell word: an absolute path whose base name is
// forgectl, or bare forgectl), a space, and exactly the mark arguments of one
// of h's events. Only these are replaced or removed; anything longer is the
// operator's.
func wireOwnedCommand(h wireHarness, command string) bool {
	for _, e := range h.Events {
		word, ok := strings.CutSuffix(command, " "+e.Args)
		if !ok {
			continue
		}
		p, ok := unquoteShellWord(word)
		if ok && filepath.Base(p) == "forgectl" && (p == "forgectl" || filepath.IsAbs(p)) {
			return true
		}
	}
	return false
}

// unquoteShellWord reads one shell word in the forms shellQuote writes: a
// bare word of shellWordRe, or single-quoted runs joined by \'. Anything else
// (spaces, operators, other quoting) is not one word.
func unquoteShellWord(w string) (string, bool) {
	if shellWordRe.MatchString(w) {
		return w, true
	}
	var b strings.Builder
	for w != "" {
		switch {
		case strings.HasPrefix(w, `\'`):
			b.WriteByte('\'')
			w = w[2:]
		case w[0] == '\'':
			end := strings.IndexByte(w[1:], '\'')
			if end < 0 {
				return "", false
			}
			b.WriteString(w[1 : 1+end])
			w = w[end+2:]
		default:
			return "", false
		}
	}
	return b.String(), b.Len() > 0
}

// wireGroup is the hook group wire appends for one event.
func wireGroup(command string) (json.RawMessage, error) {
	var buf bytes.Buffer
	// termsafe:allow-raw-json a harness hook file's bytes, never terminal output
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(map[string]any{"hooks": []map[string]any{{"type": "command", "command": command, "timeout": wireHookTimeout}}})
	return bytes.TrimSpace(buf.Bytes()), err
}

// jsonObject is a JSON object that keeps its key order and every value's
// bytes, so an edit to one key leaves the rest as they were.
type jsonObject []jsonField

type jsonField struct {
	Key string
	Val json.RawMessage
}

// parseJSONObject reads one JSON object. Empty input reads as an empty
// object only when the file did not exist.
func parseJSONObject(data []byte, exists bool) (jsonObject, error) {
	if !exists {
		return jsonObject{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(stripBOM(data)))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	obj := jsonObject{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("not JSON: %w", err)
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("not a JSON object")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("not JSON: %w", err)
		}
		obj = append(obj, jsonField{Key: key, Val: val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the JSON object")
	}
	return obj, nil
}

func (o jsonObject) get(key string) (json.RawMessage, bool) {
	for _, f := range o {
		if f.Key == key {
			return f.Val, true
		}
	}
	return nil, false
}

// set replaces key's value in place, or appends the key.
func (o *jsonObject) set(key string, val json.RawMessage) {
	for i := range *o {
		if (*o)[i].Key == key {
			(*o)[i].Val = val
			return
		}
	}
	*o = append(*o, jsonField{Key: key, Val: val})
}

// encode writes the object back with each value's bytes as read. Values are
// not passed through json.Marshal, which would HTML-escape "<", ">" and "&"
// in every hook command it touched.
func (o jsonObject) encode() json.RawMessage {
	var buf bytes.Buffer
	// termsafe:allow-raw-json a harness hook file's bytes, never terminal output
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	buf.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		_ = enc.Encode(f.Key) // a string always encodes
		buf.Truncate(buf.Len() - 1)
		buf.WriteByte(':')
		buf.Write(f.Val)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// encodeJSONArray joins raw values into a JSON array, bytes as read.
func encodeJSONArray(vals []json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, v := range vals {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(v)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}
