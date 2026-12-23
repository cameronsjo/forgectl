package env

// Test plan for document.go
//
// Parse / Bytes (Classification: pure parse/render, byte-verbatim round trip)
//   [x] Happy: round-trip verbatim — comments, blanks, order, export,
//       bare/single/double quoting, inline comment on a quoted value
//   [x] Happy: CRLF line endings preserved
//   [x] Happy: a missing trailing newline is preserved
//   [x] Happy: multiline quoted (PEM) value parses to ONE KindPair; Redacted
//       shows no body line; Get returns the full decoded value; Set
//       re-encodes it with real line breaks, which bash reads too
//
// Keys / Get (Classification: pure query)
//   [x] Keys dedupes (first-seen order) and excludes malformed lines
//   [x] Get decodes bare/single/double, last assignment wins, missing key
//       reports ok=false
//
// Set (Classification: pure mutation)
//   [x] In-place Set preserves every other line byte-for-byte
//   [x] Append adds exactly one pair line — no spurious blank line, even
//       when the source had no trailing newline
//   [x] A key appearing more than once is refused, naming every line it
//       appears on — and never echoes the rejected value
//   [x] A hostile key (embedded '\n', embedded '=', or a secret-shaped
//       invalid key) is refused BEFORE any line search or mutation, and the
//       error never echoes any part of the key — defense-in-depth at Set's
//       exported boundary, since encode() would otherwise render key
//       verbatim into the file
//   [x] encode() picks bare vs single- vs double-quote correctly
//   [x] Double-quote escape order is pinned (backslash, then '"', then '$',
//       then newline) — round-trips through a real Parse, not just the
//       encoder in isolation
//
// Redacted (Classification: pure render, value-blind)
//   [x] Constant 4-char mask, no length hint regardless of value length
//   [x] A quoted value's inline trailing comment keeps its position and
//       leading whitespace, but its text is replaced by the fixed mask
//   [x] Every "#" comment line is masked to its leading whitespace plus
//       the fixed "# ****" marker — content-free and length-free — while
//       blanks, export lines, and line count stay aligned with the source
//   [x] A '#' inside a quoted value is value data, masked with the value
//   [x] An unquoted value's trailing "#…" is masked WITH the value (no
//       comment boundary exists for a bare assignment)
//   [x] A malformed line is masked in its ENTIRETY, not just after its
//       first '=' — including a truncated multiline quoted value whose
//       base64 body lines contain '=' padding
//   [x] A missing trailing newline is reproduced
//
// ValidKey (Classification: pure predicate, adversarial input)
//   [x] Accepts ordinary identifiers; rejects shell metacharacters, spaces,
//       backticks, unicode, a leading digit, an embedded '=', and empty
//
// Diff (Classification: pure comparison)
//   [x] Reports missing (in example, not file) and extra (in file, not
//       example) key sets, sorted
//
// Mixed-EOL fidelity (Classification: pure parse/render, byte-verbatim
// round trip — per-line, not whole-document)
//   [x] A mixed CRLF-first file's untouched lines keep their OWN
//       terminator when a different line is Set — CRLF stays CRLF, LF
//       stays LF
//   [x] Same, LF-first
//   [x] Appending a new key to a mixed file gives the new line the
//       DOMINANT terminator; existing lines are unaffected
//   [x] Setting an existing CRLF line and an existing LF line in the same
//       document — each keeps its own terminator
//   [x] A multiline quoted value inside a mixed file round-trips
//       byte-exact untouched, and collapses to one line with the correct
//       boundary terminator when Set
//   [x] No-final-newline regression on a mixed file
//   [x] A CR-only ("classic Mac") file is a documented non-goal: it
//       round-trips byte-verbatim untouched (parsed as ONE physical line,
//       since split is on '\n' only) and collapses on Set
//   [x] An exact CRLF/LF tie in dominantEOL favors LF (the documented
//       winner) on append, without disturbing either existing line's own
//       terminator
//   [x] Appending after a no-final-newline last line reproduces the
//       correct dominant terminator for both the formerly-last line (whose
//       own recorded terminator was empty) and the new line, in both
//       CRLF-dominant and LF-dominant flavors

import (
	"bytes"
	"strings"
	"testing"
)

func TestDocument_RoundTrip_Verbatim(t *testing.T) {
	src := "# a comment\n" +
		"FOO=bar\n" +
		"\n" +
		"export BAZ=\"qux\"   # trailing comment\n" +
		"QUX='single quoted'\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() = %q, want %q", got, src)
	}

	if v, ok := doc.Get("FOO"); !ok || v != "bar" {
		t.Errorf("Get(FOO) = %q, %v, want bar, true", v, ok)
	}
	if v, ok := doc.Get("BAZ"); !ok || v != "qux" {
		t.Errorf("Get(BAZ) = %q, %v, want qux, true", v, ok)
	}
	if v, ok := doc.Get("QUX"); !ok || v != "single quoted" {
		t.Errorf("Get(QUX) = %q, %v, want %q, true", v, ok, "single quoted")
	}

	baz := doc.Lines[3]
	if !baz.Export || baz.Quote != '"' || baz.Inline != "   # trailing comment" {
		t.Errorf("BAZ line = %+v, want Export=true Quote='\"' Inline=%q", baz, "   # trailing comment")
	}
}

func TestDocument_RoundTrip_CRLF(t *testing.T) {
	src := "FOO=bar\r\n" + "BAZ=qux\r\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !doc.crlf {
		t.Error("crlf = false, want true")
	}
	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() = %q, want %q", got, src)
	}
}

