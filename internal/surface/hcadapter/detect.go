package hcadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"syscall"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// `surface detect` asks what is here without changing it. Every hc command
// starts a core when none answers (measured on hc 0.1.15), `hc server status`
// included, so CoreStateOf runs no hc at all, and the two reads below are for a
// caller that has seen CoreRunning.

// CoreState says whether an hc core is running.
type CoreState string

const (
	// CoreRunning: a core listens on the selected session's socket.
	CoreRunning CoreState = "running"
	// CoreNotRunning: nothing listens at any path hc is known to use.
	CoreNotRunning CoreState = "not-running"
	// CoreUnknown: a path could not be checked, or the selection is not one hc
	// accepts, so neither can be said.
	CoreUnknown CoreState = "unknown"
)

// CoreStateOf reports the state of the core getenv selects, by connecting to
// its socket. It runs no hc.
//
// It looks only where a forgectl hc call would: those calls drop
// HC_TERMINAL_SOCKET, and hc does not fall back to HOME when XDG_STATE_HOME is
// set. A core listening anywhere else would not keep hc from starting one. With
// XDG_RUNTIME_DIR set, both it and the state home count, because which one hc
// uses changed between 0.1.15 and 0.1.23.
func CoreStateOf(ctx context.Context, getenv func(string) string) CoreState {
	if _, err := Selection(getenv); err != nil {
		return CoreUnknown
	}
	seen := func(key string) string {
		if key == "HC_TERMINAL_SOCKET" || (key == "HOME" && getenv("XDG_STATE_HOME") != "") {
			return ""
		}
		return getenv(key)
	}
	if CoreAnswers(ctx, seen) {
		return CoreRunning
	}
	candidates := SocketCandidates(seen)
	if len(candidates) == 0 {
		return CoreUnknown
	}
	for _, p := range candidates {
		if !nothingListens(ctx, p) {
			return CoreUnknown
		}
	}
	return CoreNotRunning
}

// nothingListens reports a path proved to have no listener: it does not exist,
// is not a socket, or refuses the connection.
func nothingListens(ctx context.Context, path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	if fi.Mode().Type() != fs.ModeSocket {
		return true
	}
	conn, err := (&net.Dialer{Timeout: coreDialTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, fs.ErrNotExist)
	}
	_ = conn.Close() // a core came up since CoreAnswers looked
	return false
}

// CoreVersion returns the running core's version from `hc server status`. Ask
// it only after CoreStateOf says CoreRunning: with none running, hc starts one.
func (a *Adapter) CoreVersion(ctx context.Context) (string, error) {
	raw, err := a.query(ctx, "server status", exec.KindHcReadiness,
		exec.MustFixed("server"), exec.MustFixed("status"), exec.MustFixed("--json"))
	if err != nil {
		return "", err
	}
	var st struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &st); err != nil || st.Version == "" {
		return "", fmt.Errorf("%w: hc server status reports no version", ErrQueryFailed)
	}
	return st.Version, nil
}

// LiveTerminal is a terminal whose program is running.
type LiveTerminal struct {
	PID int
	// Space is the herdr-app space the terminal is labeled for (herdr.space),
	// or "".
	Space string
}

// LiveTerminalAt reads the terminal at address on the core this environment
// selects. The same rule applies as for CoreVersion. ErrNoTerminal means that
// core has no such terminal.
func (a *Adapter) LiveTerminalAt(ctx context.Context, address string) (LiveTerminal, error) {
	if !ValidAddress(address) {
		return LiveTerminal{}, ErrBadAddress
	}
	raw, err := a.GetJSON(ctx, address)
	if err != nil {
		return LiveTerminal{}, err
	}
	var t struct {
		Address string `json:"address"`
		State   string `json:"state"`
		PID     int    `json:"pid"`

		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.Address != address {
		return LiveTerminal{}, fmt.Errorf("%w: hc get returned no usable terminal", ErrQueryFailed)
	}
	if t.State != stateLive || t.PID <= 1 {
		return LiveTerminal{}, fmt.Errorf("%w: hc get reports no running program at %s", ErrQueryFailed, address)
	}
	live := LiveTerminal{PID: t.PID}
	if space := t.Labels[spaceLabel]; validSpaceID(space) {
		live.Space = space
	}
	return live, nil
}
