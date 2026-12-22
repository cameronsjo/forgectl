package cli

import (
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// Backend selection.
//
// The name is matched against a closed set and nothing else — no prefix, no
// detection, no fallback to "whatever is running". A surface launch creates a
// workspace in a manager and starts a session in it; picking the manager on
// the operator's behalf is picking where their work appears.

var (
	// errUnknownBackend reports a name outside the closed set.
	errUnknownBackend = errors.New("forgectl: unknown surface backend")

	// errBackendNotImplemented reports a backend this build names but cannot
	// drive.
	//
	// It is a distinct error rather than a variant of "unknown", because the two
	// need different responses: an unknown name is a typo the operator can fix,
	// and this one is a build without the adapter.
	//
	// As of #332 it is a CONSTRUCTION guard, not a reachable state. Every
	// name parseBackendKind returns is handled, and parseBackendKind returns an error rather
	// than KindUnspecified, so nothing can reach the arm that produces it —
	// which is why its mutation survives and no test asserts it fires. It is
	// kept because the case it guards is real and recurring: adding a fourth
	// Kind and teaching parseBackendKind about it, while forgetting the switch
	// in surfaceAdapterFor, lands exactly here. The alternative is a fallthrough
	// returning a nil adapter and a nil error.
	errBackendNotImplemented = errors.New("forgectl: this build has no adapter for that surface backend yet")

	// errBackendUnavailable reports a backend this build CAN drive but whose
	// program is not installed or not resolvable. It is separate from
	// "not implemented" for the same reason that one is separate from
	// "unknown": the operator's next move differs — install tmux, rather than
	// wait for a release or fix a typo.
	errBackendUnavailable = errors.New("forgectl: that surface backend is not available on this machine")

	// errLegacyBackend reports a legacy surface backend whose adapter moved out
	// of core into a plugin (#1518).
	errLegacyBackend = errors.New("hc is the only native surface; legacy herdr, cmux, and tmux adapters moved to plugins")
)

// surfaceAdapterFor maps a backend name onto its adapter.
//
// hc is the only native surface (#1518). Legacy names (tmux, cmux, herdr)
// return an actionable error wrapping errBackendNotImplemented and
// errLegacyBackend.
//
// Every arm resolves its server from the environment at construction, so an
// adapter is built per invocation rather than cached: the endpoint a launch
// targets is a property of the environment that launch ran in.
func surfaceAdapterFor(name string) (backend.Adapter, error) {
	kind, err := parseBackendKind(name)
	if err != nil {
		return nil, err
	}
	switch kind {
	case backend.KindTmux, backend.KindCmux, backend.KindHerdr:
		return nil, fmt.Errorf("%w: %s: %w", errBackendNotImplemented, kind, errLegacyBackend)
	case backend.KindHc:
		return newHcAdapter()
	case backend.KindRex, backend.KindUnspecified:
		// parseBackendKind never returns either: Rex was removed, and its
		// kind stays only so a saved reference still decodes.
	}
	return nil, fmt.Errorf("%w: %s (forgectl#332)", errBackendNotImplemented, kind)
}

// parseBackendKind resolves the closed set of names.
func parseBackendKind(name string) (backend.Kind, error) {
	switch name {
	case "tmux":
		return backend.KindTmux, nil
	case "cmux":
		return backend.KindCmux, nil
	case "herdr":
		return backend.KindHerdr, nil
	case "hc":
		return backend.KindHc, nil
	default:
		// The supplied name is not echoed. It is not secret, but it is
		// command-line input to a message that gets printed to a terminal, and
		// every other refusal in this package is category-only for that reason.
		return backend.Kind(0), fmt.Errorf("%w: expected one of hc", errUnknownBackend)
	}
}