func TestDocument_RoundTrip_NoTrailingNewline(t *testing.T) {
	src := "FOO=bar\nBAZ=qux"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.finalNL {
		t.Error("finalNL = true, want false")
	}
	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() = %q, want %q", got, src)
	}
}

const pemFixture = "-----BEGIN CERTIFICATE-----\n" +
	"MIIBoXsomeBase64ContentHereThatSpansALineOfItsOwn\n" +
	"-----END CERTIFICATE-----"

func TestDocument_MultilinePEM_OnePair(t *testing.T) {
	src := "KEY_ONE=plain\n" +
		"PEM_CERT=\"" + pemFixture + "\"\n" +
		"KEY_TWO=after\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// One KindPair for the whole multiline value — not one Line per source
	// line inside the quotes.
	var pairs int
	var pemLine Line
	for _, l := range doc.Lines {
		if l.Kind == KindPair {
			pairs++
			if l.Key == "PEM_CERT" {
				pemLine = l
			}
		}
	}
	if pairs != 3 {
		t.Fatalf("KindPair count = %d, want 3", pairs)
	}
	if len(pemLine.Raw) != 3 {
		t.Errorf("PEM_CERT.Raw has %d physical lines, want 3", len(pemLine.Raw))
	}
	if pemLine.Value != pemFixture {
		t.Errorf("PEM_CERT.Value = %q, want %q", pemLine.Value, pemFixture)
	}

	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() = %q, want %q", got, src)
	}

	v, ok := doc.Get("PEM_CERT")
	if !ok || v != pemFixture {
		t.Errorf("Get(PEM_CERT) = %q, %v, want full fixture, true", v, ok)
	}
}

func TestDocument_MultilinePEM_RedactedShowsNoBodyLine(t *testing.T) {
	src := "PEM_CERT=\"" + pemFixture + "\"\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	want := "PEM_CERT=****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, "MIIBoXsomeBase64ContentHereThatSpansALineOfItsOwn", "", redacted)
	assertNoSecretInOutput(t, "BEGIN CERTIFICATE", "", redacted)
}

func TestDocument_MultilinePEM_SetKeepsItReadableByBash(t *testing.T) {
	src := "PEM_CERT=\"" + pemFixture + "\"\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("PEM_CERT", pemFixture); err != nil {
		t.Fatalf("Set: %v", err)
	}

	out := doc.Bytes()
	// Real line breaks, not the "\n" escape bash reads as two characters
	// (forgectl#1694).
	if want := "PEM_CERT='" + pemFixture + "'\n"; string(out) != want {
		t.Errorf("Bytes() = %q, want %q", out, want)
	}

	reparsed, err := Parse(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("re-Parse: %v", err)
	}
	if v, ok := reparsed.Get("PEM_CERT"); !ok || v != pemFixture {
		t.Errorf("round trip Get(PEM_CERT) = %q, %v, want full fixture, true", v, ok)
	}
}

func TestDocument_AmbiguousQuotedTrailer_MalformedNoLeak(t *testing.T) {
	// The verbatim-leak case from the review: an inline-JSON value whose
	// body itself contains unescaped double quotes. findClosingQuote closes
	// on the FIRST bare '"' — right after "{" — leaving everything after it
	// (real JSON body, including a live-looking secret) as a non-comment
	// trailer.
	const sentinel = "sk_live_S3NTINEL"
	src := `GCP_CREDS="{"type":"service_account","private_key":"` + sentinel + `"}"` + "\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindMalformed {
		t.Fatalf("Lines = %+v, want a single KindMalformed line", doc.Lines)
	}

	redacted := string(doc.Redacted())
	if want := "****\n"; redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	for _, leak := range []string{sentinel, "type", "service_account", "private_key"} {
		assertNoSecretInOutput(t, leak, "", redacted)
	}
}

func TestDocument_AmbiguousSingleQuoteApostrophe_MalformedNoLeak(t *testing.T) {
	// A single-quoted value containing an apostrophe: bash does no escape
	// handling inside single quotes (correctly, per decodeQuotedBody), so
	// the apostrophe closes the quote early and everything after it is an
	// ambiguous, non-comment trailer.
	const secretTail = "word-battery-S3NTINEL"
	src := "DB_PASSWORD='p@ss'" + secretTail + "'\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindMalformed {
		t.Fatalf("Lines = %+v, want a single KindMalformed line", doc.Lines)
	}

	redacted := string(doc.Redacted())
	if want := "****\n"; redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, secretTail, "", redacted)
}

func TestDocument_HashGluedToClose_MalformedNoLeak(t *testing.T) {
	// The residual across two review passes: a '#' glued directly to the
	// closing quote is bash CONCATENATION (`KEY="v"#x` is the single word
	// v#x), not a comment — the trailer is value data and must never reach
	// redact's output. The discriminator is whitespace BEFORE the '#', not
	// anything about quote chars: every case here carries a secret glued
	// after a '#' with no preceding space, and most have no further copy of
	// the value's own quote (the exact shape that slipped past the earlier
	// same-quote-char fix — drop the stray closing quote and the leak
	// returned).
	cases := []struct {
		name, src, sentinel string
	}{
		{"double_no_trailing_quote", "TOKEN=\"abc\"#frag-sk_live_GLUE_A\n", "sk_live_GLUE_A"},
		{"url_fragment_no_quote", "URL=\"https://h/p\"#s-S3NTINEL_GLUE_B\n", "S3NTINEL_GLUE_B"},
		{"plain_glued", "KEY=\"v\"#sk_live_GLUE_C\n", "sk_live_GLUE_C"},
		{"single_quote_glued", "DB='pw'#glued-sk_live_GLUE_D\n", "sk_live_GLUE_D"},
		{"space_after_hash_only", "X=\"v\"# sk_live_GLUE_E\n", "sk_live_GLUE_E"},
		{"json_internal_quote", `KEY="{"#note":"sk_live_GLUE_F"}"` + "\n", "sk_live_GLUE_F"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(strings.NewReader(tc.src))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindMalformed {
				t.Fatalf("Lines = %+v, want a single KindMalformed line", doc.Lines)
			}
			redacted := string(doc.Redacted())
			if want := "****\n"; redacted != want {
				t.Errorf("Redacted() = %q, want %q", redacted, want)
			}
			assertNoSecretInOutput(t, tc.sentinel, "", redacted)
			// Correctness half: Get must not hand back a truncated prefix.
			for _, k := range []string{"TOKEN", "URL", "KEY", "DB", "X"} {
				if v, ok := doc.Get(k); ok {
					t.Errorf("Get(%s) returned %q for an ambiguous line; want not-found", k, v)
				}
			}
		})
	}
}

