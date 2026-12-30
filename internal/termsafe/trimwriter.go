package termsafe

import "io"

// TrailingTrimWriter drops spaces and tabs that end a line while preserving
// intervening CSI SGR color sequences (`ESC [ ... final`), so fixed-width styled
// frames rendered off a terminal shed trailing padding without losing resets.
// Call Flush after the frame ends so bytes held without a trailing newline are
// never dropped.
type TrailingTrimWriter struct {
	w          io.Writer
	held, keep []byte
	esc        []byte
	escOpen    bool
	csi        bool
}

// NewTrailingTrimWriter wraps w in a TrailingTrimWriter.
func NewTrailingTrimWriter(w io.Writer) *TrailingTrimWriter {
	return &TrailingTrimWriter{w: w}
}

// Write reports len(p) on success, as io.Writer requires, not the count of
// bytes forwarded.
func (t *TrailingTrimWriter) Write(p []byte) (int, error) {
	out := make([]byte, 0, len(p))
	for _, b := range p {
		out = t.step(out, b)
	}
	if len(out) > 0 {
		if _, err := t.w.Write(out); err != nil {
			return 0, err //nolint:wrapcheck // a writer must return the sink's error as is
		}
	}
	return len(p), nil
}

func (t *TrailingTrimWriter) step(out []byte, b byte) []byte {
	switch {
	case t.csi:
		t.esc = append(t.esc, b)
		if b >= 0x40 && b <= 0x7e {
			t.held = append(t.held, t.esc...)
			t.keep = append(t.keep, t.esc...)
			t.esc, t.escOpen, t.csi = t.esc[:0], false, false
		}
		return out
	case t.escOpen:
		if b == '[' {
			t.esc = append(t.esc, b)
			t.csi = true
			return out
		}
		out = t.release(out)
		out = append(out, t.esc...)
		t.esc, t.escOpen = t.esc[:0], false
		return t.step(out, b)
	}
	switch b {
	case 0x1b:
		t.esc = append(t.esc[:0], b)
		t.escOpen = true
	case ' ', '\t':
		t.held = append(t.held, b)
	case '\n', '\r':
		out = append(out, t.keep...)
		t.held, t.keep = t.held[:0], t.keep[:0]
		out = append(out, b)
	default:
		out = t.release(out)
		out = append(out, b)
	}
	return out
}

func (t *TrailingTrimWriter) release(out []byte) []byte {
	out = append(out, t.held...)
	t.held, t.keep = t.held[:0], t.keep[:0]
	return out
}

// Flush writes out any bytes still held at the end of a stream.
func (t *TrailingTrimWriter) Flush() error {
	out := t.release(nil)
	out = append(out, t.esc...)
	t.esc, t.escOpen, t.csi = t.esc[:0], false, false
	if len(out) == 0 {
		return nil
	}
	_, err := t.w.Write(out)
	return err //nolint:wrapcheck // a writer must return the sink's error as is
}
