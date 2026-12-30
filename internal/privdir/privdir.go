// Package privdir pins a private directory by descriptor, with every check its
// later use depends on already performed.
//
// The problem it solves is time-of-check/time-of-use. Code that verifies a
// directory by path and then opens files under it by rebuilding path strings
// has verified nothing: between the check and each later open, another process
// can swap the directory for a symlink and redirect every one of them. The fix
// is to stop consulting the name — pin a descriptor once, prove it is a
// directory this user owns at the intended mode, and do all later work with
// openat against that descriptor.
//
// This is lifted from internal/launch, where it guarded the usage-statistics
// namespace (forgectl#285). It moved here when a second consumer appeared —
// the surface coordinator's private socket directory (forgectl#331) — because
// hand-rolling a third copy of a filesystem race guard is how the third copy
// ends up subtly weaker than the first two.
package privdir

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

var (
	// ErrAbsent reports that the directory does not exist. It is distinct from
	// a refusal on purpose: a caller that treats "never created" as an empty
	// store must not treat "exists and was refused" the same way.
	ErrAbsent = errors.New("privdir: directory is absent")

	// ErrUnsafe reports a directory that exists and that forgectl declined to
	// use. Its message is terminal-safe, because callers print it.
	ErrUnsafe = errors.New("privdir: directory is unsafe")

	// ErrUnsafeFile reports a file under a pinned directory that OpenFile
	// declined to open. Its message is terminal-safe and names the file.
	ErrUnsafeFile = errors.New("privdir: file is unsafe")

	// ErrUnsupported reports a platform without the descriptor-relative
	// primitives this package is built on.
	ErrUnsupported = errors.New("privdir: not supported on this platform")

	// ErrSymlink reports a path or directory entry refused because its final
	// component is a symbolic link.
	ErrSymlink = errors.New("privdir: path is a symlink")

	// ErrNotRegular reports an opened or inspected entry that is not a regular
	// file (for example a directory, FIFO, socket, or device).
	ErrNotRegular = errors.New("privdir: path is not a regular file")

	// ErrWrongOwner reports a directory or file owned by a uid other than this
	// process's effective uid.
	ErrWrongOwner = errors.New("privdir: owned by another user")

	// ErrHardlinked reports a regular file with more than one directory link.
	ErrHardlinked = errors.New("privdir: file has multiple hard links")

	// ErrPermTooBroad reports a directory or file carrying permission bits its
	// caller forbade (for example group or world access on a secret file).
	ErrPermTooBroad = errors.New("privdir: permissions are too broad")

	// ErrLockBusy reports a non-blocking or timed flock attempt whose lock is
	// held by another open file description.
	ErrLockBusy = errors.New("privdir: lock is held by another process")

	// ErrDirRootMoved reports a directory path or child whose identity changed
	// between the non-blocking probe open and os.OpenRoot.
	ErrDirRootMoved = errors.New("directory changed between the check and the open")

	// ErrNotADirectory reports a child opened under OpenChildDirRoot that is
	// not a directory (or is a refused intra-root symlink).
	ErrNotADirectory = errors.New("not a directory")
)

// PermError wraps ErrPermTooBroad with the observed permission bits (0o7777
// mask) so callers can include the exact mode in operator remediation hints.
type PermError struct {
	Mode fs.FileMode
}

func (e *PermError) Error() string {
	return fmt.Sprintf("%s (mode %04o)", ErrPermTooBroad, e.Mode)
}

func (e *PermError) Unwrap() error { return ErrPermTooBroad }

// RegularOpts configures OpenRegular and OpenRegularAt. The zero value opens
// read-only, refuses a final-component symlink (O_NOFOLLOW), never blocks on a
// FIFO (O_NONBLOCK), and requires the opened descriptor to be a regular file.
type RegularOpts struct {
	// FollowSymlinks omits O_NOFOLLOW when a caller deliberately permits a
	// user-managed symlink (such as dotfile-linked history or lens files) while
	// still opening non-blocking and requiring a regular file target.
	FollowSymlinks bool
	// ClearNonblock clears O_NONBLOCK on the descriptor before returning.
	ClearNonblock bool
	// RequireOwnUID refuses a file whose uid differs from os.Geteuid().
	RequireOwnUID bool
	// RequireSingleLink refuses a file whose link count is not 1.
	RequireSingleLink bool
	// ForbidPermMask refuses a file whose permission bits intersect this mask
	// (typically 0o077 for owner-only files or 0o022 for non-group/world-writable).
	ForbidPermMask fs.FileMode
}