func TestDocument_WhitespaceLedComment_Preserved(t *testing.T) {
	// The precision boundary: a genuine comment is separated from the close
	// by whitespace and may contain any quote char in its text. These must
	// stay KindPair and round-trip byte-for-byte, or the fix has over-masked
	// legitimate input. Trailing whitespace with no comment is benign too.
	cases := []string{
		`API="v" # it's fine` + "\n",    // apostrophe in the comment
		"NOTE='v' # say \"hi\" there\n", // double-quote in the comment
		"PLAIN=\"v\"   # spaced\n",      // several spaces before #
		"TAIL=\"v\"   \n",               // trailing whitespace, no comment
	}
	for _, src := range cases {
		doc, err := Parse(strings.NewReader(src))
		if err != nil {
			t.Fatalf("Parse(%q): %v", src, err)
		}
		if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindPair {
			t.Fatalf("Parse(%q): Lines = %+v, want a single KindPair", src, doc.Lines)
		}
		if got := string(doc.Bytes()); got != src {
			t.Errorf("Bytes() = %q, want byte-identical round-trip %q", got, src)
		}
	}
}

func TestDocument_QuotedRealTrailingComment_StillRoundTripsAndRedacts(t *testing.T) {
	// The non-ambiguous case must be unaffected: a genuine trailing comment
	// after a quoted value (first non-space byte of the trailer is '#')
	// still parses as KindPair, round-trips byte-for-byte, and redact keeps
	// the comment's position while masking both the value and its text.
	const sentinel = "s3ntinel-VALUE-77x"
	src := "export BAZ=\"" + sentinel + "\"   # trailing comment\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindPair {
		t.Fatalf("Lines = %+v, want a single KindPair line", doc.Lines)
	}
	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() = %q, want %q", got, src)
	}

	redacted := string(doc.Redacted())
	want := "export BAZ=****   # ****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
}

func TestDocument_Keys_DedupAndExcludesMalformed(t *testing.T) {
	src := "FOO=1\n" +
		"BAR=2\n" +
		"FOO=3\n" +
		"1BAD=x\n" +
		"=alsobad\n" +
		"BAR=4\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	got := doc.Keys()
	want := []string{"FOO", "BAR"}
	if len(got) != len(want) {
		t.Fatalf("Keys() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Keys()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestDocument_Get_DecodesAndLastWins(t *testing.T) {
	src := "A=bare\n" +
		"B='single'\n" +
		"C=\"double\"\n" +
		"D=1\n" +
		"D=2\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := map[string]string{"A": "bare", "B": "single", "C": "double", "D": "2"}
	for k, want := range cases {
		if v, ok := doc.Get(k); !ok || v != want {
			t.Errorf("Get(%q) = %q, %v, want %q, true", k, v, ok, want)
		}
	}
	if _, ok := doc.Get("MISSING"); ok {
		t.Error("Get(MISSING) ok = true, want false")
	}
}

func TestDocument_Set_InPlacePreservesRest(t *testing.T) {
	src := "# header\n" +
		"FOO=1\n" +
		"BAR=old\n" +
		"BAZ=3\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("BAR", "new"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "# header\n" +
		"FOO=1\n" +
		"BAR=new\n" +
		"BAZ=3\n"
	if got := string(doc.Bytes()); got != want {
		t.Errorf("Bytes() = %q, want %q", got, want)
	}
}

func TestDocument_Set_AppendNoSpuriousBlank_WithTrailingNewline(t *testing.T) {
	src := "FOO=1\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("BAR", "2"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "FOO=1\nBAR=2\n"
	if got := string(doc.Bytes()); got != want {
		t.Errorf("Bytes() = %q, want %q", got, want)
	}
}

func TestDocument_Set_AppendNoSpuriousBlank_NoTrailingNewline(t *testing.T) {
	src := "FOO=1"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("BAR", "2"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "FOO=1\nBAR=2\n"
	if got := string(doc.Bytes()); got != want {
		t.Errorf("Bytes() = %q, want %q", got, want)
	}
}

func TestDocument_Set_DuplicateKeyRefusedNamingLines(t *testing.T) {
	src := "# header\n" +
		"FOO=1\n" +
		"BAR=2\n" +
		"FOO=3\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	const sentinel = "s3ntinel-VALUE-77x"
	err = doc.Set("FOO", sentinel)
	if err == nil {
		t.Fatal("Set(FOO) on a duplicated key returned nil error, want a refusal")
	}
	msg := err.Error()
	for _, want := range []string{`"FOO"`, "2", "4"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
	assertNoSecretInOutput(t, sentinel, "", msg)

	// Refused — the document must be untouched.
	if got := string(doc.Bytes()); got != src {
		t.Errorf("Bytes() after refused Set = %q, want unchanged %q", got, src)
	}
}

func TestDocument_Set_HostileKey_RefusedNoLineMutation(t *testing.T) {
	cases := map[string]string{
		"embedded newline": "FOO\nBAR",
		"embedded equals":  "FOO=BAR",
		// A plausible real secret pasted into the key slot — valid ValidKey
		// shape is NOT required here (this key contains no '\n'/'=' of its
		// own, but IS the class of hostile-shaped argument Set must never
		// echo regardless of which ValidKey rule it trips, or none at all).
		"secret-shaped": "SEKRIT_valuelikelooking_ab12cd34\ninjected=line",
	}
	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			src := "# header\nFOO=1\n"
			doc, err := Parse(strings.NewReader(src))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}

			err = doc.Set(key, "value")
			if err == nil {
				t.Fatalf("Set(%q) returned nil error, want a refusal", key)
			}
			if strings.Contains(err.Error(), key) {
				t.Errorf("error %q echoes the rejected key", err.Error())
			}
			// Every line of key's own content must also be absent — an
			// embedded-newline key could otherwise leak piecewise even if
			// the whole string never matches.
			for _, line := range strings.Split(key, "\n") {
				if line == "" {
					continue
				}
				if strings.Contains(err.Error(), line) {
					t.Errorf("error %q echoes a line of the rejected key: %q", err.Error(), line)
				}
			}

			// Refused before any line search or mutation — the document
			// must be byte-for-byte untouched.
			if got := string(doc.Bytes()); got != src {
				t.Errorf("Bytes() after refused Set = %q, want unchanged %q", got, src)
			}
		})
	}
}

