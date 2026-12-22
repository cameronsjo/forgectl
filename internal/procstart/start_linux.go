//go:build linux

package procstart

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// unitsPerSecond is procStart's resolution: /proc reports start times in
// USER_HZ ticks, which the kernel ABI fixes at 100 a second.
const unitsPerSecond = 100

// procStart returns pid's start time in clock ticks since boot (field 22 of
// /proc/<pid>/stat), and whether it is a zombie. A stat file the kernel will
// not let this process read is ErrUnreadable; any other read failure is
// ErrNoProcess.
func procStart(pid int) (start int64, zombie bool, err error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return 0, false, ErrUnreadable
		}
		return 0, false, ErrNoProcess
	}
	// The command name sits in parentheses and may itself hold spaces or
	// parentheses, so fields are counted from the LAST ')'.
	i := bytes.LastIndexByte(data, ')')
	if i < 0 || i+2 > len(data) {
		return 0, false, fmt.Errorf("procstart: malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(string(data[i+2:]))
	const stateField, startField = 0, 19 // fields 3 and 22, counted after the name
	if len(fields) <= startField {
		return 0, false, fmt.Errorf("procstart: short /proc/%d/stat", pid)
	}
	start, err = strconv.ParseInt(fields[startField], 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("procstart: /proc/%d/stat starttime: %w", pid, err)
	}
	state := fields[stateField]
	return start, state == "Z" || state == "X", nil
}
