// Package jsonl streams newline-delimited lines under a fixed per-line byte
// ceiling without aborting or retaining memory when an input line exceeds the
// bound.
//
// bufio.Scanner stops permanently with bufio.ErrTooLong on the first token past
// its buffer cap, turning a safety bound into silent truncation or whole-file
// failure when one oversized record appears early in a log or live stream.
// Scanner and WalkRaw instead read through bufio.Reader.ReadSlice('\n'), drain
// the remainder of any over-long line through a fixed buffer, and resume at the
// next newline.
//
// Leaf package by design: it imports only the Go standard library.
package jsonl

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

const (
	defaultChunkBytes = 64 << 10
	minBufBytes       = 16
)

// Scanner reads newline-delimited lines from an io.Reader under a per-line
// byte bound. When an input line exceeds maxLineBytes, Scan still returns true
// for that logical line with TooLong() == true and Bytes() == nil, then moves
// on to the following line on the next Scan call.
type Scanner struct {
	br         *bufio.Reader
	maxBytes   int
	stripCR    bool
	scratch    []byte
	line       []byte
	tooLong    bool
	terminated bool
	done       bool
	err        error
}

// NewScanner returns a Scanner that strips trailing "\n" and "\r\n" line
// endings and caps each returned line at maxLineBytes bytes.
func NewScanner(r io.Reader, maxLineBytes int) *Scanner {
	return newScanner(r, maxLineBytes, true)
}

// NewRawScanner returns a Scanner that strips only the trailing '\n', keeping
// any '\r' before it as line content, and caps each returned line at
// maxLineBytes bytes.
func NewRawScanner(r io.Reader, maxLineBytes int) *Scanner {
	return newScanner(r, maxLineBytes, false)
}

func newScanner(r io.Reader, maxLineBytes int, stripCR bool) *Scanner {
	if maxLineBytes < 0 {
		maxLineBytes = 0
	}
	delimAllowance := 1
	if stripCR {
		delimAllowance = 2
	}
	bufSize := defaultChunkBytes
	if maxLineBytes < defaultChunkBytes-delimAllowance {
		bufSize = max(maxLineBytes+delimAllowance, minBufBytes)
	}
	return &Scanner{
		br:       bufio.NewReaderSize(r, bufSize),
		maxBytes: maxLineBytes,
		stripCR:  stripCR,
	}
}

// Scan advances the Scanner to the next line, returning false at EOF or on an
// underlying read error (reported by Err). The slice returned by Bytes is
// valid only until the next call to Scan.
func (s *Scanner) Scan() bool {
	if s.done {
		return false
	}
	s.line = nil
	s.tooLong = false
	s.terminated = false

	piece, err := s.br.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		if err != nil && !errors.Is(err, io.EOF) {
			s.err = err
			s.done = true
			return false
		}
		if errors.Is(err, io.EOF) {
			s.done = true
			if len(piece) == 0 {
				return false
			}
		}
		s.finishLine(piece)
		return true
	}

	limitWithDelim := s.maxBytes + 1
	if s.stripCR {
		limitWithDelim = s.maxBytes + 2
	}
	s.scratch = s.scratch[:0]
	over := false
	if len(piece) > limitWithDelim {
		over = true
	} else {
		s.scratch = append(s.scratch, piece...)
	}
	for errors.Is(err, bufio.ErrBufferFull) {
		piece, err = s.br.ReadSlice('\n')
		if !over {
			if len(s.scratch)+len(piece) > limitWithDelim {
				over = true
				s.scratch = s.scratch[:0]
			} else {
				s.scratch = append(s.scratch, piece...)
			}
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
		s.done = true
		return false
	}
	if errors.Is(err, io.EOF) {
		s.done = true
	}
	s.terminated = len(piece) > 0 && piece[len(piece)-1] == '\n'
	if over {
		s.tooLong = true
		return true
	}
	s.finishLine(s.scratch)
	return true
}