func TestEncodeValue_BareSingleDouble(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"bare", "simple-value_1.2:3+4@5%6", "K=simple-value_1.2:3+4@5%6"},
		{"single (space, no apostrophe)", "has space", "K='has space'"},
		{"double (contains apostrophe)", "can't", `K="can't"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := encode(false, "K", c.value, "", false); got != c.want {
				t.Errorf("encode() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestEncodeValue_BackslashQuoteDollarNewlineOrder(t *testing.T) {
	// Forces the double-quote path (apostrophe present) while also
	// exercising every escaped character the pinned order covers. A CRLF
	// file, where a newline is still written as an escape.
	value := "it's \"ok\" C:\\path\nnext $VAR"

	got := encode(false, "K", value, "", true)

	// Independently mirror the pinned order — backslash, then '"', then
	// '$', then newline — rather than hand-transcribing an escaped string
	// literal (error-prone and would just duplicate the implementation).
	want := value
	want = strings.ReplaceAll(want, `\`, `\\`)
	want = strings.ReplaceAll(want, `"`, `\"`)
	want = strings.ReplaceAll(want, `$`, `\$`)
	want = strings.ReplaceAll(want, "\n", `\n`)
	want = `K="` + want + `"`

	if got != want {
		t.Errorf("encode() = %q, want %q", got, want)
	}

	// The real proof the order is correct: it round-trips through an
	// actual Parse, not just self-consistent string math.
	doc := &Document{}
	if err := doc.Set("K", value); err != nil {
		t.Fatalf("Set: %v", err)
	}
	reparsed, err := Parse(bytes.NewReader(doc.Bytes()))
	if err != nil {
		t.Fatalf("re-Parse: %v", err)
	}
	if gotValue, ok := reparsed.Get("K"); !ok || gotValue != value {
		t.Errorf("round trip Get(K) = %q, %v, want %q, true", gotValue, ok, value)
	}
}

func TestDocument_Redacted_ConstantMaskNoLengthHint(t *testing.T) {
	const sentinel = "s3ntinel-VALUE-77x-and-then-a-lot-more-characters-after-it-too"
	doc := &Document{}
	if err := doc.Set("KEY", sentinel); err != nil {
		t.Fatalf("Set: %v", err)
	}

	redacted := string(doc.Redacted())
	want := "KEY=****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
}

func TestDocument_Redacted_QuotedInlineCommentMasked(t *testing.T) {
	const sentinel = "s3ntinel-VALUE-77x"
	src := "export BAZ=\"" + sentinel + "\"   # trailing comment\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	want := "export BAZ=****   # ****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
}

func TestDocument_Redacted_QuotedInlineCommentSecretMasked(t *testing.T) {
	// The leak the inline-comment mask closes: a quoted value followed by a
	// note that carries a secret. Before the fix redactPair emitted the
	// trailer verbatim.
	const sentinel = "sk_live_INLINE_S3NTINEL"
	src := "API_KEY=\"new\" # old: " + sentinel + "\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	if want := "API_KEY=**** # ****\n"; redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
}

func TestDocument_Redacted_CommentLinesMasked(t *testing.T) {
	// Full-line comments are where a dotenv file keeps a commented-out old
	// key or a "# prod token: …" note. Each must keep its leading
	// whitespace and '#', so the output lines up with the source, and lose
	// everything else to a fixed marker — no text, no length.
	const (
		s1 = "sk_live_COMMENT_S3NTINEL_1"
		s2 = "sk_live_COMMENT_S3NTINEL_2"
		s3 = "sk_live_COMMENT_S3NTINEL_3"
		s4 = "sk_live_COMMENT_S3NTINEL_4"
	)
	src := "# prod token: " + s1 + "\n" +
		"#" + s2 + "\n" +
		"   # indented " + s3 + "\n" +
		"\t#\t" + s4 + "\r\n" +
		"#\n" +
		"FOO=bar\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	want := "# ****\n" +
		"# ****\n" +
		"   # ****\n" +
		"\t# ****\r\n" +
		"# ****\n" +
		"FOO=****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	for _, leak := range []string{s1, s2, s3, s4, "prod token", "indented"} {
		assertNoSecretInOutput(t, leak, "", redacted)
	}
}

