package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSurfaceProfiles_Validate(t *testing.T) {
	cases := map[string]struct {
		profiles map[string]SurfaceProfile
		wantErr  []string
	}{
		"none":              {},
		"absolute":          {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "/Users/x/.claude-work"}}},
		"tilde":             {profiles: map[string]SurfaceProfile{"alt_2": {ConfigDir: "~/.claude-alt"}}},
		"relative path":     {profiles: map[string]SurfaceProfile{"work": {ConfigDir: ".claude-work"}}, wantErr: []string{"[surface.profiles.work] config_dir", "absolute", ".claude-work"}},
		"other user tilde":  {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "~bob/.claude"}}, wantErr: []string{"config_dir", "~bob"}},
		"empty config_dir":  {profiles: map[string]SurfaceProfile{"work": {}}, wantErr: []string{"config_dir"}},
		"main is reserved":  {profiles: map[string]SurfaceProfile{"main": {ConfigDir: "/x"}}, wantErr: []string{"main", "reserved"}},
		"home itself":       {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "~"}}, wantErr: []string{"config_dir", "home directory"}},
		"home with slash":   {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "~/"}}, wantErr: []string{"config_dir", "home directory"}},
		"home dot":          {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "~/."}}, wantErr: []string{"config_dir", "home directory"}},
		"root":              {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "/"}}, wantErr: []string{"config_dir", "root"}},
		"root, unclean":     {profiles: map[string]SurfaceProfile{"work": {ConfigDir: "//."}}, wantErr: []string{"config_dir", "root"}},
		"upper-case name":   {profiles: map[string]SurfaceProfile{"Work": {ConfigDir: "/x"}}, wantErr: []string{"profile name"}},
		"leading dash name": {profiles: map[string]SurfaceProfile{"-w": {ConfigDir: "/x"}}, wantErr: []string{"profile name"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := SurfaceConfig{Profiles: c.profiles}.ValidateProfiles()
			if len(c.wantErr) == 0 {
				if err != nil {
					t.Fatalf("ValidateProfiles: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("ValidateProfiles accepted it")
			}
			for _, w := range c.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not name %q", err, w)
				}
			}
		})
	}
}

func TestSurfaceProfiles_ConfigDir(t *testing.T) {
	sc := SurfaceConfig{Profiles: map[string]SurfaceProfile{
		"work": {ConfigDir: "~/.claude-work"},
		"abs":  {ConfigDir: "/opt/claude/../claude-abs"},
	}}
	home := func() (string, error) { return "/home/op", nil }
	cases := map[string]struct {
		name, want string
		unknown    bool
	}{
		"no profile":        {name: "", want: ""},
		"main":              {name: "main", want: ""},
		"tilde expanded":    {name: "work", want: "/home/op/.claude-work"},
		"absolute, cleaned": {name: "abs", want: "/opt/claude-abs"},
		"unknown name":      {name: "nope", unknown: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := sc.ProfileConfigDir(c.name, home)
			if c.unknown {
				if !errors.Is(err, ErrUnknownProfile) || !strings.Contains(err.Error(), c.name) {
					t.Fatalf("ProfileConfigDir(%q) = %q, %v; want ErrUnknownProfile naming it", c.name, got, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("ProfileConfigDir(%q) = %q, %v; want %q", c.name, got, err, c.want)
			}
		})
	}
	// ProfileConfigDir checks the expanded path again, for a table that
	// skipped ValidateProfiles.
	for _, dir := range []string{"~/sub/..", "/opt/.."} {
		raw := SurfaceConfig{Profiles: map[string]SurfaceProfile{"w": {ConfigDir: dir}}}
		if got, err := raw.ProfileConfigDir("w", home); err == nil {
			t.Errorf("config_dir %q resolved to %q; want the home directory and root refused", dir, got)
		}
	}
	if _, err := sc.ProfileConfigDir("work", func() (string, error) { return "relative-home", nil }); err == nil {
		t.Fatal("a config_dir that is not absolute after expanding ~ was accepted")
	}
}

// TestSurfaceProfiles_RefusedAtLoad pins that a bad [surface.profiles] entry
// is refused when the file loads, and the whole table is dropped, so no
// worker runs under a directory the loader refused.
func TestSurfaceProfiles_RefusedAtLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[surface.profiles.work]\nconfig_dir = \"~/.claude-work\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePath(path); err != nil {
		t.Fatalf("valid profile: %v", err)
	}
	if cfg := LoadPath(path); cfg.DecodeError() != nil || cfg.Surface.Profiles["work"].ConfigDir != "~/.claude-work" {
		t.Fatalf("LoadPath: %+v, %v", cfg.Surface, cfg.DecodeError())
	}
	if err := os.WriteFile(path, []byte("[surface.profiles.work]\nconfig_dir = \"rel/dir\"\n[surface.profiles.ok]\nconfig_dir = \"/abs\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePath(path); err == nil || !strings.Contains(err.Error(), "config_dir") {
		t.Fatalf("relative config_dir: ValidatePath %v, want an error naming config_dir", err)
	}
	cfg := LoadPath(path)
	if err := cfg.DecodeError(); err == nil || !strings.Contains(err.Error(), "is not valid") {
		t.Fatalf("LoadPath decode error %v, want the file reported invalid", err)
	}
	if cfg.Surface.Profiles != nil {
		t.Fatalf("an invalid [surface.profiles] kept entries: %+v", cfg.Surface.Profiles)
	}
}