// AtomicOpts configures WriteAtomicAt, WriteFileAtomic, WriteFileAtomicStat,
// and WriteAtomicInRoot. The zero value writes a 0o600 file via an O_EXCL
// temporary sibling, fsyncs the file before rename, and fsyncs the parent
// directory after rename.
type AtomicOpts struct {
	// Perm is the permission mode applied to the temporary file before bytes
	// are written. Zero defaults to 0o600.
	Perm fs.FileMode
	// CreateDirPerm, when non-zero on path-based WriteFileAtomic*, creates
	// missing parent directories with os.MkdirAll(..., CreateDirPerm) first.
	CreateDirPerm fs.FileMode
	// NoSync skips f.Sync() before rename; set only for rebuildable caches
	// where a crash-truncated entry is treated as a harmless cache miss.
	NoSync bool
	// NoDirSync skips parent-directory fsync after rename.
	NoDirSync bool
}

// Spec describes the directory to pin.
//
// The shape is deliberately base-plus-single-leaf rather than an arbitrary
// path. Everything at and below the leaf is verified descriptor-relative, and
// a single component is what makes that checkable — a multi-segment leaf would
// reintroduce the intermediate names this package exists to stop consulting.
type Spec struct {
	// Base is the parent directory. Its final component is opened no-follow,
	// but its own ancestors are not walked that way: on macOS the standard
	// temp and state roots sit under symlinked ancestors (/var →
	// /private/var), and a strict walk refuses paths operators legitimately
	// use. Everything below Base — where names are predictable and therefore
	// worth attacking — is fully verified.
	//
	// Base is trusted for *placement* only; its ownership and mode are never
	// checked. That is deliberate and survives a hostile base: an attacker who
	// owns Base still cannot produce a leaf owned by this euid, and cannot
	// redirect anything after the leaf is pinned.
	Base string

	// Leaf is a single path component under Base. This is the directory whose
	// descriptor is returned.
	Leaf string

	// Mode is the permission bits the leaf must end up with, conventionally
	// 0o700. A leaf found broader than this is narrowed, but only after its
	// identity and ownership are proven, so a chmod can never land on an
	// object that was never ours.
	//
	// Permission bits only. Setuid, setgid, and sticky are refused rather than
	// silently dropped, because a caller that asked for setgid and received
	// 0o700 would believe it has semantics it does not have. The check on the
	// *found* mode still covers all twelve bits, so a leaf that arrives setgid
	// is repaired.
	Mode fs.FileMode

	// AncestorMode is the permission for directories created above Base when
	// Create is set. It is deliberately separate from Mode: a base several
	// levels below a shared root should not make that root private forever —
	// enabling a feature should not be what decides ~/.local is 0700.
	AncestorMode fs.FileMode

	// Create makes Pin materialise Base and Leaf when absent. Without it, an
	// absent directory reports ErrAbsent and nothing is written.
	Create bool
}

// Reason returns err's refusal reason without privdir's sentinel prefix, for
// a caller that wraps it under a sentinel of its own: the message then reads
// as one sentence rather than two stacked "unsafe" clauses. A bare sentinel
// carries no further reason and is returned without its "privdir: "
// namespace; any other error is returned whole.
func Reason(err error) string {
	msg := err.Error()
	for _, sentinel := range []error{ErrUnsafe, ErrUnsafeFile, ErrUnsupported} {
		if trimmed, ok := strings.CutPrefix(msg, sentinel.Error()+": "); ok {
			return trimmed
		}
		if msg == sentinel.Error() {
			return strings.TrimPrefix(msg, "privdir: ")
		}
	}
	return msg
}