func (s *Scanner) finishLine(raw []byte) {
	if n := len(raw); n > 0 && raw[n-1] == '\n' {
		s.terminated = true
		raw = raw[:n-1]
	}
	if s.stripCR {
		if n := len(raw); n > 0 && raw[n-1] == '\r' {
			raw = raw[:n-1]
		}
	}
	if len(raw) > s.maxBytes {
		s.tooLong = true
		return
	}
	s.line = raw
}

// Bytes returns the most recent line read by Scan without its trailing
// delimiter, or nil when TooLong reports true. The slice is borrowed and valid
// only until the next Scan call.
func (s *Scanner) Bytes() []byte { return s.line }

// Text returns string(s.Bytes()).
func (s *Scanner) Text() string { return string(s.line) }

// TooLong reports whether the most recent line exceeded maxLineBytes and was
// drained and discarded.
func (s *Scanner) TooLong() bool { return s.tooLong }

// Terminated reports whether the most recent line ended with '\n' (false only
// for a final line at EOF that lacked a trailing newline).
func (s *Scanner) Terminated() bool { return s.terminated }

// Err returns the first non-EOF read error encountered by Scan.
func (s *Scanner) Err() error { return s.err }

// WalkRaw reads r once without stripping '\r', passing each non-empty line of
// at most maxLineBytes (before '\n') to onLine as a borrowed slice without
// '\n', and streaming any line over maxLineBytes to onOversize in fixed-size
// chunks (never assembled past maxLineBytes), with end=true on its final chunk
// (from which '\n' is stripped). It returns the total raw bytes read from r.
func WalkRaw(
	r io.Reader,
	maxLineBytes int,
	onLine func(line []byte) error,
	onOversize func(chunk []byte, end bool) error,
) (int64, error) {
	if maxLineBytes < 0 {
		maxLineBytes = 0
	}
	bufSize := defaultChunkBytes
	if maxLineBytes < defaultChunkBytes {
		bufSize = max(maxLineBytes+1, minBufBytes)
	}
	br := bufio.NewReaderSize(r, bufSize)
	var n int64
	var pending []byte
	for {
		b, err := br.ReadSlice('\n')
		n += int64(len(b))
		if !errors.Is(err, bufio.ErrBufferFull) {
			if err != nil && !errors.Is(err, io.EOF) {
				return n, err
			}
			trimmed := bytes.TrimSuffix(b, []byte("\n"))
			if len(pending) == 0 {
				if len(trimmed) > maxLineBytes {
					if lerr := onOversize(trimmed, true); lerr != nil {
						return n, lerr
					}
				} else if len(trimmed) > 0 {
					if lerr := onLine(trimmed); lerr != nil {
						return n, lerr
					}
				}
			} else {
				if len(pending)+len(trimmed) > maxLineBytes {
					if lerr := onOversize(pending, false); lerr != nil {
						return n, lerr
					}
					pending = pending[:0]
					if lerr := onOversize(trimmed, true); lerr != nil {
						return n, lerr
					}
				} else {
					pending = append(pending, trimmed...)
					if len(pending) > 0 {
						if lerr := onLine(pending); lerr != nil {
							return n, lerr
						}
					}
					pending = pending[:0]
				}
			}
			if err != nil {
				return n, nil
			}
			continue
		}

		if len(pending)+len(b) <= maxLineBytes {
			pending = append(pending, b...)
			continue
		}
		if len(pending) > 0 {
			if lerr := onOversize(pending, false); lerr != nil {
				return n, lerr
			}
			pending = pending[:0]
		}
		for errors.Is(err, bufio.ErrBufferFull) {
			if lerr := onOversize(b, false); lerr != nil {
				return n, lerr
			}
			b, err = br.ReadSlice('\n')
			n += int64(len(b))
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return n, err
		}
		if lerr := onOversize(bytes.TrimSuffix(b, []byte("\n")), true); lerr != nil {
			return n, lerr
		}
		if err != nil {
			return n, nil
		}
	}
}
