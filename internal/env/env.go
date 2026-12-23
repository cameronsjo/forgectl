// env.go is the domain's clipboard-touching entry point: CopyValue (the
// `get` pipeline) and SetFromClipboard (the `set --clipboard` pipeline),
// plus SetValue (the plain stdin/prompt `set` pipeline SetFromClipboard
// shares once it has its own value in hand). This is where the plan's
// structural guarantee lives: a value read out of a Document or off the
// clipboard is handed straight to *clip.Client or writeAtomic and never
// returned to a caller as a string — the CLI layer (a later commit) never
// holds a value it could print.
package env

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/cameronsjo/forgectl/internal/clip"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// validKeyPattern documents ValidKey's regex for error messages — kept as
// its own literal (rather than exported off document.go) so this package's
// only cross-file coupling for it is the ValidKey predicate itself.
const validKeyPattern = "[A-Za-z_][A-Za-z0-9_]*"

// errInvalidKey is the shared "invalid key" refusal every value-bearing
// command uses verbatim: it names the RULE a rejected key argument broke,
// never the argument itself. This is what makes a hostile shape like
// `env set KEY=VALUE` or `env get some-typo'd-value` refuse cleanly — the
// offending token never reaches an error string (refusal-message
// discipline, see internal/cli/env.go).
func errInvalidKey() error {
	return fmt.Errorf("key must match %s; values are piped or --clipboard, never argv", validKeyPattern)
}

// errKeyNotFound is the "no such key" refusal, and it names the FILE rather
// than the key that missed. The asymmetry is deliberate: a key the file
// actually holds is safe to name (the file already carries that name, so an
// error repeating it discloses nothing new), but a key that is NOT in the
// file is precisely the token that may not be a key at all. A secret pasted
// into the key slot — `env get sk_live_51H8xY2eZvKYlo2C --clipboard`, an
// utterly ordinary typo — passes ValidKey, because plenty of real API keys
// match [A-Za-z_][A-Za-z0-9_]*. Echoing the miss would then write the secret
// straight into stderr and the session transcript, which is the one outcome
// this whole package exists to prevent. "Not found" is the branch where the
// argument is least likely to be a key name, so it is the branch that must
// stay quietest.
func errKeyNotFound(relPath string) error {
	return fmt.Errorf("no such key in %s (run `forgectl env keys` to list them)", termsafe.QuotePath(relPath))
}

// Client is the domain entry point for forgectl env's clipboard-touching
// operations. It wraps *clip.Client rather than exec.Runner directly — env
// shells nothing of its own; the clipboard is its only non-filesystem
// effect (mirrors internal/y's ownership of the same *clip.Client type).
type Client struct {
	clip *clip.Client
}

// NewClient builds a Client over the given clipboard client.
func NewClient(clipClient *clip.Client) *Client {
	return &Client{clip: clipClient}
}

// CopyValue resolves key's value in target and copies it to the system
// clipboard. The value is never returned — this is the domain half of
// `get`'s structural "no print path exists" guarantee; the CLI command
// only ever learns whether this call succeeded.
//
// It takes an already-resolved Target rather than a --file string and a
// bool. That is the shape of the fix described on Target itself: a method
// that re-resolved the flag could disagree with what the caller cleared.
func (c *Client) CopyValue(ctx context.Context, target Target, key string) error {
	if !ValidKey(key) {
		return errInvalidKey()
	}
	if err := target.validateWritable(); err != nil {
		return err
	}
	if !target.Exists {
		// "env file %s not found" (not "%s not found"), the repo-relative
		// form and QuotePath's quoting mirror internal/cli/env.go's sibling
		// not-found messages, notFoundCheckError included: the
		// absolute, symlink-resolved path can name a directory the caller
		// never typed, and it must not lead the message either (fang's
		// error style title-cases only the first word — forgectl#481).
		return fmt.Errorf("env file %s not found", termsafe.QuotePath(target.Rel()))
	}
	doc, err := parseFile(target)
	if err != nil {
		return err
	}
	value, ok := doc.Get(key)
	if !ok {
		return errKeyNotFound(target.Rel())
	}
	return c.clip.Copy(ctx, value)
}

// SetResult is what `env set` reports about a write. It never holds the value.
type SetResult struct {
	// Tightened: the file's mode was looser than 0600 and is now 0600.
	Tightened bool
	// SplitsIntoKey: the value spans several lines and one after the first is
	// shaped like KEY=, which a line-based reader takes as another variable.
	SplitsIntoKey bool
}

// SetValue runs the set pipeline (validate → locate → parse → strip → set →
// write) against value directly — the piped-stdin and interactive-prompt
// sources, both already resolved to a plain string by the CLI layer before
// this is called. SetFromClipboard is the clipboard-sourced sibling that
// shares this exact pipeline after its own clip.Paste.
func (c *Client) SetValue(target Target, key, value string) (res SetResult, err error) {
	if !ValidKey(key) {
		return SetResult{}, errInvalidKey()
	}
	return c.commitSet(target, key, value)
}

