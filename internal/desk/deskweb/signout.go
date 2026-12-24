//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskweb

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
)

// signOutsName is the sign-out list inside the asks directory.
const signOutsName = "web.signouts"

// maxSignOuts caps the list a server reads. An entry is dropped once its
// session would have expired, so it stays short.
const maxSignOuts = 1 << 20

// errSignOutsDamaged reports a sign-out list that cannot be trusted to be whole.
var errSignOutsDamaged = errors.New("deskweb: " + signOutsName + " is damaged; restart desk serve with --rotate-token, which ends every session, then delete the file")

// signOuts is the list of sessions that were signed out before they expired.
// Cookies are stateless, so without it a copy of a signed-out cookie would
// work until it expired. It is a file, so a sign-out outlives a restart and
// reaches every server on this desk. Each line is the time the entry can be
// dropped (Unix seconds) and the cookie's sha256, never the cookie.
type signOuts struct{ path string }

func sessionHash(session string) string {
	sum := sha256.Sum256([]byte(session))
	return hex.EncodeToString(sum[:])
}

// read returns the list's entries, hash to drop time. A missing file is an
// empty list; a line it cannot read is an error, so damage is not taken for
// "nobody signed out".
func (o signOuts) read() (map[string]int64, error) {
	f, err := os.OpenFile(o.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: fixed name inside the desk's asks directory
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]int64{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("deskweb: %s is not a regular file", signOutsName)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSignOuts+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSignOuts {
		return nil, fmt.Errorf("deskweb: %s is larger than %d KiB", signOutsName, maxSignOuts>>10)
	}
	if len(b) == 0 {
		// add never writes an empty list, so this one lost its entries.
		return nil, errSignOutsDamaged
	}
	list := map[string]int64{}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		until, hash, ok := strings.Cut(line, " ")
		n, err := strconv.ParseInt(until, 10, 64)
		if !ok || err != nil || len(hash) != sha256.Size*2 {
			return nil, errSignOutsDamaged
		}
		list[hash] = n
	}
	return list, nil
}

func (o signOuts) has(session string) (bool, error) {
	list, err := o.read()
	if err != nil {
		return false, err
	}
	_, ok := list[sessionHash(session)]
	return ok, nil
}

// add records session as signed out and drops the entries whose sessions
// have expired.
func (o signOuts) add(session string, now time.Time) error {
	until, err := sessionExpiry(session)
	if err != nil {
		return err
	}
	return config.WithFileLock(o.path, func() error {
		list, err := o.read()
		if err != nil {
			return err
		}
		// The cookie's own expiry, not one counted from now: a cookie issued
		// while the clock was ahead outlives sessionTTL from here.
		list[sessionHash(session)] = until
		var b strings.Builder
		for hash, until := range list {
			if until >= now.Unix() {
				fmt.Fprintf(&b, "%d %s\n", until, hash)
			}
		}
		return writePrivate(o.path, b.String())
	})
}
