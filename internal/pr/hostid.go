package pr

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// terminalHostHc marks a record whose review runs in a herdr-core terminal
// (Breadcrumb.TerminalHost). A record without the mark was written by a build
// that ran reviews in tmux.
const terminalHostHc = "hc"

// HcReviewID is the identity a record stores for a herdr-core review.
//
// It has two forms. The PENDING one is written before the review starts and
// names the core and the ownership tag its terminal will carry, so a crash
// before the terminal's address is known still leaves a way to find it. The
// full one adds the address and the creation time.
type HcReviewID struct {
	// Ref names the terminal. When Pending, only its source, server and tag mean
	// anything; the terminal in it is a placeholder.
	Ref     backend.Ref
	Pending bool
}

const (
	hcIDPrefix = "hc:"
	// pendingTerminal fills the identity a backend.Ref cannot be built without.
	pendingTerminal  = "t0"
	pendingCreatedMS = 1
	// maxHcTerminalLen is backend's bound on an hc address.
	maxHcTerminalLen = 32
)

// PendingHcReviewID is the identity for a review about to start.
func PendingHcReviewID(source backend.ServerSource, server backend.ServerID, tag backend.RecoveryTag) (HcReviewID, error) {
	id, err := backend.NewHcIdentity(pendingTerminal, pendingCreatedMS)
	if err != nil {
		return HcReviewID{}, err
	}
	ref, err := backend.NewHcRef(source, server, tag, id)
	return HcReviewID{Ref: ref, Pending: true}, err
}

// String is the form a record stores: "hc:<source>:<core>:<tag>", and for a
// started review ":<terminal>:<created ms>" after it. ":" is in none of them.
func (id HcReviewID) String() string {
	out := hcIDPrefix + strings.Join([]string{
		id.Ref.Source().String(), id.Ref.Server().String(), id.Ref.Tag().String(),
	}, ":")
	if id.Pending {
		return out
	}
	term, err := id.Ref.HcIdentity()
	if err != nil {
		return ""
	}
	return out + ":" + term.Terminal() + ":" + strconv.FormatInt(term.CreatedMS(), 10)
}

var errNotHcReviewID = errors.New("not a herdr-core review identity")

// ParseHcReviewID reads what String wrote, and nothing else.
func ParseHcReviewID(s string) (HcReviewID, error) {
	rest, ok := strings.CutPrefix(s, hcIDPrefix)
	parts := strings.Split(rest, ":")
	if !ok || (len(parts) != 3 && len(parts) != 5) {
		return HcReviewID{}, errNotHcReviewID
	}
	out := HcReviewID{Pending: len(parts) == 3}
	terminal, created := pendingTerminal, int64(pendingCreatedMS)
	if !out.Pending {
		var err error
		if created, err = strconv.ParseInt(parts[4], 10, 64); err != nil {
			return HcReviewID{}, errNotHcReviewID
		}
		terminal = parts[3]
	}
	// Through backend's own decoder, so one place says what a valid reference is.
	// termsafe:allow-raw-json builds decoder input; nothing is written
	wire, err := json.Marshal(map[string]any{
		"version": 2, "kind": backend.KindHc.String(),
		"source": parts[0], "server": parts[1], "tag": parts[2],
		"terminal": terminal, "created_ms": created,
	})
	if err != nil {
		return HcReviewID{}, errNotHcReviewID
	}
	if out.Ref, err = backend.DecodeRef(wire); err != nil {
		return HcReviewID{}, fmt.Errorf("%w: %w", errNotHcReviewID, err)
	}
	if out.String() != s {
		return HcReviewID{}, errNotHcReviewID
	}
	return out, nil
}

// validHcReviewID reports whether id is one a record may hold. started asks for
// the full form.
func validHcReviewID(id string, started bool) bool {
	parsed, err := ParseHcReviewID(id)
	return err == nil && (!started || !parsed.Pending)
}

// widestHcReviewID is as long as any String can be: the longest source name,
// two fixed-width digests, the longest address and the largest int64.
var widestHcReviewID = hcIDPrefix + strings.Join([]string{
	backend.HcDefaultSessionServer().String(),
	strings.Repeat("f", 64), strings.Repeat("f", 32),
	strings.Repeat("t", maxHcTerminalLen), strconv.Itoa(math.MaxInt64),
}, ":")

// widestWindowID is the longest identity any host stores. checkParkHeadroom
// reserves room for it, so a record can still be parked holding one.
var widestWindowID = longer(widestTmuxWindowID, widestHcReviewID)

func longer(a, b string) string {
	if len(a) > len(b) {
		return a
	}
	return b
}

// validWindowID reports whether id is one that some host writes for a review it
// started. Which host's it must be depends on the record
// (validateHostIdentity).
func validWindowID(id string) bool { return validTmuxWindowID(id) || validHcReviewID(id, true) }

// reviewAt is where a record says its review is: the host, and that host's
// identity for it.
type reviewAt struct {
	terminalHost string // "" is tmux
	id           string
	// byName asks the host for any review of that name. It is for a caller with
	// no record it can trust to say whether one started.
	byName bool
}

// neverStarted reports a record that proves its review was never handed to a
// host. A herdr-core launch records an identity before it starts anything, so
// a record with none started nothing. A tmux record proves no such thing.
func (at reviewAt) neverStarted() bool {
	return at.terminalHost == terminalHostHc && at.id == "" && !at.byName
}

// unreadable reports an identity that is there but is not one the named host
// writes. Nothing can be concluded about such a review, so no host is asked.
func (at reviewAt) unreadable() bool {
	switch {
	case at.id == "":
		return false
	case at.terminalHost == "":
		return !validTmuxWindowID(at.id)
	default:
		return !validHcReviewID(at.id, false)
	}
}

// names reports whether a row the host listed under this review's name is the
// recorded review. tmux knows only the name. A herdr-core row must carry the
// recorded identity, or the tag that one recorded before the start holds.
func (at reviewAt) names(id string) bool {
	if at.terminalHost == "" || id == at.id {
		return true
	}
	recorded, err := ParseHcReviewID(at.id)
	if err != nil || !recorded.Pending {
		return false
	}
	listed, err := ParseHcReviewID(id)
	return err == nil && listed.Ref.Tag() == recorded.Ref.Tag()
}

func (at reviewAt) words() hostWords { return wordsFor(at.terminalHost) }

// hostWords is what messages call a host and the thing it holds.
type hostWords struct{ program, noun string }

func wordsFor(terminalHost string) hostWords {
	if terminalHost == terminalHostHc {
		return hostWords{program: "herdr-core", noun: "terminal"}
	}
	return hostWords{program: "tmux", noun: "window"}
}