func TestDocument_Redacted_ShapesAroundComments(t *testing.T) {
	// The neighbours of the comment mask, each pinned so the mask neither
	// under- nor over-reaches: export keeps its keyword, a blank line stays
	// blank, a bare value's "# …" is value text masked with it, a '#'
	// inside a quoted value is value data (not a comment), and a quoted
	// value's whitespace-only trailer has no comment to mask.
	cases := []struct {
		name, src, want, leak string
	}{
		{"export_pair", "export TOKEN=sk_live_EXP\n", "export TOKEN=****\n", "sk_live_EXP"},
		{"export_quoted_inline", "export TOKEN='sk_live_EXQ' # note sk_live_EXN\n", "export TOKEN=**** # ****\n", "sk_live_EX"},
		{"blank_lines", "\n   \n\t\n", "\n   \n\t\n", ""},
		{"bare_trailer", "KEY=v # sk_live_BARE\n", "KEY=****\n", "sk_live_BARE"},
		{"hash_in_double_quotes", "KEY=\"a # sk_live_DQ\"\n", "KEY=****\n", "sk_live_DQ"},
		{"hash_in_single_quotes", "KEY='a # sk_live_SQ'\n", "KEY=****\n", "sk_live_SQ"},
		{"quoted_ws_only_trailer", "KEY=\"v\"   \n", "KEY=****   \n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(strings.NewReader(tc.src))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			redacted := string(doc.Redacted())
			if redacted != tc.want {
				t.Errorf("Redacted() = %q, want %q", redacted, tc.want)
			}
			if tc.leak != "" {
				assertNoSecretInOutput(t, tc.leak, "", redacted)
			}
		})
	}
}

func TestDocument_Redacted_LineAlignedWithSource(t *testing.T) {
	// redact's output is read side by side with the source, so every
	// single-line entry — comments included — must keep its line.
	src := "# header\n" +
		"\n" +
		"export A=1\n" +
		"  # note\n" +
		"B=\"2\" # tail\n" +
		"not an assignment\n" +
		"C=3\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	srcLines := strings.Split(src, "\n")
	outLines := strings.Split(string(doc.Redacted()), "\n")
	if len(outLines) != len(srcLines) {
		t.Fatalf("Redacted() has %d lines, source has %d", len(outLines), len(srcLines))
	}
	for i, want := range []string{"# ****", "", "export A=****", "  # ****", "B=**** # ****", "****", "C=****"} {
		if outLines[i] != want {
			t.Errorf("line %d = %q, want %q", i+1, outLines[i], want)
		}
	}
}

func TestDocument_Redacted_UnquotedTrailerMasked(t *testing.T) {
	const sentinel = "s3ntinel-VALUE-77x"
	src := "KEY=" + sentinel + " # not-a-comment-boundary\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	want := "KEY=****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
	assertNoSecretInOutput(t, "not-a-comment-boundary", "", redacted)
}

func TestDocument_Redacted_MalformedMasked(t *testing.T) {
	const sentinel = "s3ntinel-VALUE-77x"
	src := "1BAD=" + sentinel + "\n" +
		"not an assignment at all\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := string(doc.Redacted())
	// Whole-line masking (security hardening): the malformed key "1BAD" is
	// no longer preserved before the '=' either — there's nothing about a
	// line this package couldn't parse as an assignment that's safe to
	// treat as "the key portion".
	want := "****\n" +
		"****\n"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	assertNoSecretInOutput(t, sentinel, "", redacted)
	assertNoSecretInOutput(t, "1BAD", "", redacted)
}

// A line of only non-space/tab whitespace (VT, FF, NBSP, NEL) is not blank
// to Parse, so it lands as KindMalformed. redactMalformed must mask it rather
// than echo it: redact's output carries no source byte other than a space or
// a tab.
func TestDocument_Redacted_ExoticWhitespaceLineMasked(t *testing.T) {
	for _, ws := range []string{"\v", "\f", "\u00a0", " \u0085\t"} {
		doc, err := Parse(strings.NewReader("A=1\n" + ws + "\nB=2\n"))
		if err != nil {
			t.Fatalf("Parse(%q): %v", ws, err)
		}
		if got, want := string(doc.Redacted()), "A=****\n****\nB=****\n"; got != want {
			t.Errorf("Redacted() with a %q line = %q, want %q", ws, got, want)
		}
	}
}

