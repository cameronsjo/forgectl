//go:build !darwin && !linux

package procstart

// unitsPerSecond is zero: no start time is readable, so Near never matches.
const unitsPerSecond = 0

// procStart is unavailable here, so Matches always refuses.
func procStart(int) (int64, bool, error) { return 0, false, ErrUnsupported }
