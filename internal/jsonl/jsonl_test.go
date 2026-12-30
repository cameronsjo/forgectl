package jsonl_test

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/jsonl"
)

type gotLine struct {
	text       string
	tooLong    bool
	terminated bool
}

func collect(sc *jsonl.Scanner) ([]gotLine, error) {
	var out []gotLine
	for sc.Scan() {
		out = append(out, gotLine{
			text:       sc.Text(),
			tooLong:    sc.TooLong(),
			terminated: sc.Terminated(),
		})
	}
	return out, sc.Err()
}

func TestScanner_DrainsOversizeLinesAndContinues(t *testing.T) {
	for _, limit := range []int{5, 8192, 128 << 10} {
		in := strings.Join([]string{
			"ok1",
			strings.Repeat("a", limit),
			strings.Repeat("b", limit+1),
			strings.Repeat("c", 3*limit+37),
			"",
			"ok2\r",
		}, "\n") + "\ntail"

		got, err := collect(jsonl.NewScanner(strings.NewReader(in), limit))
		if err != nil {
			t.Fatalf("limit %d: Err() = %v", limit, err)
		}
		want := []gotLine{
			{text: "ok1", terminated: true},
			{text: strings.Repeat("a", limit), terminated: true},
			{tooLong: true, terminated: true},
			{tooLong: true, terminated: true},
			{text: "", terminated: true},
			{text: "ok2", terminated: true},
			{text: "tail", terminated: false},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("limit %d: got %#v, want %#v", limit, got, want)
		}
	}
}

func TestRawScanner_PreservesCRAndExactBoundaries(t *testing.T) {
	const limit = 32
	in := strings.Repeat("a", limit) + "\n" +
		strings.Repeat("b", limit) + "\r\n" +
		strings.Repeat("c", limit-1) + "\r\n" +
		strings.Repeat("d", limit+1)

	got, err := collect(jsonl.NewRawScanner(strings.NewReader(in), limit))
	if err != nil {
		t.Fatalf("Err() = %v", err)
	}
	want := []gotLine{
		{text: strings.Repeat("a", limit), terminated: true},
		{tooLong: true, terminated: true}, // limit + '\r' exceeds raw bound
		{text: strings.Repeat("c", limit-1) + "\r", terminated: true},
		{tooLong: true, terminated: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestScanner_SplitCRLFAcrossChunks(t *testing.T) {
	const chunk = 64 << 10
	// Place '\r' at the final byte of chunk 1 and '\n' as the first byte of chunk 2.
	body := strings.Repeat("x", chunk-1)
	in := body + "\r\nafter\n"
	got, err := collect(jsonl.NewScanner(strings.NewReader(in), chunk))
	if err != nil {
		t.Fatalf("Err() = %v", err)
	}
	want := []gotLine{
		{text: body, terminated: true},
		{text: "after", terminated: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got lens (%d, %q), want (%d, \"after\")", len(got[0].text), got[1].text, len(body))
	}
}

type failingReader struct {
	prefix []byte
	err    error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if len(f.prefix) > 0 {
		n := copy(p, f.prefix)
		f.prefix = f.prefix[n:]
		return n, nil
	}
	return 0, f.err
}

func TestScanner_PropagatesReadError(t *testing.T) {
	boom := errors.New("disk read failed")
	r := &failingReader{
		prefix: []byte("first\n" + strings.Repeat("z", 200<<10)),
		err:    boom,
	}
	got, err := collect(jsonl.NewScanner(r, 1024))
	if !errors.Is(err, boom) {
		t.Fatalf("Err() = %v, want %v", err, boom)
	}
	if len(got) != 1 || got[0].text != "first" {
		t.Fatalf("got %#v before error, want [first]", got)
	}
}

func TestWalkRaw_StreamsOversizeAndInBoundLines(t *testing.T) {
	for _, limit := range []int{7, 8191, 100 << 10} {
		var rebuilt bytes.Buffer
		var normalCount, oversizeEnds int
		in := "one\n" +
			"\n" +
			strings.Repeat("p", limit) + "\n" +
			strings.Repeat("q", limit+1) + "\n" +
			strings.Repeat("r", 2*limit+19) + "\r\n" +
			"last"

		n, err := jsonl.WalkRaw(strings.NewReader(in), limit, func(line []byte) error {
			normalCount++
			rebuilt.Write(line)
			rebuilt.WriteByte('\n')
			return nil
		}, func(chunk []byte, end bool) error {
			rebuilt.Write(chunk)
			if end {
				oversizeEnds++
				rebuilt.WriteByte('\n')
			}
			return nil
		})
		if err != nil {
			t.Fatalf("limit %d: WalkRaw err = %v", limit, err)
		}
		if n != int64(len(in)) {
			t.Fatalf("limit %d: bytes read = %d, want %d", limit, n, len(in))
		}
		if normalCount != 3 || oversizeEnds != 2 {
			t.Fatalf("limit %d: normal=%d oversize=%d, want 3 and 2", limit, normalCount, oversizeEnds)
		}
		want := "one\n" +
			strings.Repeat("p", limit) + "\n" +
			strings.Repeat("q", limit+1) + "\n" +
			strings.Repeat("r", 2*limit+19) + "\r\n" +
			"last\n"
		if rebuilt.String() != want {
			t.Fatalf("limit %d: rebuilt len=%d != want len=%d", limit, rebuilt.Len(), len(want))
		}
	}
}