func TestRedacted_TruncatedPEM_MasksAllBodyLines(t *testing.T) {
	// An unterminated double-quoted multiline value: the opening line's
	// quote never closes before EOF. Both body lines below are PURE
	// [A-Za-z0-9_] — deliberately valid-key-shaped and ValidKey-passing —
	// the exact case a prior fixture dodged by hand-tuning a '/' into one
	// body line so it would fail ValidKey and reparse as its own malformed
	// line anyway. This fixture proves the real fix: parseLine now consumes
	// the ENTIRE unterminated region (opening line through EOF) as ONE
	// KindMalformed Line, so a body line's shape is irrelevant — it's never
	// independently reparsed at all, let alone into a KindPair whose Key
	// redactPair would print. The header label is deliberately non-standard
	// ("TESTHDR" rather than "PRIVATE KEY") so this fixture doesn't itself
	// read as a live PEM to secret-scanning tooling — the parser's handling
	// is identical either way, since it never inspects the label text.
	const (
		header = `KEY="-----BEGIN TESTHDR-----`
		body1  = "TUlJRXZRSUJBREFOQmdrcWhraUc5dzBCQVFFRkFBU0NCS2N3Z2dTakFnRUFBb0lC"
		body2  = "QVFDN1ZKVFV0OVVzOGNLQmM1ZolWldsNUxYUm9hWE10YVhNdGJtOTBMV0V0Y21WMFlXNXU"
	)
	src := header + "\n" + body1 + "\n" + body2

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// The whole unterminated region collapses into ONE Line, not one per
	// physical source line.
	if len(doc.Lines) != 1 || doc.Lines[0].Kind != KindMalformed {
		t.Fatalf("Lines = %+v, want a single KindMalformed line spanning all 3 physical lines", doc.Lines)
	}
	if len(doc.Lines[0].Raw) != 3 {
		t.Errorf("Raw has %d physical lines, want 3 (opening line through EOF)", len(doc.Lines[0].Raw))
	}

	redacted := string(doc.Redacted())
	want := "****"
	if redacted != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
	for _, leak := range []string{"TESTHDR", "KEY=", body1, body2} {
		assertNoSecretInOutput(t, leak, "", redacted)
	}

	if keys := doc.Keys(); len(keys) != 0 {
		t.Errorf("Keys() = %v, want none — an unterminated region must never surface as a key", keys)
	}
}

func TestDocument_Redacted_NoTrailingNewlineReproduced(t *testing.T) {
	src := "FOO=bar\nBAZ=qux"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	redacted := doc.Redacted()
	if len(redacted) == 0 || redacted[len(redacted)-1] == '\n' {
		t.Errorf("Redacted() = %q, want no trailing newline", redacted)
	}
	want := "FOO=****\nBAZ=****"
	if string(redacted) != want {
		t.Errorf("Redacted() = %q, want %q", redacted, want)
	}
}