// SetFromClipboard pastes the current clipboard contents and runs them
// through the same pipeline as SetValue. Key validation happens BEFORE the
// paste — "ValidKey first, refuse before touching the file or reading
// input" applies to the clipboard source exactly as it does to stdin: a
// hostile key argument must never even trigger a clipboard read.
func (c *Client) SetFromClipboard(ctx context.Context, target Target, key string) (res SetResult, err error) {
	if !ValidKey(key) {
		return SetResult{}, errInvalidKey()
	}
	value, err := c.clip.Paste(ctx)
	if err != nil {
		return SetResult{}, err
	}
	return c.commitSet(target, key, StripPastedCR(value))
}

// StripPastedCR removes one trailing "\r" from a clipboard paste. The
// runner that shells pbpaste trims every trailing "\n" from its stdout, so a
// clipboard holding "s3cret\r\n" arrives as "s3cret\r": the CRLF pair that
// stripTrailingNewline exists to strip has already lost its "\n", and the
// lone "\r" would trip the carriage-return refusal (#1692). Only the
// clipboard source calls this; piped stdin keeps its "\r\n" intact and goes
// through stripTrailingNewline unchanged. Exported because `env set --sops
// --clipboard` pastes directly rather than through SetFromClipboard.
func StripPastedCR(s string) string {
	return strings.TrimSuffix(s, "\r")
}

// commitSet is the shared `set` tail once key is already validated and
// value already sourced: lock → Parse (an empty Document when the file
// doesn't exist yet) → strip exactly one trailing "\n" or "\r\n" off
// rawValue → refuse an empty result → Document.Set (refuses a duplicate
// key) → Bytes → writeAtomic.
//
// target.Exists is deliberately NOT consulted: loadOrEmpty re-derives
// existence itself, under the lock, by attempting the open. Trusting the
// pre-lock snapshot would reopen the exact race withFileLock exists to
// close, just on the new-file branch — two concurrent sets against a
// not-yet-existing file both observe Exists=false before either acquires
// the lock, so the second to acquire would still load a fresh empty
// Document and silently discard the first caller's already-written key.
// See lock_unix.go's doc comment for the existing-file half of this same
// race.
func (c *Client) commitSet(target Target, key, rawValue string) (res SetResult, err error) {
	// The one check both SetValue and SetFromClipboard share, placed here so
	// neither can be given an unresolved Target by a future caller.
	if err := target.validateWritable(); err != nil {
		return SetResult{}, err
	}

	err = withFileLock(target, func() error {
		doc, loadErr := loadOrEmpty(target)
		if loadErr != nil {
			return loadErr
		}

		value := stripTrailingNewline(rawValue)
		if value == "" {
			// Names no token — same class as errKeyNotFound's asymmetry
			// above. Nothing is written on this path, so key never becomes
			// a key in any file; if key is actually a secret pasted into
			// the wrong slot (`env set sk_live_51H8xY2eZvKYlo2C` with empty
			// stdin), naming it here would echo it straight into stderr
			// and the transcript. This is deliberately asymmetric with
			// `set`'s SUCCESS path (which DOES name key): a value that's
			// about to be WRITTEN as a key is already going into the file
			// regardless, so the success message discloses nothing new; a
			// value that's refused before any write is the one case where
			// the argument might not be a key at all.
			return errors.New("empty value; refusing to set an empty value — edit the file directly if intended")
		}

		// A carriage return inside the value (a trailing CRLF pair was
		// already stripped above) is refused on NEW writes. It is written
		// raw, and python-dotenv reads a raw \r back as \n, so the secret
		// changes silently; in practice it is a paste accident (#566). Like
		// the empty-value refusal, the message never echoes the value.
		// Existing \r bytes on disk still parse and round-trip untouched.
		if strings.Contains(value, "\r") {
			return errors.New("value contains a carriage return (\\r); refusing to write it, because python-dotenv reads it back as a newline — strip it from the source and retry")
		}

		if setErr := doc.Set(key, value); setErr != nil {
			return setErr
		}

		var writeErr error
		res.SplitsIntoKey = doc.splitsIntoKey(key)
		res.Tightened, writeErr = writeAtomic(target, doc.Bytes())
		return writeErr
	})
	if err != nil {
		return SetResult{}, err
	}
	return res, nil
}

// stripTrailingNewline removes exactly one trailing "\n" or "\r\n" from
// s — what a piped-stdin value or a clipboard paste carries from the
// producing command's own line ending (a Windows-clipboard paste leaves no
// stray \r beyond the one the \r\n pair accounts for). Interior whitespace
// is never touched, and a value with no trailing newline at all (the
// interactive no-echo prompt path) passes through unchanged.
func stripTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "\n") {
		return s[:len(s)-1]
	}
	return s
}

