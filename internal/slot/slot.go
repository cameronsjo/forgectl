// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package slot is a machine-wide counting semaphore with one waiting line,
// so heavy runs (test suites, builds) started by different sessions do not
// all run at once (forgectl#1498).
//
// Every caller owns one ticket file and holds a flock on it for as long as it
// waits or runs. The kernel drops that lock when the process dies, however it
// dies, so a ticket nobody locks belongs to nobody and the next caller
// removes it: a crashed holder never keeps its slot, and no pid or age is
// ever trusted to decide that.
package slot

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
)

// The files, all in one private directory ($XDG_STATE_HOME/forgectl/slots,
// else ~/.local/state/forgectl/slots):
//
//	line.lock          flock(2) target; held for each short look at the line
//	wait-<seq>-<pid>   a caller in the line, flocked by it
//	run-<seq>-<pid>    a caller that has a slot, flocked by it
const (
	leafName = "slots"
	lineLock = "line.lock"
)

// maxTicketBytes bounds how much of a ticket is read.
const maxTicketBytes = 64 << 10

var (
	// ErrTimeout reports a caller that left the line because its wait ran out.
	ErrTimeout = errors.New("no slot came free in time")
	// ErrUnsupported reports a platform without flock.
	ErrUnsupported = errors.New("slots are not supported on this OS; they need a Unix system")
)

// Entry is one live caller.
type Entry struct {
	// PID is the forgectl process that holds the slot or waits for one.
	PID int `json:"pid"`
	// Program is the command's name only. Its arguments are never recorded:
	// they can hold a secret, and other sessions print this.
	Program string `json:"program"`
	Dir     string `json:"dir"`
	// Since is when it got its slot, or when it joined the line.
	Since time.Time `json:"since"`
}

// Status is the line at one moment. Running is oldest first; Waiting is in
// line order.
type Status struct {
	Running []Entry
	Waiting []Entry
}

// Request is one caller's ask for a slot.
type Request struct {
	// Max is the most callers that may hold a slot when this one starts.
	Max int
	// Wait is how long to stay in the line. Zero takes a free slot or gives up.
	Wait time.Duration
	// Program and Dir describe the caller to the others.
	Program string
	Dir     string
	// OnWait, when set, is called once if no slot is free on arrival. Waiting
	// holds only the callers ahead of this one.
	OnWait func(Status)
}

// Line is the machine's waiting line.
type Line struct {
	base string // the directory that holds leafName
}

// Default is the line under forgectl's machine-local state directory.
func Default() (*Line, error) {
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, fmt.Errorf("find the state directory: %w", err)
	}
	return New(filepath.Join(base, "forgectl")), nil
}

// New is a line whose directory is base/slots.
func New(base string) *Line { return &Line{base: base} }