func TestCheckModelName(t *testing.T) {
	for _, ok := range []string{"opus", "sonnet", "claude-opus-5-5", "opus[1m]", "gpt-5.1", "a_b"} {
		if err := CheckModelName(ok); err != nil {
			t.Errorf("CheckModelName(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-p", "--dangerously-skip-permissions", "opus sonnet", "opus;rm", "a/b", "é", strings.Repeat("a", 65)} {
		if err := CheckModelName(bad); !errors.Is(err, ErrInvalidModel) {
			t.Errorf("CheckModelName(%q) = %v, want ErrInvalidModel", bad, err)
		}
	}
}

// TestRemovedSurfaceBlocksStillLoad: a table left over from a removed feature
// is ignored and never an error, whatever it holds: a value or a key the old
// build refused must not take the rest of the file with it.
func TestRemovedSurfaceBlocksStillLoad(t *testing.T) {
	for name, block := range map[string]string{
		"rex":                      "[surface.rex]\nbinary_path = \"rex\"\n",
		"drain":                    "[surface.drain]\ninterval = \"15s\"\ncap = 3\nper_repo = 1\nnotify = true\nidle_minutes = 10\n",
		"drain, out of range":      "[surface.drain]\ncap = 999\ninterval = \"soon\"\n",
		"drain, wrong type":        "[surface.drain]\ncap = \"three\"\n",
		"intake":                   "[surface.intake]\nauthors = [\"alice\"]\nlabels = [\"queue:drain\"]\nmax_per_run = 5\n",
		"intake, unknown key":      "[surface.intake]\nlables = [\"x\"]\nmax_per_run = 0\n",
		"merge, mode auto":         "[surface.merge]\nmode = \"auto\"\nmachine = \"f8e7a19c22c0\"\nmarker_author_id = 1\nrepos = [\"o/r\"]\n[surface.merge.paths]\n\"o/r\" = [\"docs/**\"]\n",
		"merge, refused by an old": "[surface.merge]\nmode = \"sometimes\"\napprovers = [\"nobody\"]\nunknown = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			body := block + "[surface.profiles.work]\nconfig_dir = \"/cfg/work\"\n[docs]\naddr = \"127.0.0.1:9\"\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := ValidatePath(path); err != nil {
				t.Fatalf("ValidatePath: %v", err)
			}
			cfg := LoadPath(path)
			if err := cfg.DecodeError(); err != nil {
				t.Fatalf("an old block is an error: %v", err)
			}
			if cfg.DecodeDegraded() || cfg.Docs.Addr != "127.0.0.1:9" || cfg.Surface.Profiles["work"].ConfigDir != "/cfg/work" {
				t.Errorf("the rest of the file did not load: degraded = %v, docs addr = %q, profiles %v", cfg.DecodeDegraded(), cfg.Docs.Addr, cfg.Surface.Profiles)
			}
		})
	}
}
