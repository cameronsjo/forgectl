// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package herdrapp is a small client for the herdr-app window CLI: it reads
// the window's spaces, tabs and panes (`herdr-app ls`) and opens spaces,
// tabs and splits (`herdr-app do space.new|tab.new|pane.split <json>`).
//
// Every call goes through the sensitive runner, so a harness argv and a cwd
// reach herdr-app's argv and nothing else. The argv a launch carries is a
// JSON array built here, never a shell string: herdr-app passes each element
// to the terminal's shell as a positional parameter. Nothing here types into
// a terminal.
package herdrapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Output caps: an `ls` reply for a full window is tens of KiB.
const (
	stdoutCap = exec.MaxOutputBytes
	stderrCap = 1 << 14
)

// maxIDLen bounds a herdr-app space, tab or pane id ("sp", "tb" or "p" and
// 32 hex digits today).
const maxIDLen = 64

// maxNameLen bounds a space or tab name forgectl passes to herdr-app.
const maxNameLen = 128

// ErrBadRequest reports a launch forgectl will not pass to herdr-app.
var ErrBadRequest = errors.New("herdr-app: invalid request")

// ErrFailed reports a herdr-app call that failed. Its text carries herdr-app's
// own error message, escaped for a terminal.
var ErrFailed = errors.New("herdr-app: the call failed")

// Client runs one herdr-app binary, pinned at construction.
type Client struct {
	run  exec.SensitiveRunner
	path string
}

// New builds a client for the herdr-app at path, which must be absolute.
func New(run exec.SensitiveRunner, path string) (*Client, error) {
	if run == nil {
		return nil, fmt.Errorf("%w: no runner", ErrBadRequest)
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: herdr-app path must be absolute", ErrBadRequest)
	}
	return &Client{run: run, path: path}, nil
}

// Layout is what `herdr-app ls` reports: the window's spaces, each with its
// tabs and their terminal panes. Fields herdr-app adds are ignored.
type Layout struct {
	Spaces []Space `json:"spaces"`
}

// Space is one herdr-app space.
type Space struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Folder  string  `json:"folder"`
	Machine *string `json:"machine"`
	Tabs    []Tab   `json:"tabs"`
}

// Tab is one tab of a space.
type Tab struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Terminals []Pane `json:"terminals"`
}

// Pane is one terminal pane of a tab.
type Pane struct {
	Terminal string `json:"terminal"`
	Pane     string `json:"pane"`
}

// Local reports whether the space lives on this computer.
func (s Space) Local() bool { return s.Machine == nil || *s.Machine == "" }

// PaneOf returns the pane id showing terminal, if the window shows it.
func (l Layout) PaneOf(terminal string) (string, bool) {
	for _, s := range l.Spaces {
		for _, t := range s.Tabs {
			for _, p := range t.Terminals {
				if p.Terminal == terminal && validID("p", p.Pane) {
					return p.Pane, true
				}
			}
		}
	}
	return "", false
}

// Space returns the space with id, if the window has one.
func (l Layout) Space(id string) (Space, bool) {
	for _, s := range l.Spaces {
		if s.ID == id {
			return s, true
		}
	}
	return Space{}, false
}

// Placed is what a launch reports: where the new terminal went. Space and Tab
// are empty for a split, which stays in the tab it splits.
type Placed struct {
	Space    string `json:"space"`
	Tab      string `json:"tab"`
	Pane     string `json:"pane"`
	Terminal string `json:"terminal"`
}

// Layout runs `herdr-app ls`.
func (c *Client) Layout(ctx context.Context) (Layout, error) {
	res, err := c.run.RunSensitive(ctx, c.command(exec.KindHerdrAppLs, exec.MustFixed("ls")))
	if err != nil {
		return Layout{}, c.failure("ls", res, err)
	}
	raw, complete := res.Stdout.CopyBytesForParse()
	if !complete {
		return Layout{}, fmt.Errorf("%w: herdr-app ls output was over %d bytes", ErrFailed, stdoutCap)
	}
	var l Layout
	if err := json.Unmarshal(raw, &l); err != nil {
		return Layout{}, fmt.Errorf("%w: herdr-app ls is not the JSON forgectl reads", ErrFailed)
	}
	return l, nil
}

// spaceNew is space.new's argument object. focus is always false: a restore
// never moves the person's view.
type spaceNew struct {
	Name   string   `json:"name"`
	Folder string   `json:"folder"`
	Tab    string   `json:"tab,omitempty"`
	Argv   []string `json:"argv"`
	Focus  bool     `json:"focus"`
}

type tabNew struct {
	Name   string   `json:"name,omitempty"`
	Space  string   `json:"space"`
	Folder string   `json:"folder"`
	Argv   []string `json:"argv"`
	Focus  bool     `json:"focus"`
}

type paneSplit struct {
	Direction string   `json:"direction"`
	Pane      string   `json:"pane"`
	Argv      []string `json:"argv"`
}

// NewSpace runs space.new: a space called name whose first tab (tabName)
// runs argv in folder, without moving the person's view.
func (c *Client) NewSpace(ctx context.Context, name, folder, tabName string, argv []string) (Placed, error) {
	if err := checkLaunch(folder, argv); err != nil {
		return Placed{}, err
	}
	if !validName(name) || (tabName != "" && !validName(tabName)) || name == "" {
		return Placed{}, fmt.Errorf("%w: a space or tab name is 1-%d printable characters", ErrBadRequest, maxNameLen)
	}
	return c.do(ctx, exec.MustFixed("space.new"), "space.new", spaceNew{Name: name, Folder: folder, Tab: tabName, Argv: argv})
}