func TestValidKey_Adversarial(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"FOO", true},
		{"_FOO", true},
		{"FOO_1", true},
		{"FOO;rm -rf /", false},
		{"FOO BAR", false},
		{"FOO$BAR", false},
		{"FOO`BAR", false},
		{"FÖO", false},
		{"1FOO", false},
		{"FOO=BAR", false},
		{"", false},
	}
	for _, c := range cases {
		if got := ValidKey(c.key); got != c.want {
			t.Errorf("ValidKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}

func TestDiff_MissingAndExtra(t *testing.T) {
	file, err := Parse(strings.NewReader("A=1\nB=2\nC=3\n"))
	if err != nil {
		t.Fatalf("Parse(file): %v", err)
	}
	example, err := Parse(strings.NewReader("B=\nC=\nD=\n"))
	if err != nil {
		t.Fatalf("Parse(example): %v", err)
	}

	missing, extra := Diff(file, example)
	if len(missing) != 1 || missing[0] != "D" {
		t.Errorf("missing = %v, want [D]", missing)
	}
	if len(extra) != 1 || extra[0] != "A" {
		t.Errorf("extra = %v, want [A]", extra)
	}
}

func TestDocument_Set_MixedEOL_CRLFFirst_PreservesUntouchedLine(t *testing.T) {
	// A precedes B; A is CRLF, B is LF. Setting A must not rewrite B's
	// terminator to match A's (the bug: detectEOL keyed on the FIRST
	// terminator, and Bytes joined every line with that one style).
	src := "A=1\r\nB=2\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("A", "x"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "A=x\r\nB=2\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_Set_MixedEOL_LFFirst_PreservesUntouchedLine(t *testing.T) {
	// Inverse of the above: A is LF, B is CRLF. Setting A must leave B's
	// CRLF terminator alone.
	src := "A=1\nB=2\r\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("A", "x"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "A=x\nB=2\r\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_DominantEOL_ExactTieFavorsLF(t *testing.T) {
	// Exactly one CRLF-terminated line and one LF-terminated line — an
	// exact tie. dominantEOL documents LF as the tie-break winner, so an
	// appended new key gets LF, and both existing lines must keep their OWN
	// terminators regardless of the tie result.
	src := "A=1\r\nB=2\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.crlf {
		t.Error("crlf = true, want false (exact tie favors LF)")
	}

	if err := doc.Set("C", "3"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "A=1\r\nB=2\nC=3\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_Set_AppendAfterNoFinalNewlineLine_DominantFlavors(t *testing.T) {
	// A mixed file whose LAST line has no trailing newline at all — that
	// line's own recorded terminator is "". Setting a NEW key appends a
	// line after it, so the formerly-last line is no longer last: its
	// empty term must fall back to the file's DOMINANT terminator (see
	// Bytes), and the appended line gets that same dominant default.
	// finalNL flips true (an appended pair line always ends in a newline)
	// regardless of dominance flavor.
	cases := []struct {
		name, src, want string
	}{
		{
			name: "CRLF_dominant",
			src:  "A=1\r\nB=2\r\nC=3", // two CRLF, zero LF terminators
			want: "A=1\r\nB=2\r\nC=3\r\nD=4\r\n",
		},
		{
			name: "LF_dominant",
			src:  "A=1\nB=2\nC=3", // two LF, zero CRLF terminators
			want: "A=1\nB=2\nC=3\nD=4\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(strings.NewReader(tc.src))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if doc.finalNL {
				t.Fatal("finalNL = true, want false before Set (source has no trailing newline)")
			}

			if err := doc.Set("D", "4"); err != nil {
				t.Fatalf("Set: %v", err)
			}
			if !doc.finalNL {
				t.Error("finalNL = false after append, want true")
			}

			got := doc.Bytes()
			if !bytes.Equal(got, []byte(tc.want)) {
				t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(tc.want), tc.want)
			}
		})
	}
}

func TestDocument_Set_MixedEOL_AppendGetsDominantTerminator(t *testing.T) {
	// Two CRLF lines, one LF line — CRLF is the dominant style. A new key
	// appended to this mixed file should get CRLF; the three existing lines
	// must keep their own terminators unchanged.
	src := "A=1\r\nB=2\nC=3\r\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("D", "4"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	want := "A=1\r\nB=2\nC=3\r\nD=4\r\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_Set_MixedEOL_BothLinesEditedKeepOwnTerminator(t *testing.T) {
	// Set an existing CRLF line AND an existing LF line in the same
	// document — each dirty re-render must reproduce its OWN original
	// boundary terminator, not the other's.
	src := "A=1\r\nB=2\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := doc.Set("A", "x"); err != nil {
		t.Fatalf("Set(A): %v", err)
	}
	if err := doc.Set("B", "y"); err != nil {
		t.Fatalf("Set(B): %v", err)
	}

	want := "A=x\r\nB=y\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_MixedEOL_MultilineQuoted_RoundTripAndSetCollapse(t *testing.T) {
	// A multiline quoted value living inside a mixed-EOL file: untouched it
	// must round-trip byte-exact (including its own internal terminators),
	// and a Set must collapse it to one line ending in ITS boundary
	// terminator (CRLF here), leaving the LF sibling line untouched.
	src := "PRE=1\r\n" +
		"PEM=\"" + pemFixture + "\"\r\n" +
		"POST=2\n"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := doc.Bytes(); !bytes.Equal(got, []byte(src)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(src), src)
	}

	if err := doc.Set("PEM", pemFixture); err != nil {
		t.Fatalf("Set: %v", err)
	}
	want := "PRE=1\r\n" +
		"PEM=\"" + strings.ReplaceAll(pemFixture, "\n", `\n`) + "\"\r\n" +
		"POST=2\n"
	got := doc.Bytes()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() after Set = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_MixedEOL_NoFinalNewlineRegression(t *testing.T) {
	// A mixed file whose last line has no trailing newline at all — the
	// finalNL gate must still hold once per-line terminator tracking is
	// added.
	src := "A=1\r\nB=2"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.finalNL {
		t.Error("finalNL = true, want false")
	}
	if got := doc.Bytes(); !bytes.Equal(got, []byte(src)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q)", got, got, []byte(src), src)
	}

	if err := doc.Set("A", "x"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	want := "A=x\r\nB=2"
	if got := doc.Bytes(); !bytes.Equal(got, []byte(want)) {
		t.Errorf("Bytes() after Set = %x (%q), want %x (%q)", got, got, []byte(want), want)
	}
}

func TestDocument_CROnly_PathologicalInput_RoundTripsUntouchedThenCollapsesOnSet(t *testing.T) {
	// A bare-CR ("classic Mac", pre-OSX) line-ending file: split is on '\n'
	// only, so a lone '\r' is never treated as a terminator. This is a
	// documented non-goal, not a silent corruption — the whole file parses
	// as ONE physical line (the '\r' bytes are just ordinary content), and
	// it round-trips byte-verbatim as long as it's untouched. A Set still
	// collapses it (re-encoding through this package's own quoting, which
	// has no concept of a bare-CR terminator) — that collapse, not
	// preservation, is the intended behavior here.
	src := "A=1\rB=2\rC=3"

	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Lines) != 1 {
		t.Fatalf("Lines = %+v, want exactly 1 (no '\\n' in the source, so no split at all)", doc.Lines)
	}
	if got := doc.Bytes(); !bytes.Equal(got, []byte(src)) {
		t.Errorf("Bytes() = %x (%q), want %x (%q) — untouched CR-only round trip", got, got, []byte(src), src)
	}

	// The whole line is malformed (no '=' at the very start makes it a
	// KindPair only if 'A' were the sole content — here the value literally
	// contains "\rB=2\rC=3", so Get still resolves key A with that whole
	// tail as its value; this proves parse treated \r as plain content
	// rather than crashing or mis-splitting).
	if v, ok := doc.Get("A"); !ok || v != "1\rB=2\rC=3" {
		t.Errorf("Get(A) = %q, %v, want %q, true (documented: bare CR is not a terminator)", v, ok, "1\rB=2\rC=3")
	}
}

func TestEncodeValue_CarriageReturn_RoundTripsOnOneLine(t *testing.T) {
	cases := []struct {
		name      string
		value     string
		wantQuote string // expected encoding of the value part
	}{
		{"lone CR mid-value", "a\rb", "'a\rb'"},
		{"trailing lone CR", "abc\r", "'abc\r'"},
		{"leading lone CR", "\rabc", "'\rabc'"},
		{"CRLF inside value", "a\r\nb", `"a` + "\r" + `\nb"`},
		{"lone CR plus apostrophe", "it's\r", `"it's` + "\r" + `"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc, err := Parse(strings.NewReader("K=old\n"))
			if err != nil {
				t.Fatal(err)
			}
			if err := doc.Set("K", c.value); err != nil {
				t.Fatal(err)
			}
			out := doc.Bytes()
			if want := "K=" + c.wantQuote + "\n"; string(out) != want {
				t.Fatalf("Bytes() = %q, want %q", out, want)
			}
			re, err := Parse(bytes.NewReader(out))
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := re.Get("K"); !ok || got != c.value {
				t.Errorf("round-trip Get = %q, %v; want %q", got, ok, c.value)
			}
			if !bytes.Equal(re.Bytes(), out) {
				t.Errorf("re-serialise not byte-stable: %q vs %q", re.Bytes(), out)
			}
		})
	}
}

// TestSet_RefusesAfterAnUnterminatedQuote pins #1693: an unterminated quote
// swallows the rest of the file as one malformed region, so an appended pair
// lands inside it. Get, Keys and check never see it, and a key already
// written below the stray quote stays as a second line other loaders read.
// Set refuses, names the line the quote opens on, and never echoes its
// content; the Document is left unchanged.
//
// Mutation: drop the unterminated-region check in Set and it returns nil
// here, appending B inside the region.
func TestSet_RefusesAfterAnUnterminatedQuote(t *testing.T) {
	cases := []struct {
		name, src, key string
		wantLine       string
	}{
		{name: "new key", src: "A=1\nC=\"abc\nB=1\n", key: "B", wantLine: "line 2"},
		{name: "existing key above the quote", src: "A=1\nC=\"abc\n", key: "A", wantLine: "line 2"},
		{name: "quote on the first line", src: "A=\"abc\nB=1\n", key: "B", wantLine: "line 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(strings.NewReader(tc.src))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			err = doc.Set(tc.key, "new")
			if err == nil {
				t.Fatalf("Set succeeded; want a refusal naming the unterminated quote")
			}
			if !strings.Contains(err.Error(), tc.wantLine) {
				t.Errorf("err = %q, want it to name %s", err, tc.wantLine)
			}
			assertNoSecretInOutput(t, "abc", "", err.Error())
			if got := string(doc.Bytes()); got != tc.src {
				t.Errorf("Bytes() = %q after a refused Set, want the source unchanged %q", got, tc.src)
			}
		})
	}
}

func parseString(t *testing.T, src string) *Document {
	t.Helper()
	doc, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return doc
}

// TestDocument_Set_KeepsTheTrailingComment pins forgectl#1695: rotating a
// quoted pair used to delete the comment after it. The new value is always
// quoted when a comment follows, since an unquoted value has no comment
// boundary and would absorb it.
func TestDocument_Set_KeepsTheTrailingComment(t *testing.T) {
	cases := map[string]struct{ src, value, want string }{
		"double":             {`K="old" # rotate quarterly` + "\n", "new", "K='new' # rotate quarterly\n"},
		"single, tabs":       {"K='old'\t\t# note\n", "new", "K='new'\t\t# note\n"},
		"export":             {`export K="old"  # note` + "\n", "new", "export K='new'  # note\n"},
		"value needs double": {`K="old" # note` + "\n", "can't", `K="can't" # note` + "\n"},
		"multi-line old":     {"K=\"l1\nl2\" # note\nB=1\n", "new", "K='new' # note\nB=1\n"},
		"CRLF":               {"K=\"old\" # note\r\n", "new", "K='new' # note\r\n"},
		"no final newline":   {`K="old" # note`, "new", "K='new' # note"},
		"trailing spaces":    {`K="old"  ` + "\n", "new", "K=new\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			doc := parseString(t, c.src)
			if err := doc.Set("K", c.value); err != nil {
				t.Fatal(err)
			}
			if got := string(doc.Bytes()); got != c.want {
				t.Errorf("Bytes() = %q, want %q", got, c.want)
			}
			if got, ok := parseString(t, string(doc.Bytes())).Get("K"); !ok || got != c.value {
				t.Errorf("reads back %q, %v; want %q", got, ok, c.value)
			}
			// A kept comment may hold a secret, so redact masks it whether or
			// not the document has been written and parsed again.
			if got, again := string(doc.Redacted()), string(parseString(t, string(doc.Bytes())).Redacted()); got != again || strings.Contains(got, "note") || strings.Contains(got, "rotate") {
				t.Errorf("Redacted() = %q, after a reparse %q; want the comment masked in both", got, again)
			}
		})
	}
}

// TestEncodeValue_NewlineFollowsTheLineEnding: a line ending in CRLF keeps the
// "\n" escape, because bash misreads it anyway and an editor that normalizes
// line endings would turn a raw line break into CRLF, changing the secret. A
// CRLF elsewhere in the file does not matter, and a backquote never goes into
// double quotes for this, because bash would run it.
func TestEncodeValue_NewlineFollowsTheLineEnding(t *testing.T) {
	cases := map[string]struct{ src, value, want string }{
		"CRLF line":            {"A=1\r\nK=old\r\n", "l1\nl2", "A=1\r\nK=\"l1\\nl2\"\r\n"},
		"appended to CRLF":     {"A=1\r\n", "l1\nl2", "A=1\r\nK=\"l1\\nl2\"\r\n"},
		"LF line, CRLF nearby": {"A=1\nK=old\nC=2\r\n", "l1\nl2", "A=1\nK='l1\nl2'\nC=2\r\n"},
		"CRLF line, backquote": {"K=old\r\n", "l1\n`id`", "K='l1\n`id`'\r\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			doc := parseString(t, c.src)
			if err := doc.Set("K", c.value); err != nil {
				t.Fatal(err)
			}
			if got := string(doc.Bytes()); got != c.want {
				t.Errorf("Bytes() = %q, want %q", got, c.want)
			}
			if got, ok := parseString(t, string(doc.Bytes())).Get("K"); !ok || got != c.value {
				t.Errorf("reads back %q, %v; want %q", got, ok, c.value)
			}
		})
	}
}
