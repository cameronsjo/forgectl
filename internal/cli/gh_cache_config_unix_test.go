//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/module"
)

// Each verb is built the way the binary builds it, so this also covers that
// all three pass [github_cache] on.
func TestGhCacheConfig_SetsHowLongEachVerbReusesAResult(t *testing.T) {
	const age = 3 * time.Minute // stale for PRs and fresh for repositories by default
	sec := func(d time.Duration) *int { n := int(d / time.Second); return &n }
	longer, shorter := sec(10*time.Minute), sec(time.Minute)

	verbs := map[string]struct {
		run  func(t *testing.T, deps module.Deps)
		kind string
	}{
		"pr dash": {kind: "prs", run: func(t *testing.T, deps module.Deps) {
			if _, _, err := runCachedCmd(t, newPrCmd(deps), "dash", "--json"); err != nil {
				t.Fatal(err)
			}
		}},
		"status": {kind: "prs", run: func(t *testing.T, deps module.Deps) {
			if _, _, err := defaultStatusSources(deps).PRs(t.Context()); err != nil {
				t.Fatal(err)
			}
		}},
		"projects list": {kind: "repos", run: func(t *testing.T, deps module.Deps) {
			if _, _, err := runCachedCmd(t, projectsModule.New(deps), "list", "--json"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range []struct {
		verb   string
		cfg    config.GhCacheConfig
		reused bool
	}{
		{"pr dash", config.GhCacheConfig{}, false},
		{"pr dash", config.GhCacheConfig{PrTTLSeconds: longer}, true},
		{"pr dash", config.GhCacheConfig{RepoTTLSeconds: longer}, false},
		{"status", config.GhCacheConfig{}, false},
		{"status", config.GhCacheConfig{PrTTLSeconds: longer}, true},
		{"projects list", config.GhCacheConfig{}, true},
		{"projects list", config.GhCacheConfig{RepoTTLSeconds: shorter}, false},
		{"projects list", config.GhCacheConfig{PrTTLSeconds: shorter}, true},
	} {
		verb := verbs[tc.verb]
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
		t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
		t.Setenv("PROJECTS_DIR", t.TempDir())
		g := &cachedGH{}
		deps := module.Deps{Runner: g.runner(t)}
		deps.Cfg.Projects.Owners = []string{"octo"}
		deps.Cfg.GhCache = tc.cfg

		verb.run(t, deps)
		ageCacheEntries(t, filepath.Join(home, "cache", "forgectl", "gh", verb.kind+"-*.json"), age)
		before := g.reads.Load()
		if before == 0 {
			t.Fatalf("%s made no GitHub read to save", tc.verb)
		}
		verb.run(t, deps)
		if reused := g.reads.Load() == before; reused != tc.reused {
			t.Errorf("%s with %+v: reused a %s old result = %v, want %v", tc.verb, tc.cfg, age, reused, tc.reused)
		}
	}
}

// ageCacheEntries backdates every entry matching glob.
func ageCacheEntries(t *testing.T, glob string, age time.Duration) {
	t.Helper()
	paths, err := filepath.Glob(glob)
	if err != nil || len(paths) == 0 {
		t.Fatalf("entries matching %s = %v, %v; want some", glob, paths, err)
	}
	for _, path := range paths {
		b, err := os.ReadFile(path) //nolint:gosec // G304: a cache entry under t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err := json.Unmarshal(b, &entry); err != nil {
			t.Fatal(err)
		}
		entry["fetched_at"] = time.Now().UTC().Add(-age)
		if b, err = json.Marshal(entry); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