// loadOrEmpty parses target, or returns a fresh empty Document when the
// file doesn't exist. Existence is decided HERE, by the open itself, never
// by target.Exists: called from inside commitSet's withFileLock closure,
// this is the point in the pipeline where "does the file exist" is no
// longer stale — Exists was a pre-lock snapshot that a concurrent writer
// can invalidate between the check and the lock acquisition (resolution
// already confirmed the parent directory is inside the repo, so a
// not-yet-existing target is otherwise fine to treat as the "new file"
// branch of `set`).
//
// The open refuses a symlink. ResolveTarget followed every symlink to
// produce target.path, so a symlink there now is one that appeared after
// resolution — and following it would read a file outside the repository
// and copy its bytes into the in-repo target.
func loadOrEmpty(target Target) (*Document, error) {
	f, err := target.dir.openRegular(target.base)
	if errors.Is(err, fs.ErrNotExist) {
		return &Document{}, nil
	}
	if err != nil {
		return nil, openRefusal(target, err)
	}
	defer func() { _ = f.Close() }()
	doc, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", termsafe.QuotePath(target.Rel()), termsafe.Error(err))
	}
	return doc, nil
}

// openRefusal renders an open failure, naming the rule for the two cases that
// mean "what is at this name is no longer what was resolved" and falling back
// to the wrapped OS error otherwise.
func openRefusal(target Target, err error) error {
	switch {
	case errors.Is(err, errIsSymlink), errors.Is(err, errNotRegular):
		return fmt.Errorf("refusing %s: %w", target.Quoted(), termsafe.Error(err))
	default:
		return fmt.Errorf("open %s: %w", target.Quoted(), termsafe.Error(err))
	}
}

// OpenTarget opens a cleared target for reading, refusing a final component
// that became a symlink after resolution (see loadOrEmpty for why that is a
// refusal rather than a follow). Exported for the CLI subcommands that read a
// document without going through a Client method — they get the same open
// rather than an os.Open of their own, so there is one open with the check and
// not two where only one has it.
func OpenTarget(target Target) (*os.File, error) {
	if err := target.validate(); err != nil {
		return nil, err
	}
	f, err := target.dir.openRegular(target.base)
	if err != nil {
		return nil, openRefusal(target, err)
	}
	return f, nil
}

// ReadTarget reads the whole file through the pinned descriptor.
//
// Exported for internal/sops, which needs the raw bytes of a SOPS document to
// run its format checks against — and must run them against the bytes it
// read, never a re-open by name, or the final path component can be swapped
// between the check and the use.
func ReadTarget(target Target) ([]byte, error) {
	if err := target.validateWritable(); err != nil {
		return nil, err
	}
	f, err := OpenTarget(target)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", termsafe.QuotePath(target.Rel()), termsafe.Error(err))
	}
	return data, nil
}

// WriteTarget writes data over the target atomically, through the pinned
// descriptor. Exported for internal/sops' restore path, so a restore has the
// same containment every other write here does.
//
// writeAtomic's `tightened` report is deliberately dropped: a restore puts
// back bytes that were already present, so a permission note about it would
// describe the state before the operation that failed.
func WriteTarget(target Target, data []byte) error {
	if err := target.validateWritable(); err != nil {
		return err
	}
	_, err := writeAtomic(target, data)
	return err
}

// WriteTargetTracked is WriteTarget, creating the scratch directory it makes
// beside the target through track (see ScratchTracker). internal/sops creates
// it under its signal guard's lock and records it there, so a signal during a
// restore removes it rather than stranding it (cameronsjo/forgectl#751).
func WriteTargetTracked(target Target, data []byte, track ScratchTracker) error {
	if err := target.validateWritable(); err != nil {
		return err
	}
	_, err := writeAtomicTracked(target, data, track)
	return err
}

// WithFileLock runs fn while holding the target's exclusive lock.
//
// Exported for internal/sops, which holds it across an entire sops subprocess
// so a concurrent writer cannot interleave with a decrypt-edit-encrypt cycle.
// That is a far longer hold than the .env path needs, and it is the point: the
// child re-resolves the path by name, so the lock is what bounds the window a
// pinned descriptor cannot reach across a process boundary.
func WithFileLock(target Target, fn func() error) error {
	if err := target.validateWritable(); err != nil {
		return err
	}
	return withFileLock(target, fn)
}

// parseFile opens and parses target, refusing a symlink for the reason
// loadOrEmpty states.
//
// This package's own format strings carry the repo-relative path only. A
// wrapped OS error is a separate matter: %w on an *fs.PathError still renders
// the absolute path underneath ("open .env: open /Users/…/.env: permission
// denied"), so the forgectl#481 guarantee covers the text forgectl composes,
// not every byte an error chain can produce. Worth knowing before treating a
// wrapped error as safe for a --json field.
func parseFile(target Target) (*Document, error) {
	f, err := OpenTarget(target)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	doc, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", termsafe.QuotePath(target.Rel()), termsafe.Error(err))
	}
	return doc, nil
}