// NewTab runs tab.new: a tab called name in space that runs argv in folder,
// without moving the person's view.
func (c *Client) NewTab(ctx context.Context, space, name, folder string, argv []string) (Placed, error) {
	if err := checkLaunch(folder, argv); err != nil {
		return Placed{}, err
	}
	if !validID("sp", space) {
		return Placed{}, fmt.Errorf("%w: space must be a herdr-app space id", ErrBadRequest)
	}
	if name != "" && !validName(name) {
		return Placed{}, fmt.Errorf("%w: a tab name is 1-%d printable characters", ErrBadRequest, maxNameLen)
	}
	return c.do(ctx, exec.MustFixed("tab.new"), "tab.new", tabNew{Name: name, Space: space, Folder: folder, Argv: argv})
}

// Split runs pane.split: a new terminal running argv to the right of pane, in
// that pane's tab. herdr-app starts it in the split pane's folder.
func (c *Client) Split(ctx context.Context, pane string, argv []string) (Placed, error) {
	if err := checkArgv(argv); err != nil {
		return Placed{}, err
	}
	if !validID("p", pane) {
		return Placed{}, fmt.Errorf("%w: pane must be a herdr-app pane id", ErrBadRequest)
	}
	return c.do(ctx, exec.MustFixed("pane.split"), "pane.split", paneSplit{Direction: "right", Pane: pane, Argv: argv})
}

func (c *Client) do(ctx context.Context, verb exec.Arg, name string, args any) (Placed, error) {
	// termsafe:allow-raw-json herdr-app argv payload: the values must reach herdr-app exactly, and no terminal shows it
	payload, err := json.Marshal(args)
	if err != nil {
		return Placed{}, fmt.Errorf("%w: %s arguments: %w", ErrBadRequest, name, err)
	}
	res, runErr := c.run.RunSensitive(ctx, c.command(exec.KindHerdrAppDo, exec.MustFixed("do"), verb, exec.Opaque(string(payload))))
	if runErr != nil {
		return Placed{}, c.failure(name, res, runErr)
	}
	raw, complete := res.Stdout.CopyBytesForParse()
	if !complete {
		return Placed{}, fmt.Errorf("%w: herdr-app %s output was over %d bytes", ErrFailed, name, stdoutCap)
	}
	var p Placed
	if err := json.Unmarshal(raw, &p); err != nil || !hcadapter.ValidAddress(p.Terminal) {
		return Placed{}, fmt.Errorf("%w: herdr-app %s did not name the new terminal", ErrFailed, name)
	}
	return p, nil
}

func (c *Client) command(kind exec.CommandKind, args ...exec.Arg) exec.SensitiveCommand {
	return exec.SensitiveCommand{
		Kind: kind,
		Path: exec.Secret(c.path),
		Args: args,
		// The launching session's handles are dropped: herdr-app passes its
		// own environment to the terminals it starts, never this one's.
		Env:       []exec.EnvMutation{exec.UnsetLauncherSessionHandles(), exec.UnsetRexHandles()},
		StdoutCap: stdoutCap,
		StderrCap: stderrCap,
	}
}

// failure names the verb and, when herdr-app answered {"error": "..."}, its
// message, escaped and capped.
func (c *Client) failure(verb string, res exec.SensitiveResult, runErr error) error {
	raw, _ := res.Stdout.CopyBytesForParse()
	var reply struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &reply) == nil && reply.Error != "" {
		return fmt.Errorf("%w: herdr-app %s: %s", ErrFailed, verb, termsafe.SafeLineMax(reply.Error, 200))
	}
	return fmt.Errorf("%w: herdr-app %s: %s", ErrFailed, verb, termsafe.SafeLineMax(runErr.Error(), 200))
}

func checkLaunch(folder string, argv []string) error {
	if !filepath.IsAbs(folder) || filepath.Clean(folder) != folder || !printable(folder) {
		return fmt.Errorf("%w: folder must be an absolute, clean path", ErrBadRequest)
	}
	return checkArgv(argv)
}

func checkArgv(argv []string) error {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return fmt.Errorf("%w: argv must start with an absolute program path", ErrBadRequest)
	}
	for _, a := range argv {
		if !printable(a) {
			return fmt.Errorf("%w: argv holds a control character or invalid UTF-8", ErrBadRequest)
		}
	}
	return nil
}

// validID reports whether s is a herdr-app id with prefix: the prefix, then
// 1-64 lowercase letters or digits.
func validID(prefix, s string) bool {
	if !strings.HasPrefix(s, prefix) || len(s) <= len(prefix) || len(s) > maxIDLen {
		return false
	}
	for _, r := range s[len(prefix):] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// ValidSpaceID reports whether s has the shape of a herdr-app space id.
func ValidSpaceID(s string) bool { return validID("sp", s) }

// ValidTabID reports whether s has the shape of a herdr-app tab id.
func ValidTabID(s string) bool { return validID("tb", s) }

func validName(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= maxNameLen && printable(s)
}

func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || termsafe.IsUnsafeTerminalRune(r) {
			return false
		}
	}
	return true
}
