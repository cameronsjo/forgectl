package config

import (
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/cameronsjo/forgectl/internal/tomlerr"
)

// Report carries the provenance of one config-file read: where the file was,
// whether it existed, whether it parsed, which keys the decoder bound, and
// which keys in the file bound to nothing.
//
// It exists because Config alone cannot answer the question `forgectl config`
// is opened to ask — "did my edit take effect?" Every section documents its
// zero value as "section absent, the owning package's built-in defaults
// apply", so a rendered value of "" is indistinguishable across four very
// different situations: the key was never set; the key is misspelled
// (probe_hostt); the key sits under the wrong section; or the key's value
// failed to decode and Load tolerated it with a warning. Report separates
// them.
//
// The BurntSushi toml.MetaData backing IsSet stays unexported deliberately:
// this package hides the decoder from its public surface everywhere else, and
// leaking it into a signature would be the first exception.
type Report struct {
	// Path is the resolved config file location; "" when PathErr is non-nil.
	Path string
	// PathErr is set when the config path itself could not be resolved (no
	// user config dir). Distinct from "the file is absent", which is the
	// normal defaults-only posture.
	PathErr error
	// Found reports whether a file exists at Path.
	Found bool
	// DecodeErr is the parse error from a file that exists but is malformed,
	// or the worded read error from one that exists but cannot be read.
	// The Config returned alongside holds whatever decoded before the error —
	// the same partial value Load returns after logging its warning.
	DecodeErr error
	// InvalidErr is a value the loader refuses in a file that parsed in full:
	// a log_level the logger does not know, or a [github_cache] lifetime out of
	// range. It is not a DecodeErr, because nothing failed to decode: every key in the file was
	// read, and calling that a parse failure sends the operator looking for a
	// syntax error that is not there. Commands refuse the file all the same.
	InvalidErr error
	// Refused lists the dotted keys InvalidErr is about. The Config returned
	// alongside still holds what the file says for them, so the operator can
	// see the entry to fix; the loader itself took none of it.
	Refused []string
	// Unrecognized lists dotted keys present in the file that bound to no
	// struct field: a misspelled key, or a key under the wrong section. It is
	// deliberately empty when DecodeErr is set — a decode aborts partway, so
	// every key after the failure point would be trivially "undecoded" and the
	// list would be noise rather than a signal.
	Unrecognized []string

	meta toml.MetaData
}

// IsSet reports whether a dotted key ("net.probe_host") was present in the
// config file AND bound to a struct field. It is the "set" half of the
// set/default marker: false means the value shown came from a built-in
// fallback, not from anything the file asked for.
func (r Report) IsSet(dotted string) bool {
	if dotted == "" {
		return false
	}
	return r.meta.IsDefined(strings.Split(dotted, ".")...)
}

// IsRefused reports whether a dotted key holds a value the loader refused
// (see Refused). A refused key is set in the file and not in effect, which
// neither "set" nor "default" describes.
func (r Report) IsRefused(dotted string) bool {
	return slices.Contains(r.Refused, dotted)
}

// Describe reads the config file the same way Load does, but returns the
// provenance Load discards. Load's signature is deliberately untouched: every
// existing caller wants its tolerant "config or defaults, never an error"
// contract, and only the display path needs the rest.
//
// Describe decodes the file a second time (Load already decoded it at
// startup). That is fine for a display command, and keeping them separate
// avoids widening a hot path's return signature for one consumer.
func Describe() (Config, Report) {
	path, err := ConfigPath()
	if err != nil {
		return Config{}, Report{PathErr: err}
	}
	return describeFile(path)
}

// describeFile is Describe with the path supplied.
func describeFile(path string) (Config, Report) {
	rep := Report{Path: path}
	var cfg Config
	// ReadPath, not toml.DecodeFile: `forgectl config` is a recovery verb the
	// parse gate lets through, so it must report a file it cannot read rather
	// than block on a FIFO or render the raw read error (forgectl#684).
	data, trust, err := readPathTrust(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Absent file is the normal defaults-only posture, not an error.
			return cfg, rep
		}
		rep.Found = true
		rep.DecodeErr = describeReadError(path, err)
		return cfg, rep
	}
	meta, err := toml.Decode(string(data), &cfg)
	cfg.Launch.setFileTrust(trust)
	// As the loader records it, so an empty [launch] table still counts as
	// the section (HasLaunchSection).
	cfg.launchSet = meta.IsDefined("launch")
	rep.Found = true
	if err != nil {
		rep.DecodeErr = tomlerr.Scrub(err)
	}
	rep.meta = meta
	if rep.DecodeErr == nil {
		for _, k := range meta.Undecoded() {
			rep.Unrecognized = append(rep.Unrecognized, k.String())
		}
		// The loader refuses this file, so the report says why. The decode
		// itself finished, which is why the unrecognized keys above stand and
		// why this is not recorded as a decode error.
		if err := validateLogLevel(cfg.LogLevel); err != nil {
			if rep.InvalidErr == nil {
				rep.InvalidErr = err
			}
			rep.Refused = append(rep.Refused, logLevelKey)
		}
		if keys, err := cfg.GhCache.validate(); err != nil {
			if rep.InvalidErr == nil {
				rep.InvalidErr = err
			}
			rep.Refused = append(rep.Refused, keys...)
		}
	}
	return cfg, rep
}
